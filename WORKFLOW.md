# Gemini Wrapper: adaptive recovery and custom agents

Custom agents restrict capabilities on both paths. Adaptive routing selects a transport and shares one recovery slot. Media uses ACP first; CLI resume requires the original session and verified attachments.

This guide covers the default `/v1/chat/completions` backend. `main.go` enables `ANTIGRAVITY_PLAIN_AGENT` when unset; explicit `false` selects legacy plain behavior. Explicit `/v1/sessions` are separate.

## Request routing

```mermaid
flowchart TD
    A[Chat Completions] --> I{Prepared media?}
    B -->|Yes| C[Client tools: adaptive transport]
    C --> D[Validate response before JSON or SSE]
    D -->|Valid| E[Answer or proposed call for client]
    D -->|Invalid| F{Eligible recovery within budget?}
    F -->|Once| G[Correct and validate again]
    G -->|Valid| E
    G -->|Invalid| H[Structured error]
    F -->|No| H
    I -->|No| B{Nonempty tools list?}
    I -->|Yes| J{Prompt over 128 KiB?}
    J -->|Yes| K[Same-session ACP data turns] --> L
    J -->|No| L[wrapper-inference: inline ACP media]
    B -->|No| M{Prompt over 100 KiB?}
    M -->|Yes| N[wrapper-input: CLI plus MCP chunks]
    M -->|No| O[wrapper-inference: CLI text]
```

Measure the assembled prompt in bytes, not the HTTP body. Media with declared tools still uses the client proposal validator, including `tool_choice: none`.

## 1. Client tools: choose early, recover once

The goal is to avoid paying for the same context twice. AGY proposes calls. The client, not AGY, decides whether to execute them. The wrapper validates tool names, arguments and `tool_choice` before releasing JSON or starting tool SSE.

### Four mechanisms, not four sequential attempts

| Mechanism | When used | What gets sent |
| --- | --- | --- |
| `argv` | Healthy route, prompt at most 100 KiB | Full prompt as a CLI argument |
| Private file | Above 250 KiB or eligible fallback from `argv` | Verify staged bytes, send via NDJSON stdin. Above 128 KiB use numbered ACKs then a final instruction. No native file access. |
| MCP | Above 100 through 250 KiB, or eligible file fallback | Request-local `read_chunk` calls, 8 KiB chunks; require full coverage |
| `stdin` | Correcting output after a successful file turn | Only the corrective instruction, on the same live AGY process |

`--conversation <id>` restores an eligible conversation by ID. After `argv` or MCP, a valid conversation ID allows a short correction via resume. If writing to the live process fails with `EPIPE`, resume is possible only with a valid ID and enough time. No process or conversation is shared across unrelated requests. **This is context reuse, not a parallel standby model.**

### One deadline and one recovery slot

`clientToolResponse` caps the entire request at **55 seconds** (300 seconds for masked text over 250 KiB or media prompt text over 128 KiB) or the caller's earlier deadline. At most two attempts share that deadline. A transport fallback and an output correction compete for the same second attempt.

- An `E2BIG` launch failure can switch `argv` to file. File setup failure can switch file to MCP. If that was already attempt two, stop. Never walk the whole chain.
- Empty or invalid output can trigger a correction. Reuse context only when eligible. A transport violation resets the process; do not trust that context. Other failures can end the request immediately.
- Do not silently switch models, reset the clock, or send speculative SSE chunks. An upstream router can have a shorter time-to-headers limit.

### How late backups are avoided

Track health by model, route and prompt-size bucket. Three counted transport failures open a 10-minute cooldown. Success resets that counter. Timeouts and protocol violations are tracked separately; not every error trips the breaker.

For unpinned CLI routes, recovery requires **remaining time > estimated duration + 1 second**. The first `argv` or file attempt skips the duration gate, not cooldown. `ClientToolPolicy` pins MCP and large file requests with `noEstimate=true`, bypassing this admission check, not the shared deadline.

- Initial estimates: `argv` 5 s, file 38 s, `stdin` 10 s, resume 21 s, MCP 5 s plus 2.5 s per chunk under Custom Agent (legacy: 3.5 s, rounded down to whole seconds).
- Some recovery estimates adjust to observed first-turn elapsed time. With at least five successful samples, use the route's P95 from up to 40 recent successes instead. Estimates are not separate timeouts.

**Example:** A short unpinned client-tool prompt using file fallback finishes its file turn after 42 s, but the proposed arguments fail validation. With 13 s left and no historical override, a 10 s `stdin` correction fits. If the pipe is broken, a 21 s resume does not fit. Return an error instead of launching late. The wrapper does not reserve 13 s or start a second inference in advance.

## 2. Plain inference: remove capabilities before generation

A permission denial can stop execution but still leave the model planning a shell command. Both embedded agents use `excludeDefaultComponents: true` and sandboxing. Keep native `run_command`, `read_file` and writes out of plain inference. `manage_task` may still be visible.

- **Short text:** `wrapper-inference` uses CLI `--print` without inherited MCP. Plain streaming can forward deltas; never replace an answer after emitting text.
- **Long text:** `wrapper-input` inherits the request's MCP chunk reader. This reuses the chunk transport, not the client-tool retry loop. Never broaden filesystem permissions to load a prompt.
- **Images and audio:** `wrapper-inference` uses Agent Client Protocol (ACP) over stdio. The wrapper validates its own prepared attachment paths and sends inline bytes. An `@file` reference alone cannot supply media without a reader; restoring a general reader could expose unrelated files. Reject unexpected tool calls and server requests.

### Early media recovery

[MediaTurn](service/gemini/gemini_impl/media.go) monitors time to first nonblank output. With sufficient budget and healthy CLI resume, reserve its P95 (cold: 21 s) plus 2 s. Stop waiting at the earlier of that cutoff and 1.5 times ACP P95 (cold: 45 s wait, floor: 5 s). After first content, never replace the stream. Plain media shares one configured CLI timeout with recovery; media tool requests share a 55 s cap, raised to 300 s above 128 KiB. Long media uses a separate health bucket and adds 15 s per estimated segment to the cold estimate. Each UTF-8 data segment leaves room for framing, requires its numbered ACK and end_turn, and emits nothing to the client. Only the final prompt includes inline attachments. Partial ingestion cannot resume. ACKs prove synchronization, not recall. A cutoff measures silence, not proof of upstream failure.

Stop and reap ACP before launching restricted CLI `--conversation` with a short stdin continuation. Require the request session UUID and byte-for-byte matching ordered `.user_uploaded` artifacts. CLI must report the same ID and no native operations. No text-only replay: if ACP is unavailable before upload, the circuit is open, bytes differ, a forbidden tool occurs, or time is insufficient, return an error. A saved attachment alone cannot guarantee model comprehension. At most one fallback or validation correction, never both.

```mermaid
sequenceDiagram
    participant W as Wrapper
    participant A as Sandboxed AGY process
    W->>A: initialize
    W->>A: session/new (no MCP servers)
    A-->>W: Session ID
    opt Explicit model requested
        W->>A: session/set_model (session ID, model ID)
        A-->>W: Acknowledge or fail before prompt
    end
    W->>A: session/prompt (text and inline image/audio blocks)
    alt First output arrives
        A-->>W: Message chunks and end_turn
    else Silent cutoff or transport error with verified uploads
        W->>A: Stop ACP, resume same session via restricted CLI stdin
        A-->>W: Checked terminal result
    end
    W->>W: Park eligible process or close and clean workspace
```

## 3. What is shared and what stays separate?

| Concern | Client tools | Plain custom agents |
| --- | --- | --- |
| Model choice | Caller via CLI `--model` or ACP `session/set_model` | Same resolver; CLI `--model` or ACP `session/set_model` |
| Large text | Adaptive file or MCP route | MCP directly; no native file reader |
| Recovery | Shared 55 s cap, at most one recovery | Media uses the earlier of caller and configured CLI deadline. Ordinary non-streaming `Ask` may use configured model fallback; media bypasses that path. |
| Native tools | Guard transport reads and reject unexpected actions; client owns execution | Exclude default components before generation |
| Streaming | Buffer until validated | Forward deltas; no restart after output |

Known model aliases are normalized. Other model IDs pass through to AGY. An empty model or `antigravity-default` leaves the AGY default in place. Neither custom agent pins a model.

**Same input size, different decisions:** 120 KiB of text with tools normally starts on MCP. Without tools it uses `wrapper-input` and MCP. With a picture and no tools it uses one inline ACP turn.

## Verify changes

- Test both sides of 100 KiB, unavailable routes, a correction with enough time, and a late recovery that must be skipped. Check attempt count, conversation identity and time to first headers.
- Test plain JSON and SSE with synthetic media. Compare attachment hashes separately from semantic accuracy. Inspect all generation metadata rows for effective model and schema, then check actual tool events. HTTP 200 alone proves neither isolation nor full ingestion.
- Read [request routing and validation](service/openai/openai_adapter.go), [adaptive recovery](service/gemini/gemini_impl/adaptive.go), [shared stream transport](service/gemini/gemini_impl/stream.go), [model resolution](service/gemini/gemini_impl/gemini_impl.go), [ACP](service/gemini/gemini_impl/plain_acp.go) and [MCP](service/gemini/gemini_impl/prompt_mcp.go).

Design history: [adaptive client tools](https://github.com/antiantiops/gemini-wrapper/commit/e8dbb14) and [custom-agent media and text routing](https://github.com/antiantiops/gemini-wrapper/commit/4ac3883).

## Long tool continuations (Phases 1 and 2: conversation reuse and incremental context)
Authenticated Chat Completions only, explicit model, prompt before masking >250 KiB text or >128 KiB media. Reuse is automatic for eligible requests. Each adapter holds up to 256 single-use entries for 10 minutes. No raw prompts or attachments in this index. The AGY profile remains local to that wrapper; restart the wrapper when changing upstream accounts. Existing AGY conversation storage is separate from index expiry.

Clients must echo opaque `call_gw_` IDs and matching history. The IDs plus the full authenticated prefix act as a continuation capability, not proof of human identity behind a shared key. Never log or share histories between users. Check the last eight eligible prefixes, longest first; only complete assistant/tool cycles may follow. Recheck ordered uploaded bytes for ACP. Changed tools, missing IDs, compaction or incompatible history require fresh input. Replay from a different wrapper can include complete intervening tool cycles. Only validated first-attempt tool replies seed entries.

CLI resumes by explicit conversation ID, ACP via session/load, then sends at most 128 KiB of masked delta. A 60 s child limit sits inside the request deadline. Buffered failure can consume the one recovery as a fresh full turn; no quota, cancellation or boundary retries. Observe reuse_miss, reuse_delta, reuse_fallback and client_request; transport success alone is not validation.

## Adaptive ingestion (Phase 4)
For full multi-turn CLI and ACP inputs on `gemini-4-neon-high`, start with 124 KiB payloads and consider 150 then 160 KiB only when the estimated number of ACKs falls. Keep 124 KiB through 248 KiB of input, for other models, and on full recovery. UTF-8 boundaries can add a segment; `ingest_plan` reports the actual count and payload cap in bytes, excluding the framing line. ACP estimates use text before attachment relabeling. The 128 KiB single-turn and resume limits and the 8 KiB MCP reader are unchanged. No replay of partially acknowledged segments. The 160 KiB ceiling is empirical (AGY 1.6.4), not a guaranteed upstream limit. Recheck markers and truncation when changing model or CLI version.

## Warm processes (Phase 3)
After validation, the same single-use continuation entry may hold its sandboxed AGY process for 60 seconds. Each wrapper keeps at most four idle processes, not a limit on in-flight requests. No generic process checkout. Same history, scope, model, transport, conversation and attachment checks apply. The staged text prompt is removed before parking. AGY can still hold history in memory and its own storage. Expiry, eviction and rejection release the process and private workspace.

A warm hit sends only the delta over existing stdin (`warm-cli`) or the next numbered `session/prompt` (`warm-acp`). When no process is available before dispatch, use a fresh process to resume (`delta-cli` or `delta-acp`). After dispatch do not replay a delta on the same conversation; existing single full recovery and quota/cancellation/boundary exclusions apply. A warm hit does not guarantee model cache reuse.

## Acceptance snapshot — application `addae54`

Phase 0 compared full ingestion, fresh-process resume and retained processes. The following separate checks used the wrapper HTTP endpoint directly, not a router. Synthetic Neon High workload, AGY 1.6.4, 76 tools, cache disabled, JSON/SSE/JSON. Each sequence echoed the assistant call and appended a new tool result.

| Input | Initial prompt bytes | Initial seconds | Follow-up seconds | Follow-up route |
| --- | ---: | ---: | --- | --- |
| Text | 411119 | 40.028 | 9.183, 6.252 | `warm-cli` |
| Image and audio | 479032 | 60.282 | 9.095, 7.251 | `warm-acp` |

All six proposals matched the tool, ordered references and cumulative results; media answers also matched color and pitch direction. Each follow-up sent 12470 delta bytes, with one validated attempt and no recovery. Each sequence retained one PID. After 63 idle seconds neither child processes nor request workspaces remained. These samples do not establish production hit rate, token savings or isolated process-startup savings.

Eight simulated HTTP scenarios passed, including dead process, invalid output, quota and mismatched ID. Vet and race checks excluding `TestAdaptiveClient` passed. At this revision nine cases failed because the fixture expected a staged file for a prompt in the MCP range. The updated fixture exercises legacy file fallback with an unavailable argv route; the production policy is unchanged.

For a single isolated sequence compare `request_prompt.bytes` and `reuse_delta.bytes` on the same turn. Count a warm hit only after checking transport, validation and absence of fallback. Do not pair adjacent records under concurrency. This historical build did not separate stage times. Routed acceptance remains unverified.

## Client-tool timing

`client_timing` is one log per buffered client-tool request, including failures. Durations are monotonic milliseconds; unentered stages report zero. The four intervals do not overlap:

- `startup_ms`: CLI process setup through launch, or ACP launch through initialization, session creation/load and model selection. CLI has no readiness handshake: later initialization is included in the first turn. Warm reuse skips launch.
- `ingestion_ms`: file staging and multi-turn ACKs, legacy file reads through required coverage, or MCP through the last verified chunk. No separate ingestion for inline argv or delta-only turns.
- `inference_ms`: observed final-answer turn, not pure model compute. Includes transport and upstream waits. A failed turn may end before an answer arrives.
- `recovery_ms`: second attempt, including nested launch and ingestion, or internal media resume. `recovery_attempted` indicates an attempt, not success.

`elapsed_ms` also includes unassigned work such as validation and cleanup. It excludes downstream HTTP delivery. No raw prompts, IDs or tool arguments are included in this record.

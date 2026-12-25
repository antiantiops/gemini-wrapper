# Working on Gemini Wrapper

See [WORKFLOW.md](WORKFLOW.md) for request routing diagrams, recovery timing and custom-agent boundaries.

This Go service translates API requests into Antigravity CLI (`agy`) calls. Before changing request handling, trace the affected path through `handler/openai_handler.go`, `service/openai/openai_adapter.go` and `service/gemini/gemini_impl/`. Start with `buildPromptFromRequest` and `clientToolResponse`. Preserve routing, deadlines, retries and when the first response bytes are sent. Call out intentional contract changes before implementing them.

## Choose the path by request, not by model

Requests with declared `tools` take the client-tool path first. For Chat Completions without tools, `main.go` enables `ANTIGRAVITY_PLAIN_AGENT` when unset. Explicit `false` selects legacy behavior. The size limit below measures the assembled prompt in bytes, not the HTTP body or base64 media.

| Plain input | Agent | Transport |
| --- | --- | --- |
| Text up to 100 KiB | `wrapper-inference` | CLI `--print`; stream deltas for SSE |
| Text over 100 KiB | `wrapper-input` | Request-scoped MCP `read_chunk`; verify every chunk before accepting output |
| Image or audio with up to 128 KiB of prompt text | `wrapper-inference` | Agent Client Protocol (ACP) over stdio; send inline media blocks |
| Media with more than 128 KiB of prompt text | `wrapper-inference` | Same-session ACP data turns, exact numbered acknowledgements, inline attachments on final turn only |

**The caller selects the model.** Use `resolveModelName` for both CLI `--model` and ACP `session/set_model`. Normalize known aliases, pass other IDs through, and leave the AGY default untouched for an empty model or `antigravity-default`. For an explicit model, wait for the ACP acknowledgment before `session/prompt`. Never pin a model in an agent definition.

## Keep plain inference isolated

- `agents.go` embeds `agents/wrapper-inference/agent.md` and `agents/wrapper-input/agent.md`. Preserve `excludeDefaultComponents: true` in both. Denying execution alone still lets the model see and attempt native tools. Do not expose `run_command`, `read_file` or native writes to plain inference. `manage_task` may still appear.
- Keep sandboxing and the temporary HOME in `plain_home.go`. Only `wrapper-input` inherits MCP for prompt chunks. Never grant general filesystem access to repair a transport failure.
- `service/openai/chat_images.go` prepares attachments. Keep `PreparedPaths` internal. In `plain_acp.go`, validate request-owned paths, reject symlinks and send the bytes, not an `@file` reference. An unrestricted reader could access files outside the request. See `media.go` for early cutoff and verified same-session CLI fallback. Reject unexpected ACP tool calls and server requests; preserve cancellation, terminal-state checks and cleanup.
- Keep ordinary non-streaming `Ask` cache, deduplication and eligible `FALLBACK_MODEL` behavior separate from streaming and client tools. Never restart inference after emitting text. Do not pool ordinary requests. Explicit `/v1/sessions` retain their own process and serialize turns; see `service/agy_session/manager.go`.

## Client tools belong to the caller

AGY proposes a call; the external client executes it. Validate the tool name, arguments and `tool_choice` before returning calls, including supported Responses API function calls. Never execute a client's tool inside the wrapper.

- Custom File stages up to 128 KiB privately and sends verified content on NDJSON stdin; never enable native reads. Preserve `ClientTurn` in `adaptive.go`: argv for short prompts, private file or request-local MCP chunks when needed. Check required file offsets or chunk coverage and a successful terminal result. Preserve transport health checks and cleanup.
- Share one budget (55 seconds; 300 for media over 128 KiB or text tools over 250 KiB) across at most two attempts. Transport fallback and corrective retry compete for the same retry slot. Return a structured error rather than silently switching models.
- Buffer client-tool SSE until output is validated. Do not send speculative arguments or a role-only chunk to keep the connection open.

## Verify changes

Run `go test ./...` and `go vet ./...` for Go changes. Start with `plain_agent_test.go`, `plain_acp_test.go`, `media_test.go`, `stream_test.go` and `service/openai/adaptive_test.go` for routing changes.

For transport changes, use an isolated candidate with real AGY and synthetic inputs. Test JSON and SSE, prompt boundaries, Unicode tool arguments, cancellation and failure before headers. Verify model ID and tool schema across **all** generation metadata rows, not just the first. Check for native tool events separately. Compare attachment hashes and answer correctness independently: intact audio does not guarantee correct interpretation. Use a synthetic out-of-request canary to check isolation. Never log credentials or private conversations.

Report source checks, candidate tests and live verification separately. For live diagnosis, verify the running binary and `agy --version`; neither checkout HEAD nor an image tag proves what is running.

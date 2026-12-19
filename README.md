# Gemini Wrapper API

[![Docker Hub](https://img.shields.io/docker/v/antiantiops/gemini-wrapper?label=Docker%20Hub&logo=docker)](https://hub.docker.com/r/antiantiops/gemini-wrapper)
[![Docker Pulls](https://img.shields.io/docker/pulls/antiantiops/gemini-wrapper)](https://hub.docker.com/r/antiantiops/gemini-wrapper)
[![Docker Image Size](https://img.shields.io/docker/image-size/antiantiops/gemini-wrapper/latest)](https://hub.docker.com/r/antiantiops/gemini-wrapper)

A Go REST API wrapper for Google's Antigravity CLI (`agy`). Provides a simple HTTP interface (plus OpenAI- and Gemini-compatible endpoints) to interact with Antigravity models.

> Backend: this image validates **Antigravity CLI (`agy`) 1.1.8+** at image build time for `stream-json` support. The wrapper invokes `agy --prompt "<question>"` (optionally with `--model`) in headless mode and returns the response.

🐳 **Pre-built Docker images**: https://hub.docker.com/r/antiantiops/gemini-wrapper

---

## 🚨 READ THIS FIRST

### You Do NOT Need to Install the Antigravity CLI on Your Computer!

**❌ WRONG (Traditional Method):**
```bash
# DON'T DO THIS - You don't need to install on localhost!
curl -fsSL https://antigravity.google/cli/install.sh | bash
agy
```

**✅ CORRECT (Our Method):**
```bash
# Just start the container - the Antigravity CLI (agy) is already inside!
docker run -d -p 8080:8080 -v ~/.gemini:/app/.gemini --name gemini-wrapper antiantiops/gemini-wrapper:latest

# Then authenticate INSIDE the container
docker exec -it gemini-wrapper sh -c 'export HOME=/app && export ANTIGRAVITY_CONFIG_DIR=/app/.gemini && cd /app && agy'
```

**Why our method is better:**
- ✅ No Node.js installation on your computer
- ✅ No Antigravity CLI installation on your computer
- ✅ Everything isolated in Docker
- ✅ Only Docker required

---

## 🎯 How It Works

**You do NOT need to install anything on your computer except Docker!**

```
### Step 1:
agy

###Step 2: Choose Google Oauth

     ▄▀▀▄
    ▀▀▀▀▀▀
   ▀▀▀▀▀▀▀▀
  ▄▀▀    ▀▀▄
 ▄▀▀      ▀▀▄

 Welcome to the Antigravity CLI. You are currently not signed in.

 Select login method:
 > 1. Google OAuth
   2. Use a Google Cloud project

 [Use arrow keys to navigate, Enter to select]


### Step 3: get out of the container

                           ↓ Mount
┌─────────────────────────────────────────────────────────────┐
│                   DOCKER CONTAINER                           │
│                                                              │
│  • Antigravity CLI (agy) pre-installed ✅                    │
│  • Node.js pre-installed ✅                                  │
│  • Go application pre-installed ✅                           │
│                                                              │
│  3. You run: agy (inside container)                         │
│  4. Complete the Antigravity sign-in flow                   │
│  5. Credentials saved to /app/.gemini                       │
│                                                              │
└──────────────────────────────────────────────────────────────┘
                           ↓ Mount (bidirectional)
┌─────────────────────────────────────────────────────────────┐
│                    YOUR COMPUTER (Host)                      │
│                                                              │
│  6. Credentials appear in: ~/.gemini ✅                      │
│  7. Container can now access Antigravity ✅                  │
│  8. Your REST API is ready! ✅                               │
│                                                              │
└──────────────────────────────────────────────────────────────┘
```

**Key Points:**
- ✅ **No localhost installation** - Everything runs in Docker
- ✅ **Authenticate in container** - Not on your computer
- ✅ **Credentials shared via mount** - Saved to both container and host

---

## ⚡ Quick Start (3 Steps)

### Prerequisites

**✅ Only Docker is required!**

**❌ You do NOT need to:**
- Install Node.js on your computer
- Install the Antigravity CLI on your computer

**Everything is already inside the Docker container!**

---

### Step 1: Create Empty Folder and Start Container

**What happens:** Create an empty folder for credentials, then start the container with this folder mounted.

**Linux/Mac:**
```bash
# Create empty folder for credentials
mkdir -p ~/.gemini

# Start container with mount
# Add: -e OPENAI_API_KEY=sk-local-demo (optional, enables Bearer auth for /v1/*)
docker run -d -p 8080:8080 \
  -v ~/.gemini:/app/.gemini \
  --name gemini-wrapper \
  antiantiops/gemini-wrapper:latest
```

**Windows (PowerShell):**
```powershell
# Create empty folder for credentials
New-Item -ItemType Directory -Force -Path "$env:USERPROFILE\.gemini"

# Start container with mount
# Add: -e OPENAI_API_KEY=sk-local-demo (optional, enables Bearer auth for /v1/*)
docker run -d -p 8080:8080 `
  -v ${env:USERPROFILE}\.gemini:/app/.gemini `
  --name gemini-wrapper `
  antiantiops/gemini-wrapper:latest
```

**What this does:**
- Creates an empty `~/.gemini` folder on your computer
- Starts the container
- Mounts `~/.gemini` (host) to `/app/.gemini` (container)
- When you authenticate in the container, credentials are saved to both places

---

### Step 2: Authenticate INSIDE the Container

**Important:** You authenticate **INSIDE the running Docker container**, not on your computer.

Run this command to enter the container and start the Antigravity sign-in flow:

```bash
docker exec -it gemini-wrapper sh -c 'export HOME=/app && export ANTIGRAVITY_CONFIG_DIR=/app/.gemini && cd /app && agy'
```

Follow the on-screen prompts from `agy` to sign in. When the CLI shows a URL:

1. **Copy the entire URL** it prints
2. **Open it in your browser** (on your host computer)
3. **Sign in** and grant permissions
4. **Copy the authorization code** the browser shows
5. **Go back to the container terminal** and paste the code
6. **Press Enter** until the CLI confirms you are signed in

> Note: the exact sign-in prompts depend on your `agy` version. This image requires **agy 1.1.8+** — run `agy --help` and `agy install` inside the container if you need to (re)configure environment paths.

**What happened:**
- You authenticated inside the container
- Credentials were saved to `/app/.gemini` (inside container)
- Because `/app/.gemini` is mounted to `~/.gemini` (on your computer)
- The credentials are now available on both your computer AND in the container

Verify the CLI works headlessly:
```bash
docker exec -it gemini-wrapper sh -c 'export HOME=/app && export ANTIGRAVITY_CONFIG_DIR=/app/.gemini && agy --prompt "What model are you? One sentence."'
```

**Restart the container:**
```bash
docker restart gemini-wrapper
```

---

### Step 3: Test the API

```bash
curl -X POST http://localhost:8080/api/ask \
  -H "Content-Type: application/json" \
  -d '{"question": "What is 2+2?"}'
```

**Response:**
```json
{
  "answer": "2+2 equals 4."
}
```

**✅ That's it! Your Antigravity API is ready to use.**

---

## 📝 Quick Summary

### What You Just Did:

1. ✅ Created empty folder: `~/.gemini` on your computer
2. ✅ Started Docker container with folder mounted
3. ✅ Ran `agy` command **INSIDE the container** (not on your computer!)
4. ✅ Completed the Antigravity sign-in flow
5. ✅ Credentials saved to container's `/app/.gemini`
6. ✅ Credentials automatically appear in your `~/.gemini` (via mount)
7. ✅ Restarted container
8. ✅ API is now working!

### What You Did NOT Do:

- ❌ Install Node.js on your computer
- ❌ Install the Antigravity CLI on your computer (`agy`)
- ❌ Run `agy` command on your computer

### Why This Approach?

**Everything happens inside Docker:**
- The Antigravity CLI (`agy`) is already installed in the container
- You authenticate inside the container
- Credentials are shared between container and host via mount
- Your computer stays clean (no extra installations)

---

## 📡 API Usage

### Simple API (Recommended)

```bash
# Basic request
curl -X POST http://localhost:8080/api/ask \
  -H "Content-Type: application/json" \
  -d '{"question": "What is machine learning?"}'

# With specific model
curl -X POST http://localhost:8080/api/ask \
  -H "Content-Type: application/json" \
  -d '{
    "question": "Explain quantum computing",
    "model": "Gemini 3.8 Flash (Medium)"
  }'
```

**Response:**
```json
{
  "answer": "Machine learning is a subset of artificial intelligence..."
}
```

### Gemini API Compatible Format

```bash
curl -X POST "http://localhost:8080/v1beta/models/Gemini%203.8%20Flash%20(Medium)" \
  -H "Content-Type: application/json" \
  -d '{
    "contents": [
      {
        "parts": [
          {"text": "What is machine learning?"}
        ]
      }
    ]
  }'
```

**Response:**
```json
{
  "model": "Gemini 3.8 Flash (Medium)",
  "candidates": [
    {
      "content": {
        "parts": [
          {"text": "Machine learning is..."}
        ]
      }
    }
  ]
}
```

---

## OpenAI-Compatible API

This backend exposes OpenAI-compatible endpoints and forwards generation traffic to the Antigravity CLI (`agy`):

- `GET /v1/models`
- `POST /v1/chat/completions`
- `POST /v1/completions`
- `POST /v1/responses`

### OpenAI-Compatible Authentication (OPENAI_API_KEY)

Authentication behavior for `/v1/*` depends on container environment:

- If `OPENAI_API_KEY` is **not set**: Bearer token is optional.
- If `OPENAI_API_KEY` **is set**: requests must send `Authorization: Bearer <OPENAI_API_KEY>`.

### Optional model fallback (`FALLBACK_MODEL`)

You can configure fallback models for capacity/rate-limit errors (for example when a primary model is exhausted):

- Supports bracket list: `FALLBACK_MODEL=[gemini-4-neon-high,antigravity-default]`
- Supports comma-separated list: `FALLBACK_MODEL=gemini-4-neon-high,antigravity-default`
- Use live model IDs from `GET /v1/models` / `agy models` as-is, or `antigravity-default` as the sentinel that lets `agy` use its session default without `--model`.
- Retry happens in listed order.
- On successful fallback, logs show the fallback attempt and success model.
- OpenAI-compatible responses return the actual `model` used after fallback.

Run container with OpenAI-compatible API key enabled:

```bash
docker rm -f gemini-wrapper
docker run -d -p 8080:8080 \
  -v ~/.gemini:/app/.gemini \
  -e OPENAI_API_KEY=sk-local-demo \
  -e "FALLBACK_MODEL=gemini-4-neon-high,antigravity-default" \
  --name gemini-wrapper \
  antiantiops/gemini-wrapper:latest
```

Windows (PowerShell):

```powershell
docker rm -f gemini-wrapper
docker run -d -p 8080:8080 `
  -v ${env:USERPROFILE}\.gemini:/app/.gemini `
  -e OPENAI_API_KEY=sk-local-demo `
  -e "FALLBACK_MODEL=gemini-4-neon-high,antigravity-default" `
  --name gemini-wrapper `
  antiantiops/gemini-wrapper:latest
```

Check OpenAI-compatible endpoints:

```bash
# 1) List models (with Bearer token when OPENAI_API_KEY is set)
curl http://localhost:8080/v1/models \
  -H "Authorization: Bearer sk-local-demo"

# 2) Chat completion (supports both streaming and non-streaming)
curl -X POST http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer sk-local-demo" \
  -d '{
    "model": "gemini-4-hydrogen-high",
    "messages": [
      {"role": "user", "content": "Hello"}
    ]
  }'

# Streaming SSE chunk output:
curl -N -X POST http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer sk-local-demo" \
  -d '{
    "model": "gemini-4-hydrogen-high",
    "stream": true,
    "messages": [
      {"role": "user", "content": "Hello"}
    ]
  }'
```

If `OPENAI_API_KEY` is not set, you can remove the `Authorization` header.

---

## 🎯 Available Models

Available model IDs depend on your logged-in Antigravity account and installed `agy` version. Query `GET /v1/models` (or run `agy models` inside the container) to inspect the live catalog:

- `GET /v1/models` always returns the `antigravity-default` sentinel first, followed by the model IDs discovered from `agy models` for the configured account (falling back to `antigravity-default` only if `agy models` fails or times out).
- Pass any discovered model ID as-is in `model` — the wrapper forwards unrecognized/live IDs directly to `agy --model`.
- Omit `model` (or pass `antigravity-default`) to let `agy` use its session default without `--model`.

Observed example IDs from `agy models`:

- `gemini-4-hydrogen-high`
- `gemini-4-hydrogen-xhigh`
- `gemini-4-neon-high`
- `gemini-4-carbon-high`
- `claude-opus-5-5-high`

> ⚠️ `agy` silently falls back to its default model when given an unknown name. Always prefer exact live IDs returned by `GET /v1/models` or `agy models`.

### Legacy model aliases (compatibility only, not guaranteed)

These older convenience aliases remain mapped for backward compatibility, though their target names are not guaranteed to exist for your account or `agy` version:

| Alias | Resolves to |
|-------|-------------|
| `gemini-3.8-flash`, `gemini-flash` | `Gemini 3.8 Flash (Medium)` |
| `gemini-3.8-flash-high`, `gemini-flash-high` | `Gemini 3.8 Flash (High)` |
| `gemini-3.1-pro`, `gemini-pro` | `Gemini 3.1 Pro (High)` |
| `claude-sonnet-4.6`, `claude-sonnet` | `Claude Sonnet 4.6 (Thinking)` |
| `claude-opus-4.6`, `claude-opus` | `Claude Opus 4.6 (Thinking)` |
| `gpt-oss-120b`, `gpt-oss` | `GPT-OSS 120B (Medium)` |

**Examples:**

```bash
# Use a live discovered model ID as-is
curl -X POST http://localhost:8080/api/ask \
  -H "Content-Type: application/json" \
  -d '{"question": "Hi!", "model": "gemini-4-hydrogen-high"}'

# Default (no model, or "antigravity-default") - agy picks its session default
curl -X POST http://localhost:8080/api/ask \
  -H "Content-Type: application/json" \
  -d '{"question": "Explain Docker"}'

# Another live discovered model ID
curl -X POST http://localhost:8080/api/ask \
  -H "Content-Type: application/json" \
  -d '{"question": "Write a research outline on AI", "model": "claude-opus-5-5-high"}'
```

---

## Antigravity CLI Configuration

The wrapper invokes the Antigravity CLI in headless mode. These environment variables control how it is called:

- `ANTIGRAVITY_CLI_COMMAND` (default `agy`) — the CLI binary to execute.
- `ANTIGRAVITY_CONFIG_DIR` (default `/app/.gemini`) — config/credentials dir, exported as `ANTIGRAVITY_CONFIG_DIR` to the CLI. This is where `agy` stores its OAuth credentials (`oauth_creds.json`, `antigravity-cli/`, etc.), so it must be the mounted volume.
- `ANTIGRAVITY_HOME` (default `/app`) — value used for `HOME` and `XDG_CONFIG_HOME` when invoking the CLI. Set this when running outside Docker.
- `ANTIGRAVITY_CLI_TIMEOUT_SECONDS` (default `300`) — hard timeout for a single CLI call; prevents a hung process from blocking requests.
- `ANTIGRAVITY_SKIP_PERMISSIONS` (default `false`) — when truthy, passes `--dangerously-skip-permissions` so tool-permission prompts are auto-approved (avoids blocking on stdin). Security sensitive: only enable for trusted, headless use.

> Notes:
> - Native sessions, OpenAI streaming, and OpenAI chat requests with enabled client tools require `agy 1.1.8+`, which supports `--input-format stream-json --output-format stream-json`.
> - OpenAI chat requests with enabled client tools buffer NDJSON in both streaming and non-streaming mode, force sandbox mode without permission auto-approval, and retry once if AGY emits a native tool step or an invalid/mixed tool-call envelope. Only validated client tool calls are returned. This route bypasses the legacy Ask cache/model fallback; aborting a native tool event cannot undo prior side effects. Native sessions retain their existing tool policy.
> - The wrapper calls `agy --prompt "<question>"` and adds `--model "<resolved name>"` only when a recognized model/alias is supplied.

---

## Cache Layers

`Ask` uses two cache layers:

- L1: in-memory cache (fast)
- L2: optional disk cache (`bbolt`)

Environment variables:

- `CACHE_ENABLED` (default `true`)
- `CACHE_TTL_SECONDS` (default `1800`)
- `CACHE_MAX_ENTRIES` (default `5000`)
- `CACHE_DEDUPE_ENABLED` (default `true`)
- `CACHE_DISK_ENABLED` (default `true`)
- `CACHE_DISK_PATH` (default `/app/cache/gemini-cache.db`)
- `CACHE_DISK_CLEANUP_INTERVAL_SECONDS` (default `604800`, 7 days)

Behavior:

- On memory miss, the service checks disk cache.
- If disk hit and not expired, it returns cached data and repopulates memory.
- On write, it stores to memory and disk.
- Disk values store: `key`, `answer`, `status_json`, `expires_at_unix`.
- A background cleanup loop removes expired disk keys on the configured interval.

Example:

```bash
docker run -d -p 8080:8080 \
  -v ~/.gemini:/app/.gemini \
  -v gemini-wrapper-cache:/app/cache \
  -e CACHE_ENABLED=true \
  -e CACHE_TTL_SECONDS=1800 \
  -e CACHE_MAX_ENTRIES=2000 \
  -e CACHE_DEDUPE_ENABLED=true \
  -e CACHE_DISK_ENABLED=true \
  -e CACHE_DISK_PATH=/app/cache/gemini-cache.db \
  -e CACHE_DISK_CLEANUP_INTERVAL_SECONDS=604800 \
  --name gemini-wrapper \
  antiantiops/gemini-wrapper:latest
```

**Made with ❤️ using Go, Echo, and Google's Antigravity CLI (`agy`)**

### Native `agy` Agent Sessions

`/v1/chat/completions` remains a stateless compatibility endpoint. Native session routes are registered only when `OPENAI_API_KEY` is configured; otherwise `/v1/sessions*` returns `404`. The session API keeps one `agy --input-format stream-json --output-format stream-json` process per API session and forwards its native NDJSON events without dropping tool lifecycle data.

```bash
# Start a session. Response contains the wrapper `id` and agy's `conversation_id` init event.
curl -X POST http://localhost:8080/v1/sessions \
  -H "Authorization: Bearer $OPENAI_API_KEY"

# Send one turn. Response is application/x-ndjson and includes step_update tool events and a final result.
curl -N -X POST http://localhost:8080/v1/sessions/<id>/turns \
  -H "Authorization: Bearer $OPENAI_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"content":"List files in current directory."}'

# Stop session and release its agy process.
curl -X DELETE http://localhost:8080/v1/sessions/<id> \
  -H "Authorization: Bearer $OPENAI_API_KEY"
```

The wrapper does not enable `--dangerously-skip-permissions`. `agy` keeps its permission policy; sandbox remains enabled by default. Native sessions are process-local: restart clears wrapper session IDs. The returned agy conversation ID is forwarded for future resume support, but this release does not persist or resume sessions after restart.

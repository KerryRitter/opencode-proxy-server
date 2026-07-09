# OpenCode Proxy Server

A production-ready HTTP proxy that exposes [OpenCode](https://opencode.ai) through **OpenAI-compatible** and **Anthropic Messages** APIs. Drop it in front of your OpenCode backend and clients that speak either shape — LangChain, Claude Code, `open_deep_research`, curl, or your own app — can use OpenCode models without custom integration code.

Built in Go for low overhead, predictable concurrency, and clean operational surfaces (health checks, metrics, structured logs).

Inspired by [dxxzst/opencode-to-openai](https://github.com/dxxzst/opencode-to-openai).

> **LLMs / coding agents:** Do not improvise an install from this README alone. Read and follow [`readme-llm.txt`](./readme-llm.txt) end-to-end — it has the system checks, required prompts (`API_KEY`, `WORKSPACE_DIRECTORY`), build/run steps, and verification curls.

---

## Why use this?

| Problem | How this proxy helps |
|---|---|
| Clients expect OpenAI's `/v1/chat/completions` shape | Full compatibility with models, streaming, and structured output |
| Clients expect Anthropic's `/v1/messages` shape | Messages API + SSE streaming for Claude Code / Anthropic SDKs |
| OpenCode tools spawn subagents in batch/API workloads | **Plain chat mode** disables tools at the API level (`tools: {"*": false}`) |
| You don't want to babysit `opencode serve` | Auto-starts and stops OpenCode when `MANAGE_OPENCODE=true` (default) |
| Production needs observability | `/health`, `/ready`, `/metrics`, request IDs, and access logs |

---

## Architecture

```mermaid
flowchart LR
  OpenAI["OpenAI SDK / LangChain"]
  Anthropic["Claude Code / Anthropic SDK"]
  Proxy["opencode-proxy-server :8083"]
  OC["OpenCode serve :4096"]
  Models["Provider models\n(GLM, etc.)"]

  OpenAI -->|"Bearer / x-api-key\n/v1/chat/completions"| Proxy
  Anthropic -->|"Bearer / x-api-key\n/v1/messages"| Proxy
  Proxy -->|"OpenCode HTTP API"| OC
  OC --> Models
```

The proxy sits between your application and OpenCode. It translates OpenAI and Anthropic request/response formats, enforces concurrency limits, and optionally manages the OpenCode child process lifecycle. Both API surfaces share the same `API_KEY` auth.

---

## Quick start

### Prerequisites

- **Go 1.22+** (to build from source)
- **[OpenCode CLI](https://opencode.ai)** on your `PATH` (`opencode`)
- An authenticated OpenCode provider (e.g. `zai-coding-plan`)

You do **not** need to run `opencode serve` manually — the proxy starts it for you by default.

### 1. Clone the repository

```bash
git clone git@github.com:KerryRitter/opencode-proxy-server.git
cd opencode-proxy-server
```

### 2. Configure

```bash
cp config.json.example config.json
```

Edit `config.json` and set at minimum:

| Field | What to set |
|---|---|
| `API_KEY` | A secret bearer token clients will send (`Authorization: Bearer <key>`) |
| `WORKSPACE_DIRECTORY` | Absolute path to the workspace OpenCode should use |

### 3. Build and run

```bash
make build
make run
```

The proxy listens on **http://127.0.0.1:8083** and OpenCode on **http://127.0.0.1:4096**.

### 4. Verify

```bash
curl http://127.0.0.1:8083/health
curl http://127.0.0.1:8083/ready

curl -H "Authorization: Bearer <your-api-key>" \
  http://127.0.0.1:8083/v1/models

curl -X POST http://127.0.0.1:8083/v1/chat/completions \
  -H "Authorization: Bearer <your-api-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "zai-coding-plan/glm-5.2",
    "messages": [{"role": "user", "content": "Reply with exactly: PROXY_OK"}],
    "stream": false
  }'
```

---

## Using with LangChain / open_deep_research

Point any OpenAI-compatible client at the proxy:

```bash
export OPENAI_API_KEY=<your-api-key>
export OPENAI_BASE_URL=http://127.0.0.1:8083/v1
```

Then reference models as `openai:glm-5.2`, `openai:glm-4.5-air`, or whatever your OpenCode provider exposes.

Structured output / JSON schema requests are supported for research pipelines that rely on schema-constrained completions.

---

## Using with Claude Code / Anthropic clients

The proxy also speaks a subset of the Anthropic Messages API so Claude Code (or any Anthropic SDK client) can drive your OpenCode model. Every request is force-mapped to `ANTHROPIC_MODEL` regardless of the `claude-*` id the client asks for.

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8083
export ANTHROPIC_API_KEY=<your-api-key>   # same value as API_KEY in config.json
```

```bash
curl -X POST http://127.0.0.1:8083/v1/messages \
  -H "Content-Type: application/json" \
  -H "x-api-key: <your-api-key>" \
  -H "anthropic-version: 2023-06-01" \
  -d '{
    "model": "claude-sonnet-4-20250514",
    "max_tokens": 256,
    "messages": [{"role": "user", "content": "Reply with exactly: PROXY_OK"}],
    "stream": false
  }'
```

Supports JSON and SSE streaming, tools → `tool_use` blocks, and `POST /v1/messages/count_tokens` (char/4 estimate).

---

## API reference

| Endpoint | Auth | Description |
|---|---|---|
| `GET /health` | No | Liveness — proxy process is running |
| `GET /ready` | No | Readiness — OpenCode backend is reachable |
| `GET /metrics` | No | JSON runtime stats (requests, latency, tokens) |
| `GET /v1/models` | Yes | List models from OpenCode providers |
| `POST /v1/chat/completions` | Yes | OpenAI chat completion (JSON and SSE streaming) |
| `POST /v1/messages` | Yes | Anthropic Messages API (JSON and SSE streaming) |
| `POST /v1/messages/count_tokens` | Yes | Rough input token estimate for Anthropic clients |

All `/v1/*` routes require the same `API_KEY` when set. Clients may send either `Authorization: Bearer <API_KEY>` or `x-api-key: <API_KEY>`. If `API_KEY` is empty, auth is disabled (not recommended outside local dev).

---

## Configuration

All settings live in `config.json`. Environment variables with the **same name** override file values — useful for containers and systemd.

| Field | Default | Description |
|---|---|---|
| `PORT` | `8083` | Proxy listen port |
| `BIND_HOST` | `127.0.0.1` | Bind address (`0.0.0.0` for LAN/Docker) |
| `API_KEY` | _(empty)_ | Shared secret for all `/v1/*` routes; empty disables auth |
| `OPENCODE_SERVER_URL` | `http://127.0.0.1:4096` | OpenCode backend URL |
| `MANAGE_OPENCODE` | `true` | Auto-start `opencode serve` if not running |
| `OPENCODE_BINARY` | `opencode` | Path to OpenCode CLI |
| `OPENCODE_STARTUP_TIMEOUT_SECS` | `60` | Startup health wait |
| `OPENCODE_LOG_CHILD` | `false` | Pipe child stdout/stderr to proxy logs |
| `WORKSPACE_DIRECTORY` | _(required)_ | Workspace passed to OpenCode |
| `OPENCODE_AGENT` | `build` | OpenCode agent name |
| `ANTHROPIC_MODEL` | `zai-coding-plan/glm-5.2` | OpenCode model used for `/v1/messages` |
| `DISABLE_TOOLS` | `true` | Disable tools for plain chat mode |
| `REQUEST_TIMEOUT_SECS` | `600` | Per-request timeout |
| `SHUTDOWN_TIMEOUT_SECS` | `30` | Graceful shutdown window |
| `MAX_CONCURRENT` | `1` | Max in-flight OpenCode requests |
| `MAX_BODY_BYTES` | `10485760` | Max request body (10 MB) |
| `CORS_ORIGINS` | `*` | CORS `Access-Control-Allow-Origin` |
| `ENABLE_METRICS` | `true` | Expose `GET /metrics` |
| `DEBUG` | `false` | Verbose proxy logging |

### External OpenCode (optional)

If you already run `opencode serve`, the proxy detects and adopts it (`adopted=true` in startup logs). Set `MANAGE_OPENCODE=false` to require an external server and never spawn one.

---

## Deployment

### systemd

```bash
sudo cp deploy/opencode-proxy.service /etc/systemd/system/
# Edit WorkingDirectory and paths in the unit file for your install location
sudo systemctl daemon-reload
sudo systemctl enable --now opencode-proxy
```

### Docker

```bash
make docker

docker run --rm -p 8083:8083 \
  -v "$PWD/config.json:/app/config.json:ro" \
  -v /path/to/workspace:/path/to/workspace:ro \
  --add-host=host.docker.internal:host-gateway \
  opencode-proxy-server:latest
```

When OpenCode runs on the host, set `OPENCODE_SERVER_URL=http://host.docker.internal:4096` in `config.json`.

---

## Development

```bash
make test    # run unit tests
make build   # compile binary
make clean   # remove binary
```

Project layout:

```
.
├── main.go                 # entrypoint, signal handling, OpenCode supervisor
├── internal/
│   ├── config/             # config.json + env loading
│   ├── opencode/           # OpenCode HTTP client + process supervisor
│   ├── proxy/              # OpenAI + Anthropic-compatible handlers
│   ├── middleware/         # CORS, logging, request ID, recovery
│   └── metrics/            # runtime counters
├── deploy/                 # systemd unit
├── Dockerfile
└── Makefile
```

---

## Operations

- **Keep `DISABLE_TOOLS=true`** for batch research and API clients — prevents OpenCode from spawning librarian subagents.
- **`MAX_CONCURRENT=1`** is the safest default for provider quotas; increase only if your OpenCode backend handles parallel sessions.
- OpenCode logs: `tail -f ~/.local/share/opencode/log/opencode.log`
- Proxy logs: look for `[req=...]` lines with latency and status codes.

---

## License

MIT

# OpenCode Proxy Server — LLM install guide

You are installing https://github.com/KerryRitter/opencode-proxy-server
on the user's machine. Follow this file top to bottom. Do not skip checks.
Ask the user only for values listed under PROMPT USER. Keep all other
config defaults from config.json.example.

Repo: git@github.com:KerryRitter/opencode-proxy-server.git
Default listen: http://127.0.0.1:8083
Default OpenCode backend: http://127.0.0.1:4096 (auto-started; do not ask)

==============================================================================
1. DETECT SYSTEM
==============================================================================

Run and record:

  uname -s
  uname -m
  which go || true
  go version || true
  which opencode || true
  opencode --version || true
  which make || true
  which git || true
  which curl || true

Supported install path: build from source with Go 1.22+.
If the OS is Windows, stop and tell the user this guide targets Linux/macOS
(WSL is fine). Prefer the user's existing shell cwd if they already cloned
the repo; otherwise clone into a sensible workspace directory.

==============================================================================
2. INSTALL PREREQUISITES
==============================================================================

2a. Git
  If `git` is missing, install via the OS package manager, then continue.

2b. Go 1.22+
  If `go` is missing or older than 1.22:
    - Linux: install from https://go.dev/dl/ or distro packages
    - macOS: `brew install go` if Homebrew exists, else https://go.dev/dl/
  Re-check `go version` before building.

2c. Make (optional but preferred)
  If `make` is missing, you may run `go build -ldflags "-s -w" -o opencode-proxy-server .`
  instead of `make build`.

2d. OpenCode CLI
  Required on PATH as `opencode`.
  If missing, install from https://opencode.ai (follow current official docs
  for this OS). Then verify:

    opencode --version

  The user must already have an authenticated OpenCode provider (e.g.
  zai-coding-plan). If `opencode` works but providers look unauthenticated,
  tell the user to finish OpenCode provider login before expecting chat to work.
  Do not invent provider credentials.

==============================================================================
3. GET THE CODE
==============================================================================

If not already inside this repository:

  git clone git@github.com:KerryRitter/opencode-proxy-server.git
  cd opencode-proxy-server

If SSH clone fails, use:

  git clone https://github.com/KerryRitter/opencode-proxy-server.git

==============================================================================
4. PROMPT USER (required config only)
==============================================================================

Copy the example config first:

  cp config.json.example config.json

Then ASK the user for these values only. Do not ask about PORT, BIND_HOST,
OPENCODE_SERVER_URL, MANAGE_OPENCODE, timeouts, CORS, metrics, etc. unless
they volunteer a non-default need.

REQUIRED — ask clearly, one at a time or as a short form:

  A) API_KEY
     Secret clients will send as:
       Authorization: Bearer <API_KEY>
       or
       x-api-key: <API_KEY>
     Same key for OpenAI and Anthropic routes.
     If the user has no preference, generate a strong random secret
     (e.g. openssl rand -hex 24), show it once, and write it into config.

  B) WORKSPACE_DIRECTORY
     Absolute path to an existing directory OpenCode should use as workspace.
     Verify it exists and is a directory before writing config.
     If unsure, suggest the repo root or the user's project path and confirm.

OPTIONAL — ask only if relevant; otherwise keep example defaults:

  C) ANTHROPIC_MODEL
     OpenCode model id for /v1/messages (default: zai-coding-plan/glm-5.2).
     Ask only if the user wants Claude Code / Anthropic clients against a
     different OpenCode model.

  D) DISABLE_TOOLS
     Default true (plain chat; no OpenCode tool/subagent spawning).
     Ask only if the user explicitly wants OpenCode tools enabled.

Write answers into config.json. Leave every other field as in the example.

==============================================================================
5. BUILD AND RUN
==============================================================================

From the repo root:

  make build
  make run

Or without make:

  go build -ldflags "-s -w" -o opencode-proxy-server .
  ./opencode-proxy-server -config config.json

Expect:
  - proxy on http://127.0.0.1:8083
  - OpenCode auto-started on http://127.0.0.1:4096 when MANAGE_OPENCODE=true

If port 8083 is busy, ask whether to change PORT (only then).

==============================================================================
6. VERIFY
==============================================================================

Replace <API_KEY> with the configured value.

  curl -sS http://127.0.0.1:8083/health
  curl -sS http://127.0.0.1:8083/ready

  curl -sS -H "Authorization: Bearer <API_KEY>" \
    http://127.0.0.1:8083/v1/models

  curl -sS -X POST http://127.0.0.1:8083/v1/chat/completions \
    -H "Authorization: Bearer <API_KEY>" \
    -H "Content-Type: application/json" \
    -d '{
      "model": "zai-coding-plan/glm-5.2",
      "messages": [{"role": "user", "content": "Reply with exactly: PROXY_OK"}],
      "stream": false
    }'

Optional Anthropic surface check:

  curl -sS -X POST http://127.0.0.1:8083/v1/messages \
    -H "Content-Type: application/json" \
    -H "x-api-key: <API_KEY>" \
    -H "anthropic-version: 2023-06-01" \
    -d '{
      "model": "claude-sonnet-4-20250514",
      "max_tokens": 64,
      "messages": [{"role": "user", "content": "Reply with exactly: PROXY_OK"}],
      "stream": false
    }'

Success criteria:
  - /health returns status ok
  - /ready succeeds once OpenCode is up
  - chat/completions or /v1/messages returns a normal completion (not 401)

On 401: API_KEY mismatch — fix config or the request header.
On /ready failure: OpenCode not running or not authenticated — check
  `opencode` on PATH and provider login; inspect proxy logs.

==============================================================================
7. TELL THE USER HOW TO POINT CLIENTS
==============================================================================

OpenAI-compatible:

  export OPENAI_API_KEY=<API_KEY>
  export OPENAI_BASE_URL=http://127.0.0.1:8083/v1

Anthropic-compatible:

  export ANTHROPIC_API_KEY=<API_KEY>
  export ANTHROPIC_BASE_URL=http://127.0.0.1:8083

Do not commit config.json if it contains a real API_KEY.
For long-running installs, optional systemd unit is under deploy/; only set
that up if the user asks.

# Open-Source Model Harness Guide (`zqk agent launch`)

`zqk agent launch` keeps work moving when a proprietary agent host runs out of quota. One command connects to an open-source model that is **already installed** — a local Ollama server or any OpenAI-compatible endpoint (vLLM, llama-server, LM Studio) — seats it in the knowledge kernel like the other agent hosts, hands it the previous agent's work, and runs it behind the same kernel hooks. Model download hubs are out of scope: the command never pulls weights.

## 1. Quick Start

```bash
# Check the local Ollama endpoint and pick a tools-capable model
zqk agent launch --dry-run

# Start the installed `ollama serve` if the local endpoint is down
zqk agent launch --start-server --dry-run

# Seat a local model and resume where claude-code left off
zqk agent launch --model qwen2.5-coder:32b --resume-from claude-code

# Seat only and print the kernel handoff brief (no agent loop)
zqk agent launch --no-run -f json

# Network endpoint; the key is read from the named environment variable
zqk agent launch --provider openai-compatible \
  --endpoint http://gpu-box:8000/v1 --api-key-env VLLM_API_KEY
```

The JSON result (`schema: zqk.agent_launch.v1`) reports `status` (`healthy` after `--dry-run`, `seated` after `--no-run`, then `finished` or `failed`), the endpoint health, the seat, the handoff brief, and the run report (execution id, token usage, hook denials).

## 2. Design: Kernel-Native Agent Loop

The harness drives the model with the kernel's own agent loop — the engine behind `zqk agent execute` — talking to the endpoint through the OpenAI-compatible chat API and to the kernel through a spawned `zqk mcp serve`. An alternative design wraps an external open-source agent CLI (Aider, OpenHands, Goose) and installs hooks into it; that was rejected:

- **No new dependency.** Ollama or the endpoint is the only prerequisite; nothing else is installed or downloaded.
- **Hooks without adapters.** Every tool call passes through one executor seam, so the shipped hook handlers run in-process with no per-CLI hook format to maintain.
- **Same kernel surface.** The model sees the MCP tools every other host sees, so seating, steering and usage telemetry stay uniform.

The trade-off: interactive editing ergonomics come from the MCP tool set rather than an external CLI's terminal UI.

## 3. Fail-Closed Discovery

Discovery lists installed models, prefers a tools-capable model (or validates `--model`), and sends a one-token warm-up request so the first agent turn does not stall on model load. Each failure stops the launch with a typed error:

| Condition | Result |
| --- | --- |
| Endpoint down | `model endpoint is unreachable` (use `--start-server` for local Ollama) |
| HTTP 401/403 | `model endpoint rejected the credentials` |
| No installed models | `model endpoint has no installed models` |
| `--model` missing | `requested model is not installed` (lists the installed names) |
| Model lacks tool calling | `model does not support tool calling` |
| `--api-key-env` unset or empty | refused before any request is sent |

`--start-server` only applies to the `ollama` provider on a loopback endpoint; it starts the installed `ollama serve` (log under `.zqk/logs/agent-launch/`) and waits up to `--probe-timeout` for it to answer.

## 4. Seating, Resume and Hooks

**Seating.** The launch runs `zqk system agent-onboard` for the `ollama` vendor (`OLLAMA.md`) or the generic `agents_md` vendor (`AGENTS.md`), mints the seat account (`ACC-AGENT-<SEAT>`) while preserving every other seat in `agent_seats.json`, binds the persona (`--persona-ref`, default `PER-COMMUNITY-SOFTWARE-ENGINEER`, else `PER-DEFAULT-AGENT`), and writes a harness profile to `.zqk/state/agent_harness/<seat>.json` with the endpoint, model and MCP command — never the API key. The default seat is `oss-<provider>`.

**Resume.** The handoff brief combines the whats-next lead plan and agent instruction, the in-progress backlog items, the prepare-context brief for `--task-id` (default: the first in-progress item), unacked feed steering addressed to the seat or to `--resume-from`, and the previous seat's last feed status. Missing sources become warnings, not failures.

**Hooks.** The shipped hook handlers run in-process for every tool call:

- **pre-command** screens shell commands (block, rewrite or steering note).
- **pre-edit** screens file writes; protected kernel paths are refused.
- **session-start** injects the kernel brief into the system prompt.
- **stop / CAP** decides whether the model may stop; while the CAP loop is active it is sent back to work, up to `--max-continuations` turns.

A refusal returns `ALLOWLIST DENY` to the model as a tool error; repeated refusals trip the engine's denial guard. Start and finish statuses are emitted to the agent feed under the seat id.

## 5. Testing

Unit and command tests use an in-process fake endpoint (`pkg/ossharness/ossharnesstest`) that speaks both the Ollama and OpenAI-compatible APIs, so no model or network is required. A network test runs the fake endpoint in a Docker container with bearer authentication; it is opt-in and never pulls images:

```bash
ZQK_TEST_OSS_DOCKER=1 go test -run DockerNetworkEndpoint ./pkg/ossharness/
```

See also: [Open-Weight Inference & Local-First IDE Ecosystem Guide](./OPEN_WEIGHT_AND_IDE_ECOSYSTEM_GUIDE.md) and [Agent Onboard Subsystem Guide](./AGENT_ONBOARD_SUBSYSTEM_GUIDE.md).

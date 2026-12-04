# Local Models (Ollama & OpenAI-Compatible) as Swarm Seats

ZQK separates **vendor-neutral model routing** (`pkg/router`) from **host-specific model aliases** (`pkg/agentdelivery`). This lets a Claude Code-hosted (or Antigravity-hosted) swarm run frontier reasoning seats natively while delegating `local`-tier or high-throughput tasks to a local Ollama / OpenAI-compatible model (such as Qwen 2.5 Coder or Llama 3) as a peer seat.

## 1. Canonical Model Routing Tiers & Thin Host Adapters

Core routing (`pkg/router.ResolveTier(personaRef, complexity)`) speaks exclusively in five vendor-neutral tiers:

| Tier | Default Personas / Complexity | `claude_code` Alias | `antigravity` Alias | `generic` Alias |
| :--- | :--- | :--- | :--- | :--- |
| `fast` | Read-only, Scout, QA/Auditor, Triage; `low`/`trivial` complexity | `haiku` | `flash` | `inherit` |
| `standard` | Engineer, Craftsman, Developer; `medium`/`normal` complexity | `sonnet` | `inherit` | `inherit` |
| `heavy` | Architect, TPM, Security, Principal; `high`/`complex` complexity | `opus` | `pro` | `inherit` |
| `local` | Explicit `local`/`offline`/`airgapped` persona or complexity | `inherit` (delegate via local seat) | `inherit` (delegate via local seat) | `inherit` |
| `inherit` | Fallback / host session default | `inherit` | `inherit` | `inherit` |

- `zqk agent roster export --vendor claude_code` (and `zqk system agent-onboard`) emits `model: <alias>` in `.claude/agents/zqk-*.md` frontmatter from this table, defaulting to `inherit` if unset.
- `zqk agent prepare-context <TASK_ID> --host claude_code [--tier <tier>] [--model <alias>]` returns `recommended_tier` and `recommended_model` in structured JSON output and prompt metadata.

## 2. Delegating a Seat to Ollama from a Claude Code-Hosted Swarm

Claude Code subagent frontmatter supports `haiku`, `sonnet`, `opus`, and `inherit`. To route a task to a local open-weight model (e.g., `qwen2.5-coder:14b` on Ollama) alongside Claude Code seats, run the local seat through ZQK's OpenAI-compatible LLM client (`pkg/llm`):

### Step A: Start & Health-Check Ollama

```bash
ollama serve &
ollama pull qwen2.5-coder:14b

# Health check (must return HTTP 200 with model tags)
curl -sf http://127.0.0.1:11434/api/tags | jq '.models[].name'
```

### Step B: Configure the Local Seat Environment

```bash
export ZQK_LLM_PROVIDER=ollama
export ZQK_LLM_BASE_URL=http://127.0.0.1:11434/v1
export ZQK_LLM_CHAT_MODEL=qwen2.5-coder:14b
export ZQK_LLM_CONTEXT_WINDOW_SIZE=32768
export ZQK_LLM_TIMEOUT=180
```

Optional automatic fallback if the local endpoint is unavailable or times out:

```bash
export LLM_SECONDARY_PROVIDER=openai
export LLM_SECONDARY_BASE_URL=https://api.openai.com/v1
export LLM_SECONDARY_CHAT_MODEL=gpt-4o-mini
export LLM_SECONDARY_API_KEY="$OPENAI_API_KEY"
```

### Step C: Execute a Task or Run a Peer Local Seat

From a Claude Code parent session (or a separate terminal sharing the same workspace and Knowledge Kernel):

```bash
# 1. Inspect the routed tier/context before dispatch
./bin/zqk agent prepare-context BLI-123 --host claude_code --tier local --format json

# 2. Execute a single task on the configured local Ollama seat
./bin/zqk agent execute BLI-123

# 3. Or run a continuous local peer seat worker consuming claimed tasks
./bin/zqk agent sync-loop --persona-ref PER-COMMUNITY-SOFTWARE-ENGINEER
```

Because both Claude Code subagents and local Ollama seats read/write the same Knowledge Kernel objects, artifacts, and verification gates, they collaborate seamlessly as peers.

## 3. Environment Variable Precedence (`ZQK_LLM_*` vs `LLM_*`)

ZQK supports both **brand-prefixed** (`ZQK_LLM_*`) and **unprefixed** (`LLM_*`) environment variables so white-label or multi-tool environments can isolate settings without breaking standard generic `LLM_*` workflows.

`pkg/llm.DefaultConfig` resolves each setting in the following strict precedence order (first non-empty value wins):

1. **Project/User Config (`.zqk/config.yaml`)** — e.g., `llm.provider`, `llm.base_url`, `llm.chat_model`, `llm.embed_model`.
2. **Unprefixed `LLM_*` Environment Variables** — `LLM_PROVIDER`, `LLM_BASE_URL`, `LLM_CHAT_MODEL` (or `LLM_MODEL`), `LLM_EMBED_MODEL`, `LLM_API_KEY`, `LLM_TIMEOUT`.
3. **Brand-Prefixed `ZQK_LLM_*` Environment Variables** — `ZQK_LLM_PROVIDER`, `ZQK_LLM_BASE_URL`, `ZQK_LLM_CHAT_MODEL`, `ZQK_LLM_EMBED_MODEL`, `ZQK_LLM_API_KEY`, `ZQK_LLM_TIMEOUT`, `ZQK_LLM_CONTEXT_WINDOW_SIZE`, `ZQK_LLM_TEMPERATURE`, `ZQK_LLM_TOP_P`.
4. **Provider Adapter Defaults** — e.g., when `LLM_PROVIDER=ollama` (or `OLLAMA_HOST` is set), `pkg/adapters/ollama` fills `http://127.0.0.1:11434/v1` if no explicit base URL was supplied.

> **Tip:** Prefer `ZQK_LLM_*` in shared shell profiles (`.zshrc`, CI secrets) to avoid colliding with other CLI tools, and use unprefixed `LLM_*` for one-off per-command overrides (e.g., `LLM_CHAT_MODEL=qwen2.5-coder:32b ./bin/zqk agent execute BLI-123`).

# Welcome to ZQK

Initialization complete. Choose your path:

---

### Option 1: Go Fast
*For developers who want immediate speed and zero learning curve.*

Drop token-budgeted code search directly into Cursor, Claude Code, Cline, or Aider:

```bash
# Search code with hard token bounds (compact grouped output)
zqk grep "HandleRequest" --max-tokens 2000 -f compact

# Go AST structural search
zqk grep --ast --kind struct MemoryStore
```

Add this to `.cursorrules`, `CLAUDE.md`, or `.clinerules`:
```markdown
- Prefer `zqk grep <query> --max-tokens 2000 -f compact` for multi-file codebase search.
- For Go syntax: `zqk grep --ast --kind struct|func <name>`.
```

Full agent configuration reference: [Go Fast Agent Code Search Guide](docs/guides/GO_FAST_AGENT_CODE_SEARCH.md).

---

### Option 2: Walk Through
*For developers who want to understand core principles and see the Knowledge Kernel in action.*

Execute shovel-ready work or launch the interactive visual studio:

```bash
# Launch Visual Web Studio (roadmap, DAG, Gantt timeline)
./bin/zqk ui -w
# Open http://127.0.0.1:8080

# Execute shovel-ready work
./bin/zqk do

# Interactive onboarding walkthrough
./bin/zqk system start-here
```

Prompt your paired AI assistant:
> *"You are paired with the ZQK Knowledge Kernel. Let's do a paired walkthrough to capture my project intent, objectify it into kernel objects with `zqk new <kind>`, and launch our first autonomous execution."*

---

### Ambient & Agent Integration
- **Agent Seating & Directives**: Run `./bin/zqk system agent-onboard` to detect and prime editor directives.
- **Model Context Protocol (MCP)**: Run `./bin/zqk mcp proxy --tcp 127.0.0.1:7777` to expose MCP tools.
- **Task Discovery**: Run `./bin/zqk workflow whats-next` to inspect shovel-ready items.
- **Full Guide**: [docs/getting-started.md](docs/getting-started.md) & [docs/onboarding/COMMUNITY_FIRST_RUN.md](docs/onboarding/COMMUNITY_FIRST_RUN.md).

---
name: featheragent
description: Reference for FeatherAgent's implemented tools, commands, configuration and safety behavior.
---

# FeatherAgent

FeatherAgent is a Go terminal coding agent. It uses workspace-scoped JSONL
sessions, runtime permission checks, optional RTK terminal compression, context
compaction and local usage accounting. This bundled skill describes only
implemented behavior.

## Tools

- `terminal` — run a shell command with cancellation, timeout and optional RTK
  compression. Plan mode currently denies every terminal command.
- `process` — list, inspect, write to, wait for, submit to, close, hand off or
  cancel processes owned by the current runtime.
- `read_file`, `edit_file`, `write_file` — protected UTF-8 file operations with
  pagination, staleness checks, shared locks and atomic writes.
- `session_search` — keyword search of local JSONL sessions with current,
  project and global scopes.
- `web_search` — DDGS search returning titles, URLs and snippets. It never
  fetches result pages automatically.
- `web_fetch` — fetch one public HTTP(S) page and extract bounded Markdown.
  Private and internal addresses are rejected. Fetched content is untrusted.
- `memory` — read, write or append `.featheragent/MEMORY.md` in the project.
- `skill` — read, create, update or delete standard Agent Skills. Persistent
  mutations always require explicit approval.
- `todo` — read, replace or merge a project task list. Statuses are `pending`,
  `in_progress`, `completed` and `cancelled`.
- `ask_user` — ask one to five clarification questions and wait for answers.

Web tools require the isolated integration in `integrations/ddgs/`. Run
`integrations/ddgs/setup.sh`; without it the tools fail with an actionable
error rather than silently changing backend.

## Commands

Implemented slash commands are `/help`, `/permissions`, `/btw`, `/steer`,
`/compact`, `/usage`, `/skills`, `/cancel` and `/quit`. Installed skills can be
invoked as `/skill-name`; built-in command names always win collisions.

## Configuration

Configuration is YAML in `~/.config/featheragent/config.yaml` with optional
project overrides in `.featheragent/config.yaml`. Relevant keys:

```yaml
models:
  main: profile
  compaction: profile
  permissions: profile
  service_check: profile
context:
  window_tokens: 128000
  max_output_tokens: 8192
  compact_at: 0.8
  keep_recent: 8
budget:
  max_tokens: 200000
  max_cost_usd: 2.00
web:
  provider: ddgs
  timeout_seconds: 30
  cache_seconds: 900
permissions:
  mode: manual
```

Prices are optional per subagent profile using `input_per_mtok`,
`output_per_mtok` and `cached_per_mtok`. Credentials come only from the
environment variable named by `providers.<name>.api_key_env`.

## Skills and memory

Global skills live in `~/.config/featheragent/skills/<name>/SKILL.md`; project
skills live in `.featheragent/skills/<name>/SKILL.md`. A valid `SKILL.md` starts
with YAML frontmatter containing `name` and `description`. Only names and
descriptions are included in ordinary context; full instructions and reference
files load on demand. Skill scripts are never executed automatically.

Project memory is opt-in. `memory` reads or mutates
`.featheragent/MEMORY.md`; it is never injected into every request. The global
`SOUL.md` prompt behavior is separate.

## Sessions and safety

Sessions are append-only JSONL. Compaction adds a replacement-context record
and preserves the original records. Usage is stored separately under
`~/.config/featheragent/usage/events.jsonl`. Use `session_search` to retrieve
compacted or older conversation content.

Plan mode permits deterministic read-only tools: file/process inspection,
session search, web search/fetch, memory reads, skill reads, todo reads and
clarification questions. Plan mode denies memory writes, todo mutations and
skill mutations. Every persistent skill mutation also requires its separate
explicit approval, including in Bypass mode. Terminal commands remain denied
in Plan mode pending sandbox hardening.

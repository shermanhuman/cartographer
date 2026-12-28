---
name: cartographer
description: Use the cartographer system map (map_* MCP tools or the cartographer CLI) for where-defined, who-calls, what-breaks, schema and cross-repo questions before grepping, and to embed call graphs in GitHub issues/PRs.
---

# cartographer

A prebuilt, deterministic map of this project's repositories: functions,
resolved calls (cross-repo), database tables, docs and reviewed journeys.
Answer from the map first; read source only where the map points.

## Fast path

1. Structural question → call a `map_*` tool (or `cartographer <cmd>` in a
   shell). Don't grep first, don't read whole files.
2. Read only the `file:line` ranges the result cites.
3. A line marked **⚠** is in a file your checkout has changed relative to the
   map: read that file before trusting the line. The header says what is
   mapped and how your checkout differs.
4. On a miss, `map_find` returns the map's own vocabulary. Retry with those
   words; never invent synonyms.

| Question | Tool | CLI |
|---|---|---|
| Where is X defined? | `map_find` / `map_entity` | `find`, `show` |
| Who calls X? What does X call? | `map_callers` / `map_callees` (`depth`) | `callers`, `callees` |
| What breaks if X changes? | `map_impact` (default depth 3) | `impact` |
| How does A reach B? | `map_path` | `path` |
| Table columns, keys, code mentioning it | `map_table` | `table` |
| A subsystem's modules, tables, docs | `map_context` | `context` |
| What does nobody call? | `map_uncalled` | `uncalled` |
| Is the map current? | `map_status` | `status` |
| Diagram for an issue/PR | `map_embed` | `embed`, `mermaid` |

Refs are ids (`repo:Mod.fun/2`), labels (`Mod.fun/2`, `Mod.fun`,
`public.users`) or search words. An ambiguous ref returns candidates: pick an
id and call again.

## Budget and paging

Results are ranked and cut at `budget` tokens (default 2000) with a
"+N more" note. Narrow the ref or `depth` before raising the budget; page
lists with `limit`/`offset`.

## Trust

- `[precise]`: statically resolved. `[heuristic]`: name-matched, an
  interface or trait call linked to every implementation, an HTTP link
  with config evidence or to the page's own server (`same-origin`), or a
  LiveView `event` reached through components or a `phx-hook`.
  `[candidate]`: text or path matches (table mentions, path-only HTTP
  links), not proven reads, writes or calls.
- `callers` on a `handle_event` lists the templates and JS hooks that send
  to it, with the event names (`[precise event: phx-click "save"]`).
- Not traced: unresolved and external calls (library calls, functions a
  library's `use` generates, requests to outside services), Elixir dynamic
  calls (`apply`, `var.fun()`, counted apart as `dynamic` in `status`),
  JavaScript calls on untyped values, event names built at
  runtime, and HTTP requests whose path the extractors couldn't read. An
  empty caller list is not proof that nothing calls X; say so when it
  matters. Details: `references/precision.md`.

## Code nobody calls

`map_uncalled` groups public Elixir functions and Go functions without a
real caller (`kinds`; the last two only when named):

- `dead`: nobody calls it.
- `check`: only a call at runtime may reach it, and perhaps tests; read the
  line the row cites.
- `test-only`: only tests call it.
- `island`: only unused code, or code only tests call, calls it.
- `same-module`, `same-context`: only its own module or context calls it, so
  it could be less public.

Show the user the list. Never delete, or make private, a function because
of it without the user's word: a person, a console or a release script may
call it. Those belong in `entrypoints` in `.cartographer/repo.toml`.

## Delegating

When you hand code exploration to a subagent, tell it: "use the cartographer
map_* tools first; read only the lines they cite."

## Sharing

`map_embed` returns ready-to-post Markdown (summary, Mermaid diagram of 40
nodes by default, `max` up to 200, source links pinned to the snapshot). Post it with
`gh issue comment N --body-file FILE` (or `gh pr comment`). PDFs and SVGs:
`references/sharing.md`.

## When the map can't answer

No snapshot, not a mapped repo, or the tools are missing:
`references/troubleshooting.md`. Fall back to grep and say the map was
unavailable.

Registering a project trusts its code to run on this machine, so it's the
user's: outside the cartographer-setup skill, don't run `cartographer
project add`. When the project's `.cartographer/` settings are already
merged, give them the command (any member checkout or `owner/name`);
when they aren't, tell them they can start the cartographer-setup skill
(only they can).

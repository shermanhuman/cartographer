---
name: explain
description: Write explanations of a mapped project's code for people - area summaries, entry-point summaries, tours through the main flows, a business view (domains, flows, steps linked to code) and the project overview - with cartographer explain todo and add, one pull request per repository. Use when asked to explain a project, refresh its stale explanations, or fill its Start here page.
disable-model-invocation: true
---

# Explain a mapped project

The map is the source of truth for structure; you write the prose on top
of it. cartographer hands out what needs writing (`explain todo`), checks
what you write (`explain add`: every cite must be in the map, tours follow
the call graph, area sets cover each context once) and stores one JSON
file per explanation in each repository's
`.cartographer/annotations/generated/`. The map shows them after the
pull request merges into the branch the map reads and the map rebuilds
(in a repository with `rc`, after its next release). Prose never changes
the call graph.

## 1. Set up, once per run

1. Name the project (`cartographer project list`) and make its map
   current: `cartographer refresh <project>`. All batches come from the
   map's commit, not your checkout.
2. For each member repository (its checkout is in `project list`):
   - The PR base is `rc` when `git -C <checkout> ls-remote --heads origin rc`
     prints it, else the default branch.
   - **Resume** an open explain branch if there is one
     (`gh pr list -R <owner/name> --state open --search "head:explain/"`):
     `git -C <checkout> fetch origin <branch>` and
     `git -C <checkout> worktree add <scratch>/<repo>-explain <branch>`.
   - Otherwise start one from the base:
     `git -C <checkout> fetch origin <base>` and
     `git -C <checkout> worktree add -b explain/<YYYY-MM-DD> <scratch>/<repo>-explain origin/<base>`.
   Worktrees go in your scratch directory, never in the user's checkout.
3. Pass every worktree to each todo with `--from`, so what you wrote but
   haven't merged counts as done in every repository.

## 2. The loop

Work in this order (the first run's scope): areas, entry points, tours,
business view, then the project overview. Module summaries
(`--kind summary`) only when the user asks for them.

```sh
cartographer explain todo <project> --kind area --from <wt1> --from <wt2> > todo.json
jq '.counts, .skipped' todo.json        # what's left; files that don't parse
jq '.batches | length' todo.json
jq '.batches[0] | {kind, repo, commit, items: [.items[] | {id, about, reason}]}' todo.json
```

Take one batch at a time; never read the whole file into context. For
batch N:

1. Read its items (`jq ".batches[N].items[]" todo.json`) and the source
   **at the batch's `commit`**: `git -C <checkout> show <commit>:<path>`.
   Never read the working tree; it may differ from what the map
   describes. Use the map tools (`map_entity`, `map_callees`,
   `map_context`) for structure, and `cartographer explain reach <entry
   point id> <project>` for a tour start's steps in call-graph order.
2. Write your explanations as a JSON array in `mine.json` (formats in
   `references/formats.md`), then build the add file from the batch, so
   its `workspace`, `snapshot` and `fingerprints` are copied exactly:

   ```sh
   jq --slurpfile mine mine.json --arg model "<your model id>" \
     '.batches[N] + {model: $model, annotations: $mine[0]}' todo.json > batch.json
   ```
3. `cartographer explain add batch.json --to <worktree of batch.repo> --from <wt1> --from <wt2>`
   (the same `--from` list as the todo, so it sees the same unmerged
   areas). It prints what it stored and refuses the rest with the reason (an id
   not in the map, a cite the batch has no fingerprint for, a tour step
   not reached by a call, a context in no area or two). Fix and add
   again; never invent an id the map doesn't have.
4. Items with `reason: gone` explain something no longer in the map:
   `cartographer explain remove <id>... --to <worktree>` deletes them.
5. Run the todo again; stop when `.counts.items` is 0 for the kind.

Kinds, in order:

- `area`: one item per repository lists its contexts. Group them into 8
  to 30 areas for a large repository (fewer for a small one; a repository
  of up to a dozen modules is one area), each a part a newcomer would name
  ("Estimates", "Sync engine"). Test code is its own area. Add the whole
  set for a repository in one batch: each context in exactly one area.
- `entry`: a summary of each route and event handler (`fn|event`): what a
  person does to trigger it and what happens.
- `tour`: the item lists every entry point of a repository without tours.
  Pick the main flows (5 to 15 per repository, fewer when small); where a
  repository has no routes or handlers the entry points are candidates
  (functions nothing in the repository calls): pick real starts such as
  `main` and job runners. Steps follow `explain reach` order: the entry
  point first, then what it calls.
- `domain`: the business view, in the anchor repository: domains (the
  business's own words: "Estimates", "Scheduling"), the flows inside
  each ("Customer accepts an estimate") and their steps, each step citing
  the routes, handlers and functions that carry it out. The item lists
  every repository's entry points with their summaries.
- `overview`: the project's Start here text, about `project:<project>`,
  in the anchor repository: what the project does and for whom, its
  repositories and how they fit, in two short paragraphs.
- Stale items come back with `reason: stale` and what changed: rewrite
  them from the new commit; nothing else needs touching.

## 3. How to write

- **For a coder** (summaries, areas, tours): what it does, how (the main
  functions and data it touches), and what to read next. Name real
  functions and modules, and cite every one you name.
- **For a manager** (business view, area summaries' first sentence): the
  business outcome in plain words, no jargon or code names in the prose;
  the cites carry the code.
- `summary` is one line (under 120 characters); `body` is a short
  paragraph or two. Say only what the source shows; when you can't tell
  what something is for, say what it does.
- Keep wording neutral: no "AI-written" or review labels; the map marks
  an explanation ⚠ itself when its code changes.

## 4. Commit and open the pull requests

Per repository with new files:

```sh
git -C <worktree> add -A .cartographer/annotations/generated
git -C <worktree> commit -m "Explanations: <areas, tours, business view> for <repo>"
git -C <worktree> push -u origin <branch>
gh pr create -R <owner/name> --base <base> --head <branch> --title "Explanations for <repo>" --body "<short list of what it explains>"
```

Follow each repository's rules: into `rc` where it has one (you may merge
it there once its checks pass), otherwise leave the pull request for the
user to merge and give them its link. Report the coverage `cartographer
status <project>` prints after the next rebuild.

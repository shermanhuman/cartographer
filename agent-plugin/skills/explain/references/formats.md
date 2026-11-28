# Explanation formats

`explain add` reads a file holding the batch's fingerprints and your
explanations (build it from the todo with `jq`, as the skill shows, so
nothing is copied by hand):

```json
{
  "workspace": "breakdown",
  "snapshot": "snapshot-20261201T090000Z-aefd8e13",
  "model": "claude-opus-5-5",
  "fingerprints": { "...": "copied from the batch" },
  "annotations": [ ... ]
}
```

Every explanation has `kind`, `about` (the one entity or area it
explains), `title`, `summary` (one line), optional `body`, and `cites`
(every other map id it names). Leave out `id` and `generated`: add sets
the id from the kind and about, and stamps `generated` with the batch's
fingerprints (a cite the batch doesn't carry is stamped from the same
snapshot, or refused once the map has moved on). Ids are the map's: `repo:Mod.fun/2`, `repo:Mod`,
`ctx:repo:Name`, a route's id, an event handler `repo:Mod.handle_event/3|event`.

## summary

```json
{"kind": "summary", "about": "breakdown-rosearch:BreakdownRosearch.Estimates",
 "title": "Estimates", "summary": "Builds, prices and shares repair estimates.",
 "body": "…", "cites": ["breakdown-rosearch:BreakdownRosearch.Estimates.accept/2"]}
```

`about` is a module, route, event handler (`fn|event`), context or file.

## area

```json
{"kind": "area", "about": "area:breakdown-admin:estimates", "title": "Estimates",
 "summary": "Everything about estimates, from drafting to the customer's answer.",
 "members": ["ctx:breakdown-admin:BreakdownAdmin.Estimates", "ctx:breakdown-admin:BreakdownAdminWeb.EstimateLive"]}
```

`about` is `area:<repo>:<slug>` (lower-case slug). `members` are the
repository's contexts; across a repository's areas each context appears
exactly once.

## tour

```json
{"kind": "tour", "about": "breakdown-admin:route:…:POST /estimates", "title": "An estimate is created",
 "summary": "From the form to the database.",
 "steps": [
   {"id": "route", "title": "The form posts", "body": "…", "cites": ["breakdown-admin:route:…:POST /estimates"]},
   {"id": "create", "title": "The controller creates it", "body": "…", "cites": ["breakdown-admin:BreakdownAdminWeb.EstimateController.create/2"]}
 ]}
```

`about` is the entry point and the first step cites it. Each later step
cites a function, route or handler that an earlier step calls (follow
the item's `reach`). Stored as a draft journey.

## domain

```json
{"kind": "domain", "about": "domain:breakdown-admin:estimates", "title": "Estimates",
 "summary": "How the shop quotes work and wins it.",
 "steps": [
   {"id": "accept", "title": "Customer accepts an estimate", "body": "…",
    "steps": [
      {"id": "open", "title": "Opens the shared link", "cites": ["breakdown-rosearch:route:…:GET /e/:token"]},
      {"id": "sign", "title": "Signs it", "cites": ["breakdown-rosearch:BreakdownRosearchWeb.EstimateShareLive.handle_event/3|accept"]}
    ]}
 ]}
```

`about` is `domain:<anchor repo>:<slug>`. Its `steps` are flows; each
flow's `steps` are the steps, one level, and every step cites code.

## overview

```json
{"kind": "overview", "about": "project:breakdown", "title": "Breakdown",
 "summary": "Runs a repair shop: estimates, scheduling and billing.",
 "body": "Two short paragraphs: what it does and for whom, and how its repositories fit.",
 "cites": ["area:breakdown-admin:estimates"]}
```

`about` is `project:<project>`; it lives in the anchor repository (id
`overview:<anchor repo>`).

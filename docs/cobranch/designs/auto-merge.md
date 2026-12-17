# Cobranch auto-merge

> **Snapshot.** This design lives in its [auto-merge page](https://claude.ai/artifact/Mz8VzMSpw79SJCSZiggfj4), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-14, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-14 · Builds on [branch status and merges](branch-status.md#merging) and
[reviews](reviews.md#required-reviews) · Extends the APIs, the Git server and the Console; no new workload · Built in
two slices: [ENG-401](https://linear.app/arikkfir/issue/ENG-401) APIs and merges,
[ENG-402](https://linear.app/arikkfir/issue/ENG-402) the Console

Someone who may merge a branch turns on auto-merge, and Cobranch merges the branch for them the moment it is Ready: its
required jobs passed, its required reviews approved its head, and it holds `main`’s tip. It saves the click, never a
check.

## Scope

Today a branch merges only when someone asks, by pushing it into `main` or pressing Merge, once it is Ready
([merging](branch-status.md#merging)). Whoever wants it merged waits for its jobs and reviews, then comes back to merge
it. Auto-merge lets them ask ahead: Cobranch merges it the moment it is Ready, for them.

**Auto-merge saves the click, never a check**

![Auto-merge saves the click, never a check](auto-merge/overview.svg)

A branch merges itself exactly when its Merge button would have worked, and never past what its base requires.

- **Out of scope:** bringing a branch that fell behind `main` up to date (its author still merges `main` in and pushes,
  as today); merging into a branch other than `main`, Cobranch's only base; a repository setting that forbids
  auto-merge.

## Turning it on

- **Whoever may merge the branch,** `repo.merge`, turns it on, for themselves: Cobranch later merges it as them, by the
  method they name, a merge commit or a fast-forward, or without one by the base's at that moment (a fast-forward where
  `main` requires [linear history](branch-status.md#merge-requirements)).
- **On any live branch but `main`** with commits to merge. A branch that is Ready already merges at once, as if Merge
  was pressed.
- **One holder per branch.** Turning it on again makes it the new holder's; anyone holding `repo.merge` may turn it off.
- **Never past requirements.** It waits for Ready even when its holder holds `repo.bypass`: auto-merge never bypasses,
  so a branch it merges is one whose Merge button would have worked.

## When it merges

**The change that makes a branch Ready queues its merge; the Git server makes it**

![The change that makes a branch Ready queues its merge; the Git server makes it](auto-merge/sequence.svg)

Steps 7 and 8 are the merge that asking Cobranch makes today, for the same principal, through the same checks.

- **The transaction that makes the branch Ready queues its merge,** whatever made it Ready: a push's processing, an
  annotation, a review, an agent's review task ending ([when the status changes](branch-status.md#when-it-changes)). It
  queues the merge at that head and notifies, in the same transaction, so no Ready branch is missed and none is merged
  twice.
- **The Git server makes it,** since only it builds merges. Each replica claims queued merges when notified, and every
  minute in case a notification was lost. It checks that the holder may still merge, as the merge API would for them,
  and that the branch is still Ready at the head it was queued at; then it builds the merge and records it exactly as
  [asking Cobranch](branch-status.md#by-asking-cobranch) does: the holder's push of `main`, transport `api`, through the
  same transaction and checks.
- **Then as any merge.** The push worker records it, and the branch turns Merged, by the holder, marked automatic. The
  repository's archive policy archives it, and `main`'s jobs and deliveries run.
- **Through the merge queue, when `main` requires one.** Then a Ready branch with auto-merge on joins the
  [merge queue](merge-queue.md) instead of merging at once, and the queue merges it once its candidate passes.
- **Races settle themselves.** Of two branches Ready at once, the first merge moves `main`; the other turns Blocked,
  behind `main`, and its auto-merge waits until it is brought up to date. A branch or `main` that moved while the merge
  was built leaves auto-merge on, to be queued again by the next change, or by the minute's sweep while the branch still
  stands Ready.

## What turns it off

**Auto-merge waits, merges once, or goes off and says why**

![Auto-merge waits, merges once, or goes off and says why](auto-merge/life.svg)

A push by someone who may merge keeps it on: the new head is checked again from the start.

| What happens | Auto-merge |
| --- | --- |
| The branch merges, by auto-merge or by hand | Ends with the merge |
| Someone holding `repo.merge` turns it off | Off |
| A push by someone who may not merge the branch | Off: they don't ride on someone else's say-so |
| A push by someone who may merge it | Stays on; the new head is checked from the start |
| Its holder no longer holds `repo.merge`, or is suspended, when the merge comes | Off, saying so |
| Its holder is deleted, such as an API key or an agent | Off at once, saying so |
| The merge is refused for good, such as by a `main` whose new `/cobranch.yaml` doesn't parse | Off, with the refusal |
| The branch or `main` moved while the Git server built the merge | Stays on, waiting |
| It is turned off, taken over or changed while the Git server built the merge | The merge doesn't land; the change stands |
| The branch is archived | Gone with it |
| The merge queue ejects it: a required annotation failed on its candidate, the candidate ran past the timeout, or the branch conflicts with `main` | Off, reason `ejected`, saying why ([merge queue](merge-queue.md#landing-or-ejecting)) |

- **The branch says why it went off,** until someone turns it on again: who turned it off, or what stopped it.

## The Console

- **A branch's page,** to someone holding `repo.merge`: beside Merge, **Merge when ready** while the branch is
  Processing or Blocked, with the method where both are allowed. While on, the requirements panel says "Merges by itself
  once Ready, for Dana" with **Turn off**; after it went off, why.
- **The Branches tab** marks the rows with auto-merge on.
- **A merged branch** says "Merged automatically, for Dana", on its page and in the archived list once the archive
  policy has archived it, which by default is at once.
- **While `main` requires the merge queue,** **Add to merge queue** takes the place of Merge and Merge when ready, and
  the requirements panel shows the branch's place in the queue
  ([the merge queue in the Console](merge-queue.md#the-console)).
- **Figma first,** as every visual change: the frames are drawn in the design system's file before the Console changes
  ([design to code](design-system.md#screens)).

## APIs

| REST, under `/v1/orgs/{org}/repos/{repo}/branches/{branch}` | GraphQL | Takes |
| --- | --- | --- |
| `GET /auto-merge` | `Branch.autoMerge` | `repo.read` |
| `PUT /auto-merge`, `{"method": …}` | `enableAutoMerge` | `repo.merge` |
| `DELETE /auto-merge` | `disableAutoMerge` | `repo.merge` |

- **`PUT` turns it on** under `If-None-Match: *` (201), or takes it over or changes its method under `If-Match` (200);
  `DELETE` names its ETag in `If-Match` (204); either without its header answers 428. `main` answers 409
  `branch.default`, a branch with nothing to merge 409 `branch.nothing_to_merge`, and a merge commit where `main`
  requires linear history 400 `method.invalid`.
- **A branch carries it:** `autoMerge` (its holder, method and since when) or null, and `autoMergeEnded` (why, and when)
  beside its status and checks; an archived branch keeps `autoMergeEnded`.
- **Event `auto_merge.changed`,** on, taken over or off with its reason, which webhooks deliver. MCP clients get its
  tools as they get every REST operation's.

## Data model

- **`auto_merges`,** one row per branch while it is on: `branch_id`, `org_id`, `repo_id`, `principal_id`, `method` (null
  for the base's), `queued_head` (the Ready head the Git server is to merge, null while it waits), `claimed_until` (a
  Git server's claim on the queued merge, two minutes, so a replica that stops leaves it to another), `version` (its
  ETag, from a sequence, so a version never repeats across an auto-merge turned off and on), `created_at`. It carries
  `audit()`, row-level security and is closed to visitors.
- **`branches.auto_merge_ended`:** why and when it last went off, cleared when it is turned on again.

## Rollout

**Two pull requests: auto-merge through the APIs, then the Console**

![Two pull requests: auto-merge through the APIs, then the Console](auto-merge/rollout.svg)

After the first, clients already turn auto-merge on; the Console shows it once the second lands.

- **Nothing changes for a branch nobody turns it on for.** No chart value, no workload, no setting.

## Risks

- **It merges what the requirements let through.** Auto-merge adds no check of its own: a base with thin requirements
  merges thin branches sooner. The requirements are the gate, not this switch.
- **A say-so outlives its moment.** The holder's choice stands across pushes by people who may merge, until they lose
  `repo.merge` or someone turns it off; GitHub's auto-merge does the same.
- **A lost notification** delays a merge by up to a minute, until the sweep finds it.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| Anyone holding `repo.merge` turns it on, and the merge is theirs | A merge is always someone's; the same right as pressing Merge | Agreed 2026-12-14 |
| It merges only Ready branches, even for a holder with `repo.bypass` | It saves a click, never a check | Agreed 2026-12-14 |
| It stays on across pushes by those who may merge; anyone else's push turns it off | The new head is checked again anyway; GitHub's rule | Agreed 2026-12-14 |
| The transaction that makes a branch Ready queues its merge; the Git server makes it | The architecture's changing transaction queues the reactions; only the Git server builds merges | Agreed 2026-12-14 |
| A refusal for good turns it off with the reason; a branch or `main` that moved leaves it on | Retrying a refusal helps nobody; a race settles at the next change | Agreed 2026-12-14 |
| No updating of a branch behind `main` | Not asked for; it would push commits nobody wrote | Agreed 2026-12-14 |

## Open questions

None: the owner agreed the [decisions](#decisions) on 2026-12-14.

Cobranch is a Kfirs project, created by Arik Kfir.

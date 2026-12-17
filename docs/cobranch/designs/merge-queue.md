# Cobranch merge queue

> **Snapshot.** This design lives in its [merge queue page](https://claude.ai/artifact/2pbjBhHzKcVEXRvfjYNfYU), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-17, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-17 · Builds on [branch status and merges](branch-status.md#merging),
[auto-merge](auto-merge.md), [jobs](jobs.md) and [delivery](delivery.md) · Extends the Git server, the APIs and the
Console. No new workload · Two slices: [ENG-455](https://linear.app/arikkfir/issue/ENG-455) and
[ENG-456](https://linear.app/arikkfir/issue/ENG-456)

When `main` requires a merge queue, branches don’t merge into `main` directly. They join a queue. Cobranch takes them
one at a time. For each one, it merges `main` into a copy of the branch and runs the branch’s jobs and deliveries on
that copy. If the annotations `main` requires pass, `main` moves to that copy. When the copy has the same files as the
branch, nothing runs again. Only someone holding `repo.bypass` can still push into `main` directly.

## Scope

Today a branch merges into `main` only while it holds `main`'s tip ([branch status](branch-status.md#branch-status)).
When `main` moves, every other branch falls behind. Its author merges `main` in, pushes, and waits for its jobs again.
Two branches that were Ready at the same time race, and the loser starts over.

A merge queue ends that loop. Branches join a queue instead of merging. Cobranch takes the first one, merges `main` into
a copy of it, and runs its jobs and deliveries on that copy. If the annotations `main` requires pass, `main` moves to
that copy. If one of them fails, the branch leaves the queue. Then the next branch goes.

**Branches join a queue; the first is tested with main merged in, then lands or leaves**

![Branches join a queue; the first is tested with main merged in, then lands or leaves](merge-queue/overview.svg)

One branch at a time. Only Ready branches are in the queue, and only the first is tested. Annotations that `main`
doesn’t require don’t decide anything.

- **Like GitHub's merge queue, but simpler.** The table below says what we keep and what we drop.
- **Out of scope:** testing several branches at once; merging into a branch other than `main`; rebasing or squashing.

| GitHub | Cobranch |
| --- | --- |
| Pull requests join the queue once their checks pass | Branches join once they are Ready |
| Auto-merge adds a pull request to the queue | The same: auto-merge is how a branch joins |
| Groups of several pull requests, tested side by side | One branch at a time |
| A temporary branch, `gh-readonly-queue/main/pr-12-…` | A temporary branch, `cobranch/queue/17` |
| Workflows must listen to `merge_group`, or nothing runs | The branch's own jobs and deliveries run. Nothing to set up |
| The required checks must pass | The same: the annotations `main` requires must pass |
| The merge group is always tested | Nothing runs again when the candidate has the same files as the branch's head |
| A check timeout, 60 minutes by default | A timeout, 1 hour by default |
| Merge, rebase or squash | A merge commit only |
| A push takes the pull request out of the queue | The same. It joins again at the back once Ready |
| Bypass lists on the ruleset | `repo.bypass` |
| Group sizes, wait times, "only merge non-failing" | None |

## Turning it on

The queue is a merge requirement of `main`. It lives in `main`'s `/cobranch.yaml`, beside the others ([merge
requirements](branch-status.md#merge-requirements)):

```yaml
# /cobranch.yaml on main
branches:
  main:
    requires:
      annotations: [ci/build, ci/test]
      reviews:
        approvals: 1
      mergeQueue: true        # or {timeout: 2h}; 1h by default
```

- **`mergeQueue: true` turns it on.** `mergeQueue: {timeout: 2h}` turns it on too, and sets how long a candidate may
  take. The timeout is 1 hour by default, and from 1 minute to 24 hours.
- **Only `main` takes it.** `main` is Cobranch's only base. A file that sets it on another branch is refused.
- **Not with `linearHistory`.** The queue lands merge commits, and linear history forbids them. A file that asks for
  both is refused: `/cobranch.yaml: line 7: mergeQueue lands merge commits, so main can't also require linearHistory`.
- **It applies from the next push.** As with every requirement, the push that brings the setting into `main` doesn't
  have to meet it.
- **Turning it off empties the queue.** The candidate under test is dropped. The branches keep their auto-merge. It
  merges them the usual way, once they are Ready and up to date.

## Joining the queue

A branch joins the queue through [auto-merge](auto-merge.md). While `main` requires the queue, turning auto-merge on
means "add this branch to the queue". Turning it off means "take it out".

- **Whoever may merge the branch adds it,** with `repo.merge`. The queue then merges it for them, as auto-merge does
  today.
- **A Ready branch joins at once, at the back.** A branch that isn't Ready yet joins the moment it turns Ready.
- **Ready no longer needs `main`'s tip.** While the queue is on, a branch that is behind `main` can still be Ready,
  because the queue brings `main` in itself. Every other requirement still holds: the required annotations on its head,
  the required reviews.
- **The queue keeps the order branches joined in.** Only the first branch is tested.
- **Only Ready branches are in it.** A branch that stops being Ready leaves its place. A push does that, and so does a
  review that asks for changes, or a required annotation that fails. Its auto-merge stays on, and it joins again at the
  back once it is Ready again.
- **A push by someone who may not merge the branch turns auto-merge off,** as today. The branch leaves the queue until
  someone adds it again.

## The candidate

The candidate is the commit `main` would get: `main`'s tip and the branch, merged in one merge commit.

**The candidate is the merge commit Merge makes today; main moves to it when it passes**

![The candidate is the merge commit Merge makes today; main moves to it when it passes](merge-queue/commits.svg)

`git log --first-parent main` still lists one merge per branch, as it does today.

- **The Git server builds it** for the first branch in the queue. It is the same merge commit that Merge makes today.
  Its first parent is `main`'s tip, and its second is the branch's head. Its message is `Merge branch 'feature/login'`.
  Its author is whoever added the branch.
- **It lives on a branch of its own,** `cobranch/queue/<number>`. Candidates are numbered per repository, like runs.
  Only Cobranch writes branches under `cobranch/`, so nobody else can push there.
- **That branch is hidden.** Branch lists, statuses and archiving skip it, and remote mirrors don't copy it. Git clients
  can still fetch it, to look at what failed.
- **A conflict ejects the branch at once.** When `main` and the branch don't merge cleanly, no candidate is made. The
  branch leaves the queue and names the files that conflict.
- **The candidate is pushed as whoever added the branch,** through the same transaction and checks as any push. They are
  a member, so [the outside-push gate](jobs.md#the-outside-push-gate) doesn't hold its jobs.

## What runs on a candidate

A candidate runs what a push of its branch would run. Nobody has to set anything up for it.

- **Jobs.** Each job whose `push` trigger matches the branch's name runs on the candidate. So does each job that those
  jobs set off through their annotations. A job that runs only on `main` doesn't run.
- **Deliveries.** Each of `delivery`'s environments whose `branches` match the branch's name delivers the candidate,
  into an environment of its own. There, `${branch}` is the candidate's branch, `cobranch/queue/17`, so it never shares
  a namespace with the branch's own environment. Production, which matches only `main`, never gets a candidate.
- **Definitions come from the candidate itself,** from its own `/cobranch.yaml`, as for any push. So a change to the
  jobs on `main` is tested together with the branch.
- **A run knows it tests a candidate.** Its `/cobranch/event.json` names the branch, its head, and the `main` tip it was
  merged with.
- **Deliveries wait for jobs, as always.** A commit is delivered once its jobs succeeded ([a commit's jobs come
  first](delivery-reconciliation.md#a-commits-jobs-come-first)).
- **Nothing else runs.** Review agents and other agents don't look at candidates. The branch's head was already
  reviewed.

## Landing or ejecting

Every job and every delivery reports an annotation on the commit it ran on. The annotations that `main` requires decide
what happens to the candidate.

**The queue builds a candidate, its jobs and deliveries run, and the last annotation decides**

![The queue builds a candidate, its jobs and deliveries run, and the last annotation decides](merge-queue/sequence.svg)

Steps 5, 9 and 11 are pushes the Git server records as Dana’s, the way it records an auto-merge today, through the same
transaction and checks. When the candidate has the same files as the branch’s head, steps 5 to 8 are skipped: step 9
follows step 4.

- **It lands when every annotation `main` requires is on it and Successful.** That is the same rule Ready applies to a
  branch's head. The transaction that sets the last of them sees this and wakes a Git server.
- **Other annotations don't decide anything.** A job or a delivery that `main` doesn't require may still be running, or
  may fail, and the candidate still lands. Whatever still runs on the candidate then is cancelled with its branch.
- **When `main` requires no annotations,** a candidate lands as soon as it is built. The queue then only makes sure that
  branches merge cleanly, one at a time.
- **Nothing runs when `main` brings nothing new.** Sometimes the candidate has exactly the same files as the branch's
  head. That happens when the branch already holds `main`'s tip, or already has all of `main`'s newer changes. The head
  passed `main`'s required annotations on those same files, because it is Ready. So the candidate lands at once, with no
  runs and no hidden branch. Git compares the two commits' tree IDs, so the check is exact and costs nothing.
- **Landing is one push, as whoever added the branch.** `main` moves to the candidate, and `cobranch/queue/17` is
  deleted. `main` moves by fast-forward, so it gets exactly the commit that was tested. No new commit is made.
- **The landing push looks again before it lands.** The branch must still be Ready at the head it was queued at. Every
  annotation `main` requires must still be Successful on the candidate. If not, the candidate stays, and the queue
  looks at it again. The landing push is recorded as the push that brought the candidate's commit to `main`.
- **Then it is a merge like any other.** The branch turns Merged: "Merged through the queue, for Dana". The archive
  policy archives it. `main`'s own jobs and deliveries run. The candidate's environments are torn down.
- **It is ejected as soon as an annotation `main` requires fails on it,** or once the timeout passes. Its branch
  `cobranch/queue/17` is deleted, so its other runs are cancelled and its environments are torn down. Auto-merge goes
  off, and the branch says why, such as `ci/test failed on candidate #17`. A candidate whose last required annotation
  turned Successful only after the timeout is ejected too.
- **Then the next branch goes,** with a candidate built on the newest `main`.
- **When `main` moves some other way,** by a push from someone holding `repo.bypass`, the candidate no longer holds
  `main`'s tip. It is dropped and built again on the new `main`. The branch keeps its place.
- **When the branch itself moves, or stops being Ready,** while it is tested, the candidate is dropped too, and the next
  branch goes.

## Only the queue moves main

**Only the queue moves main, unless the pusher holds repo.bypass**

![Only the queue moves main, unless the pusher holds repo.bypass](merge-queue/gate.svg)

`repo.bypass` is the permission that already lets a push or a merge past `main`’s requirements. The queue is one more of
them.

- **A push into `main` is refused,** unless it is the queue landing a candidate, or its pusher holds `repo.bypass`. The
  client sees `main merges through its merge queue: add your branch to the queue instead`.
- **`repo.bypass` is the permission that already exists:** "Push into or merge a branch whose merge requirements do not
  hold" ([permissions](principals-and-permissions.md#permissions)). The queue is one more requirement, so it needs no
  new permission. A push that bypasses it is recorded with event `branch.bypassed`, as today, naming the merge queue.
- **Merge becomes Add to merge queue** in the Console.
- **The merge API refuses too,** with 409 `merge.queue_required`. Someone who holds `repo.bypass` may skip the queue,
  but must say so: `{"skipQueue": true}`. Without it, their merge is refused like anyone's. Claude sessions act as their
  owner, who holds `repo.bypass`, so a plain merge call must never skip the queue unnoticed.
- **Auto-merge never bypasses,** as today.

## A branch's way through the queue

**A branch waits, is queued, is tested, then merges or is ejected**

![A branch waits, is queued, is tested, then merges or is ejected](merge-queue/life.svg)

A push that bypasses the queue while a branch is tested keeps the branch Tested: its candidate is built again on the new
`main`.

| What happens | The branch |
| --- | --- |
| Someone holding `repo.merge` adds it | Joins at the back if Ready. Otherwise it waits until it is |
| It reaches the front | Gets a candidate |
| The required annotations on the candidate pass | Merged |
| The candidate has the same files as the branch's head | Merged at once, with no runs |
| A required annotation on the candidate fails, or the timeout passes | Ejected: auto-merge goes off, saying why |
| `main` and the branch conflict | Ejected: auto-merge goes off, naming the files |
| Someone holding `repo.merge` takes it out | Auto-merge off. Its candidate, if any, is dropped |
| A push by someone who may merge it | Leaves its place. Joins at the back once Ready again |
| A push by someone who may not merge it | Auto-merge off |
| It stops being Ready, such as after a review that asks for changes | Leaves its place. Joins at the back once Ready again |
| `main` moves by a push that bypasses the queue, while the branch is tested | Keeps its place. Its candidate is built again |
| Whoever added it loses `repo.merge`, or is suspended or deleted | Auto-merge off, saying so, as today |
| `main` stops requiring the queue | Leaves the queue. Auto-merge stays on and merges the usual way |

## The Console

- **A branch's page,** for someone holding `repo.merge`: **Add to merge queue** takes the place of Merge and Merge when
  ready. While the branch is queued, the requirements panel says "In the merge queue, 2nd, for Dana", with **Remove from
  queue**. While it is tested, the panel says "Being tested as candidate #17" and lists the candidate's jobs and
  deliveries with their status. After an ejection, it says why and links the run that failed.
- **The requirements panel** shows "Merges through the queue" where it showed "Up to date with main".
- **Someone holding `repo.bypass`** also gets **Merge now, skipping the queue** in the branch's menu.
- **The Branches tab** gets a Merge queue card above the list. It shows the branches in order, and the candidate's
  progress. Each queued row says its place.
- **A candidate's runs and environments** show as "feature/login · candidate #17" on the Jobs and Environments tabs, and
  link to the branch.
- **Figma first,** as for every visual change ([design to code](design-system.md#screens)).

## APIs

| REST, under `/v1/orgs/{org}/repos/{repo}` | GraphQL | Takes | Does |
| --- | --- | --- | --- |
| `GET /merge-queue` | `Repository.mergeQueue` | `repo.read` | The queue in order: each branch, its head, who added it and when. For the first, its candidate: number, branch, commit, the `main` tip it holds, since when, and its annotations |
| `PUT /branches/{branch}/auto-merge` | `enableAutoMerge` | `repo.merge` | Adds the branch to the queue |
| `DELETE /branches/{branch}/auto-merge` | `disableAutoMerge` | `repo.merge` | Takes it out |
| `POST /branches/{branch}/merge`, `{"skipQueue": true}` | `mergeBranch(skipQueue: true)` | `repo.merge` and `repo.bypass` | Merges past the queue |

- **A branch's `autoMerge` says its place:** `queue: {position, candidate}`, or null while it waits to be Ready.
- **`main`'s `requirements` say the queue is on:** `mergeQueue: {timeoutSeconds}`.
- **An ejected branch's `autoMergeEnded`** has reason `ejected` and the message. It also names the candidate,
  `{number, commit}`, when one was built, and the required annotation that failed, when one did.
- **A run or an environment of a candidate** has `candidate: {number, branch}`, where `branch` is the queued branch.
- **`PUT /auto-merge` with method `fast_forward`** answers 400 `method.invalid` while the queue is on, because the queue
  lands merge commits.
- **Event `auto_merge.changed`** gets reason `ejected`, with the message. Webhooks deliver it as today.
- **MCP clients** get a tool for `GET /merge-queue`, and `merge_branch` takes `skipQueue`, as every REST operation
  becomes a tool.

## Data model

- **`auto_merges.queued_at`** is when the branch joined the queue. The queue is the rows with a queued head, in that
  order.
- **`merge_queue_candidates`** holds one row for each candidate a repository built. At most one row per repository is
  open, the candidate under test. The row names the branch, the candidate's number and commit, the `main` tip and the
  branch head it holds, when it was built, its timeout and a Git server's claim on it. Once the candidate ends, its row
  keeps how: landed, ejected or dropped. So a run or an environment of a candidate still names the queued branch after
  the hidden branch is gone. It has row-level security and is closed to visitors, as auto-merge is.
- **The candidate's branch** is an ordinary row in `branches`, named `cobranch/queue/17`. Its runs and environments
  point at it, as they point at any branch. Branch lists, statuses, archiving and mirrors leave it out. When the
  candidate ends, the row is deleted, not archived.
- **`mergeQueue`** joins the parsed copy of `main`'s requirements.

## Rollout

**Two slices: the queue through the APIs and the Git server, then the Console**

![Two slices: the queue through the APIs and the Git server, then the Console](merge-queue/rollout.svg)

After the first slice, clients already use the queue through the APIs. The Console shows it once the second lands.

- **Linear project [Branches merge into main through a merge
  queue](https://linear.app/arikkfir/project/branches-merge-into-main-through-a-merge-queue-82b1cb4ab1d7)**, with one
  issue per slice: [ENG-455](https://linear.app/arikkfir/issue/ENG-455) for the queue through the APIs and the Git
  server, then [ENG-456](https://linear.app/arikkfir/issue/ENG-456) for the Console.
- **Nothing changes for a repository that doesn't turn it on.** No chart value and no new workload.

## Risks

- **A branch's jobs run twice when `main` has moved.** They run on the branch's own push, then again on its candidate,
  with `main` merged in. When `main` brings nothing new, the second round is skipped ([landing or
  ejecting](#landing-or-ejecting)).
- **A flaky required job ejects a good branch.** Someone adds it again.
- **A required annotation that nothing sets on candidates stalls the queue** until the timeout. An outside CI system
  that reports only on the branches it knows does that. It must also report on branches under `cobranch/queue/`.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| Auto-merge is how a branch joins the queue, and turning it off takes the branch out | One switch, one holder, one set of APIs and events. GitHub's auto-merge also adds pull requests to its queue | Agreed 2026-12-17 |
| One branch at a time | You asked for it | Agreed 2026-12-17 |
| The candidate is the merge commit Merge makes today, and `main` moves to it by fast-forward | The commit that was tested is the commit `main` gets. `git log --first-parent` still lists one merge per branch | Agreed 2026-12-17 |
| The candidate lives on a hidden branch, `cobranch/queue/<number>` | Jobs, deliveries, teardowns and cancelling already work on branches. Branches under `cobranch/` are Cobranch's own | Agreed 2026-12-17 |
| A candidate runs the jobs and deliveries that a push of its branch would | Nothing to set up, and a required job always runs. Rejected: matching on the candidate's own name, as GitHub's `merge_group` does, where a forgotten trigger stalls the queue | Agreed 2026-12-17 |
| It lands when the annotations `main` requires pass on it | Ready asks the same of a branch's head, and GitHub's queue does the same. Rejected: every annotation, required or not, which made the queue stricter than a merge, and let a slow or flaky optional job hold or eject branches | Agreed 2026-12-17 |
| When the candidate has the same files as the branch's head, it lands with no runs | Your idea. The head already passed the required annotations on those same files. Comparing tree IDs makes the check exact | Agreed 2026-12-17 |
| While the queue is on, Ready doesn't need `main`'s tip | The queue brings `main` in | Agreed 2026-12-17 |
| Merge commits only, so `mergeQueue` and `linearHistory` can't be combined | Cobranch merges only by merge commit or fast-forward. Rejected: rebasing candidates, a new way to merge that nobody asked for | Agreed 2026-12-17 |
| Only the queue and `repo.bypass` move `main`, and the merge API needs `skipQueue` to bypass | You asked for it. The flag stops a session that acts as you from skipping the queue by accident | Agreed 2026-12-17 |
| An ejection turns auto-merge off, saying why | A failed branch shouldn't rejoin by itself and fail again. GitHub does the same | Agreed 2026-12-17 |
| A timeout, 1 hour by default | A required annotation that nobody sets would hold the queue forever. GitHub's default is the same | Agreed 2026-12-17 |
| Review agents don't run on candidates | The branch's head was already reviewed. The queue only tests | Agreed 2026-12-17 |

## Open questions

None.

Cobranch is a Kfirs project, created by Arik Kfir.

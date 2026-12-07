# Cobranch job queues

> **Snapshot.** This design lives in its [job queues page](https://claude.ai/artifact/FMUx7WkFBPWTMGFpHJnxTt), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-07, and synced again
> once Cobranch's shape settles.

**Status**: Proposed 2026-12-06 · Changes how [jobs](jobs.md#triggers) supersede runs ·
[ENG-355](https://linear.app/arikkfir/issue/ENG-355) · One slice

A job can name a queue. Its runs then wait their turn instead of cancelling the run before them, and every job that
names the same queue in a repository shares it: one run among them executes at a time, in the order they were queued. A
waiting run says so, and for which run.

## Why

**Today a newer run cancels the one before it; in a queue it waits its turn**

![Today a newer run cancels the one before it; in a queue it waits its turn](job-queues/compare.svg)

A Terraform apply, a database migration or a deploy must finish once started and must not overlap another that changes
the same thing. Supersession is right for a build, and wrong for those.

- **Supersession is the only concurrency rule jobs have.** A newer run of a job on a ref cancels that job's waiting,
  queued and running runs on the ref at other commits ([jobs](jobs.md#triggers)). That is right for a build, whose older
  result nobody needs.
- **It is wrong for work that must finish once started.** A second merge to `main` cancels the first merge's apply
  midway, and leaves what it changes half done.
- **And for work that must not overlap.** Two jobs that change the same thing, such as two applies of one
  infrastructure, can run at once today, since supersession only ever looks at one job.

## Declaring a queue

```yaml
# /cobranch.yaml
jobs:
  apply/network:
    on:
      push: {branches: [main]}
    queue: terraform            # its runs wait their turn in queue terraform
    script: ./apply.sh network
  apply/identity:
    on:
      push: {branches: [main]}
    queue: terraform            # shares it: one run of either job at a time
    script: ./apply.sh identity
  ci/build:
    on:
      push: {}                  # no queue: a newer run supersedes, as today
    script: make build
```

- **`queue`, optional, a name:** 1 to 100 lowercase letters, digits and `-`, `_`, `.`, `/`, starting with a letter or
  digit, as a job's name. Checked strictly, as the rest of the file is.
- **A queue is the repository's.** Every job of the repository that names it shares it, on every branch and tag, and
  nothing outside the repository can join it. A job that only wants its own runs to wait for each other names a queue no
  other job names, such as its own name.
- **Any kind of job:** a pod, a script, a webhook or an agent's task. A webhook's run holds its queue until its receiver
  reports, and an agent's until its task ends.
- **Read like the job's other keys:** from wherever the event happened ([branches and
  `main`](jobs.md#branches-and-main)). A run keeps the queue its definition named when it was queued.

## What a queue changes

**Queueing a run: nothing supersedes a run in a queue**

![Queueing a run: nothing supersedes a run in a queue](job-queues/queueing.svg)

The same-commit rule is unchanged, so a second push of a commit, or its tag, still runs nothing twice. Only the
supersession of other commits’ runs changes.

- **A run in a queue is never superseded.** A newer run of its job waits for it instead, however many commits later.
- **A run Waiting for a member isn't in its queue yet.** A newer run of its job on the ref supersedes it, queue or not,
  as today, so an outsider's pushes leave one run to start, not one for each push.
- **Dropping a queue cancels nothing.** A job that drops its `queue` supersedes none of its runs that were queued while
  it named one.
- **The same commit still runs once.** A run of the job at the commit that hasn't ended stands, and a Waiting one gives
  way to a run that needn't wait, as today.
- **Ending a run frees its turn, however it ends.** It succeeds, fails, times out or a member cancels it: the next run
  of the queue starts. A failure doesn't hold the queue.
- **A run's timeout counts from its start.** Waiting its turn doesn't use it, and nothing limits how long a queue grows.
- **A member's controls are unchanged.** Cancel stops a run waiting its turn or one running, and the next run of the
  queue starts. Re-run queues a new run at the back. Start queues a run that waited for a member at the back too.

## The order

**Jobs that share a queue run one at a time, in the order their runs joined it**

![Jobs that share a queue run one at a time, in the order their runs joined it](job-queues/order.svg)

The order is the order the runs joined the queue, taken under the repository’s run lock, so runs that merges queue run
in merge order. A push the worker reaches after a later one moved its branch queues nothing.

- **One run of a queue executes at a time,** across every job and ref that names it.
- **In the order the runs joined it.** A run joins as it is queued, or as a member starts it when it waited for a
  member. Every change that queues runs in a repository already takes the repository's run lock first, so the order is
  the order those changes happened in: the push worker queues merges' runs in merge order.
- **A push the worker reaches late queues nothing, queue or not.** The Git server moves a branch as it records a push,
  and the push worker queues the push's runs after it. When a later push moved the branch first, the earlier push queues
  nothing, as today: the later commit's runs carry its commits, and a queue never runs an older commit of a branch after
  a newer one.
- **Other runs are untouched.** Runs in no queue, and runs of other queues, are claimed beside a queue's as today,
  within the organization's quota.
- **Chains still follow a branch's head.** An annotation trigger fires only on the head of a live branch
  ([triggers](jobs.md#triggers)). When merges come faster than a queue runs, a run that ends at an older commit triggers
  nothing, and the job it would have triggered runs once, after the newest head's run.

## The controller's claim

**The controller claims a run of a queue only when nothing of its queue runs or is ahead of it**

![The controller claims a run of a queue only when nothing of its queue runs or is ahead of it](job-queues/claim.svg)

A claimed run holds its place while it starts, and one the quota puts off keeps it: runs behind it wait. A run Waiting
for a member holds no place until a member starts it.

- **One more condition on the claim.** A queued run of a queue is claimable only when no run of its queue is running,
  and no run of its queue that joined before it is still queued. Everything else about claiming, leasing and putting off
  a run for room stays as it is.
- **Safe with several controllers.** A replica that claims the first run of a queue locks its row; another replica skips
  that row but still sees it queued and ahead, so it claims nothing else of the queue.
- **What holds a place:** a run that is running, and a queued run, claimed or not, including one the quota put off. A
  run Waiting for a member holds none.

## Showing that a run waits

**A run that waits its turn says for which run, wherever its reason shows**

![A run that waits its turn says for which run, wherever its reason shows](job-queues/shown.svg)

The run ahead is worked out each time the run is read, so it is never stale when a run ahead ends or is cancelled.
Nothing new to draw: the Console already shows a queued run’s reason in these places.

- **The run's reason names the run ahead,** worked out as the run is read: `waits for #42 in queue terraform`. The run
  ahead is the queued run that joined just before it, or else the one running. A run with nothing ahead keeps its own
  reason, such as waiting for room in the quota.
- **Nothing new to draw.** The Jobs tab, the branch's Jobs tab, the run's page and the APIs already show a queued run's
  reason. The run's Definition card shows its `queue`.
- **The job's annotation says it waits its turn,** `Waits its turn in queue terraform`, when a run is ahead as it is
  queued, and `Queued` otherwise. It names no run, so it stays true until the run starts, with no annotation written as
  the queue moves.

## Data and APIs

| Change | What |
| --- | --- |
| `job_runs.queue` | The queue the run's definition named when it was queued, or null. Indexed by repository and queue over runs that are queued or running |
| `job_runs.queued_at` | Taken with `clock_timestamp()`, under the repository's run lock, as a run is queued or a member starts it, so it orders a queue as its runs joined it |
| `ClaimRun` | Skips a run of a queue while its queue has a run running or ahead of it |
| `SupersedeRuns` | Cancels only runs in no queue, and runs Waiting for a member |
| `QueueHoldsRuns` | Whether a queue holds a run as another joins it, for the joining run's annotation |
| `RunAhead` | The number of the run ahead of a queued run of a queue, which the store writes into its reason as it reads the run |
| `Job` in REST and GraphQL | Gains `queue`, as `/cobranch.yaml` declared it |

## Decisions

| # | Decision | Rejected |
| --- | --- | --- |
| Q1 | One key, `queue: <name>`, on the job | A `concurrency` block with a group and a cancel switch: two settings for one idea, and a cancel-in-progress default that keeps only the newest waiting run would drop a merge's apply |
| Q2 | A queue spans the repository: every job, branch and tag that names it | Per branch: what must not overlap is usually one shared thing, not one per branch. Across an organization: not asked, and a job's other settings are its repository's |
| Q3 | Runs go in the order they joined the queue | By run number: a run a member starts after it waited would jump ahead of runs queued while it waited |
| Q4 | Nothing supersedes a run queued or running in a queue; a newer run still supersedes one Waiting for a member, which holds no place | Keeping only the newest run of a queue: every run that joins a queue must run, in order |
| Q5 | A failed or cancelled run frees the queue | Holding the queue after a failure until a member acts: not asked, and a member can cancel what should not run |
| Q6 | The run ahead is worked out as the run is read, into its reason | Storing it as the run is queued: it goes stale when a run ahead is cancelled. A new API field and a link in the Console: more to build for the same words |
| Q7 | The annotation says the run waits its turn, without naming the run ahead | Naming it: every run's end would rewrite the annotations behind it |
| Q8 | A branch's file may add, change or drop a job's queue, as any other key of its jobs | Reading `queue` from `main` only: a branch couldn't try a job with its queue, and phase 1 already lets a branch override its jobs |
| Q9 | A push the push worker reaches after a later push moved its branch queues nothing, as today, queue or not | Queueing its runs late, from the push's own file: they would join behind the later push's runs and apply an older commit after a newer one |

## Security and failure modes

| What could go wrong | What holds it |
| --- | --- |
| Two runs of a queue execute at once | Only the claim starts a run, and it starts none while its queue has a run running or ahead; every change that queues a run holds the repository's run lock; tests run the claim from two connections at once |
| A merge's runs are never queued | Only when the push worker reaches its push after a later push moved the branch (two merges within moments, or a push retried); the later commit's runs carry its commits, and the queue's order holds |
| A queue stalls behind a run that never ends | A run ends at its timeout, 24 hours at most; the controller's sweep ends a run whose pod is gone; a member cancels it, and the next starts |
| A branch holds `main`'s queue with runs of its own | It needs a member's push, or a member's start for a push from outside: the same trust phase 1 gives every override. A member cancels them |
| A long queue | Nothing limits it, as nothing limits runs today; each run still counts against the organization's quota only while it runs |
| A visitor learns a queue's name | A visitor of a public repository already reads its runs and their definitions; the queue is one more key of the definition |

## Rollout

One migration adds the column and its index; runs queued before it are in no queue, so they behave as today. Nothing
changes until a repository's `/cobranch.yaml` names a queue. No chart value and no manual step. Reverting the pull
request reverts it; the migration's down drops the column, after which every run is in no queue again.

## Slices

| Slice | What it delivers |
| --- | --- |
| 1 · Job queues | `queue` in `/cobranch.yaml`, the column, the claim's condition, supersession left to runs in no queue, the reason that names the run ahead, the annotation, `queue` in the APIs' `Job` and the Definition card; tests on PostgreSQL of order, of jobs sharing a queue, of two claims at once and of supersession; the jobs design and its snapshot corrected |

## Open questions

None. The decisions above are proposed for the owner's review.

Cobranch is a Kfirs project, created by Arik Kfir.

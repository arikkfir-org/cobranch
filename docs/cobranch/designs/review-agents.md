# Cobranch review agents

> **Snapshot.** This design lives in its [review agents page](https://claude.ai/artifact/SY2PG43saGRTbmEeEKvH18), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-14, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-14 · Replaces the built-in [AI reviewer](reviews.md) · Builds on
[agents](agents.md), [repository agents](repo-agents.md) and [required reviews](reviews.md#required-reviews) · Two
slices, then organizations and repositories define reviewers

Cobranch ships no reviewer. An organization and each of its repositories define any number of reviewers, each an agent
of theirs and the pushes it reviews, picked by repository, branch and path patterns and anti-patterns. Their approvals
count toward merging as anyone’s do.

## Scope

Cobranch ships no reviewer of its own. A reviewer is just an agent an organization or a repository defines, perhaps with
instructions of its own, and Cobranch gives a way to have agents review all of a repository's pushes, or some of them:
any number of reviewers, defined by the organization and by each repository, each picking its pushes with patterns and
anti-patterns (the owner, 2026-12-14). This removes what was built before: one built-in agent per organization, the AI
reviewer, reviewing every push and configured by `main`'s `/cobranch-review.yaml`
([reviews](reviews.md)).

**Any number of reviewers, in the organization and in each repository**

![Any number of reviewers, in the organization and in each repository](review-agents/overview.svg)

Cobranch ships no reviewer: a reviewer is an agent like any other, and its patterns say which pushes it reviews.

- **What stays:** reviews on commits, their comments, diffs, the review task and its harness, the outside-push wait, and
  the [required approvals](reviews.md#required-reviews), which count every approval but a job's
  ([ENG-405](https://linear.app/arikkfir/issue/ENG-405)).
- **What goes:** the built-in reviewer, its `ai` requirement and `/cobranch-review.yaml`. Each is replaced below, and
  [the move](#the-built-in-reviewer-goes) says what happens to what exists.
- **Out of scope:** any other merge requirement an organization sets for all its repositories.

## Defining reviewers

A reviewer is an agent, the pushes it reviews, and optionally instructions for those reviews. There is no limit on how
many an organization or a repository defines, and one agent may appear in any number of them.

### In the organization

The organization's Settings › Reviewers, and the API behind it, hold any number of reviewers, each naming one of its
agents. Someone with `org.manage` adds, changes or removes them.

```yaml
# Settings › Reviewers, as the API takes them
- agent: security                    # an organization agent
  required: true                     # its approval is required wherever it reviews; false by default
  repositories: ["**"]               # every repository; the default
  branches: ["**"]                   # every branch, main too; the default
  instructions: |                    # added to the agent's own, for these reviews
    Flag every IAM grant wider than one resource.
- agent: style
  repositories: ["web-*", "!web-legacy"]
  branches: ["!main"]                # every branch but main
  paths: ["**/*.ts", "**/*.css"]
```

- **A repository can't turn one off.** An organization reviewer reviews wherever its own patterns say, which is what an
  organization-wide security reviewer is for. The organization narrows it with its `repositories` and `branches`.
- **`required: true`** makes its agent's approval required on every branch it reviews, as if each of those repositories
  named the agent's username under `requires.reviews.reviewers` ([what a merge needs](#what-a-merge-needs)). Without it, the
  reviewer's verdict counts like anyone's.

### In a repository

A repository defines any number of reviewers of its own in `main`'s `/cobranch.yaml`, beside its agents and jobs:

```yaml
# /cobranch.yaml on main
reviewers:
  - agent: staging-check             # an agent's username: the repository's own agent, or the organization's
    branches: ["staging-*"]
    instructions: |
      Check the change is safe to deploy to staging.
  - agent: security                  # the organization's agent again, with more to say here
    branches: ["release/**", "!release/legacy-*"]
    paths: ["terraform/**"]
    include: [CONTRIBUTING.md]       # files of main it reads as instructions
    maxDiffLines: 5000               # a larger change gets a Neutral review that says so
```

- **The agent** is named by its username, from the one namespace of people's and agents' usernames
  ([usernames](https://claude.ai/artifact/S16PfDfxNee4EQCX5joov7)): the repository's own, from `agents` in the same file
  ([repository agents](repo-agents.md#repository-agents)), whose name there is its username, or the organization's.
  With no order of lookup, a username names one agent. Its model, image, instructions and secrets are the agent's, as for
  a job that names it.
- **From `main` alone.** A reviewer's verdict can count toward merging, so a branch never adds, drops or rewrites its
  own reviewers: a change to `reviewers` takes effect when it merges. A push that brings a broken entry into `main` is
  refused, naming the line.

### Picking pushes

- **`repositories`** (organization reviewers), **`branches`** and **`paths`** are pattern lists, read as jobs'
  `branches` are ([triggers](jobs.md#triggers)): `*` matches within a segment, `**` across them, `?` one character, and
  a pattern that starts with `!` excludes what the rest of it matches. A name is taken when a pattern takes it in and
  none excludes it; a list of exclusions alone starts from every name. Left out, a list takes everything.
- **`paths` picks the files the reviewer reads:** a push is reviewed when the branch's change against `main` touches at
  least one of them, and the reviewer's diff holds only those.
- **Every entry's other keys** are today's `/cobranch-review.yaml`'s: `instructions` (20,000 characters), `include` (20
  files, 256 KiB), `maxDiffLines` (1 to 20,000), and at most 100 patterns in each list.

| A push to | `security` (organization: every repository, every branch) | `staging-check` (repository: `staging-*`) | `security` again (repository: `release/**`, `terraform/**`) |
| --- | --- | --- | --- |
| `staging-eu`, touching `src/` | Reviews | Reviews | No |
| `release/2.1`, touching `terraform/` | Reviews, with both entries' instructions | No | Joins the organization's review |
| `fix-typo` in another repository | Reviews | No: not this repository's | No |

## A review

**Each matching agent reviews the new head once**

![Each matching agent reviews the new head once](review-agents/push.svg)

The task is today’s review task, for whichever agent a reviewer names.

- **Every push to a new head** queues one review task per agent that some matching reviewer names, in the push worker's
  transaction, as it queues job runs. A newer push of the branch, or its deletion, cancels that branch's open review
  tasks.
- **One agent reviews a head once.** When several matching reviewers name the same agent, an organization's and a
  repository's, or two of a repository's, its one task joins those whose paths the change touches: their instructions
  and `include` in turn, the organization's first, and the files any of them picks. Two reviews by one principal would only replace each other.
- **The task is today's review task,** for that agent: kind `review`, at the head, detached, 30 minutes, ending with
  exactly one review of the head with its comments. Its instructions are Cobranch's review instructions, then the
  agent's own, then its reviewers'.
- **It settles its earlier threads first.** The threads the agent opened on the branch in earlier reviews are its own:
  it resolves each that the new head fixes, whose answer it accepts or that no longer applies, with a line saying why,
  leaves open what still stands, and opens again a resolved one the head brings back. Its verdict counts only what
  still stands ([reviews](reviews.md#a-reviewer-settles-its-own-threads)).
- **What the agent needs:** `repo.read` and `reviews.submit` on the repository. A repository agent declares them in its
  `permissions`; an organization agent holds them through a grant, such as the Automation organization role, which
  reaches every repository. Without them, or without a model, its task fails as it starts, saying which, and the branch
  shows it.
- **Outside pushes wait** for a member to start them, as jobs do.
- **Review again:** a member with `repo.push` asks one agent, by its username, for another review of the head.

## What a merge needs

```yaml
branches:
  main:
    requires:
      reviews:
        approvals: 1                 # any approval of the head counts, a person's or an agent's
        reviewers: [security, dana]  # these usernames' own approval of the head is required: an agent's and a person's
```

- **Many reviews, one conclusion.** A head may hold reviews from several agents and people, and its page shows each
  one's verdict and comments. The head's conclusion is whether the requirements are met: enough approvals, and every
  required reviewer's. Changes requested by anyone else is advice and blocks nothing: the requirements say whose word is
  enough. A required reviewer that requests changes hasn't approved, so it blocks.
- **`approvals` counts any reviewer's approval,** as any agent's ([ENG-405](https://linear.app/arikkfir/issue/ENG-405)).
- **`reviewers` replaces `ai`:** the usernames of the people and agents whose approval of the head is required, joined
  by the agents of the organization's `required` reviewers that take the branch. Where none of a named agent's
  reviewers takes the branch's pushes, the branch is Blocked, saying that the agent doesn't review it. A username no one
  has blocks, saying so, and so does one whose holder can't approve the head: they wrote or pushed it, are suspended,
  or lack `reviews.submit` on the repository. An approval they gave before stands.
- **Either key alone, or both.** A file states `approvals`, `reviewers`, or both, and each is checked on its own; a
  named agent's approval also counts toward `approvals`, so the two never conflict:

| `reviews` says | A merge needs |
| --- | --- |
| `approvals: 2` | Any two approvals |
| `reviewers: [security, dana]` | Both their approvals, an agent's and a person's; no count beyond them |
| `approvals: 3`, `reviewers: [security]` | Three approvals, one of them `security`'s |
| `approvals: 2`, `reviewers: [a, b, c]` | All three's approvals, which already make two |
| `{}`, an empty block | One approval, as `approvals: 1` |
| No `reviews` block | No approval |

- **The branch waits for its required reviewers.** While a required reviewer's task for the head is waiting, queued or
  running, or approvals are short and any review task is, the branch is Processing; once they end, it is Ready when the
  requirements are met, and otherwise Blocked, naming what is short and each required reviewer who didn't approve and
  why. Waiting for a required person is Blocked, naming them: nothing runs until they review.
  A review that can't change the outcome holds nothing: with approvals met, the others' reviews carry on while the
  branch merges.

## The built-in reviewer goes

**What the built-in reviewer leaves behind**

![What the built-in reviewer leaves behind](review-agents/move.svg)

The migration keeps the agent and defines no reviewer: who reviews what is each organization’s and repository’s to say.

| What exists | Becomes |
| --- | --- |
| Each organization's AI reviewer | An ordinary organization agent, keeping its name, model, grants and history. It reviews only where a reviewer names it |
| New organizations | Get no agent and no reviewer |
| `/cobranch-review.yaml` | Read no more; its keys are a reviewer's, in Settings › Reviewers or `main`'s `reviewers` |
| `ai: true` in a stored requirement | Dropped by the migration; `main`'s file with `ai` refuses its next push into `main` until it names `reviewers` instead |
| A branch's AI review on its page | Its reviewing agents' reviews, one row each |

- **The migration defines no reviewer.** No agent reviews by itself until an organization or a repository defines one,
  so no agent reviews on Cobranch's choice, and no repository that had turned reviews off is reviewed again. People
  review and approve as before.

## The Console

- **Settings › Reviewers** lists the organization's reviewers, with add, edit and remove: the agent, whether it is
  required, its repositories, branches and paths, its instructions, and the repositories each takes today.
- **A repository's settings** list every reviewer of its pushes, the organization's and its own, read-only, each linking
  where it is defined.
- **A branch's page** lists its **Reviewers**: a row per agent reviewing its head, waiting, queued, running, failed with
  the reason, or its review, each with **Review again**, or **Start review** while it waits for a member; and a row per
  required person, with their review, that they haven't reviewed it, or why they can't approve it. Nothing asks a person
  for a review, so their row has no button.
- **The requirements** of a merge, on a branch's page and its repository's, name the approvals and each required
  reviewer. A required reviewer's request for changes blocks the merge; anyone else's shows as advice.
- **Figma first,** as every visual change ([design to code](design-system.md#screens)).

## APIs

| Today | Becomes |
| --- | --- |
| None | `GET`, `POST /v1/orgs/{org}/reviewers`; `GET`, `PATCH`, `DELETE …/reviewers/{reviewerID}`, with ETags |
| None | `GET …/repos/{repo}/reviewers`: every reviewer of the repository's pushes, both levels |
| `POST …/branches/{branch}/review` asks the AI reviewer | Takes `{"agent": "security"}`; without one, the only agent reviewing the head |
| `Branch.aiReview` | `Branch.reviewTasks`: one per agent reviewing the head |
| Check kind `ai` | Check kind `reviewer`, with the username, `principalID` and `reviewerKind` (`user` or `agent`) of who holds it, `agentID` for an agent, and state `cannot_approve` with its reason |
| The organization's reviewer in the agents' APIs | An agent like any other |

- **Data:** table `org_reviewers` (organization, agent, `required`, `repositories`, `branches`, `paths`, `instructions`,
  `include`, `max_diff_lines`, `version`), with row-level security, the audit trigger, and closed to visitors. A
  repository's reviewers live in its file.
- **MCP clients** get the new and changed operations as they get every REST operation's.

## Rollout

**Two slices, then organizations and repositories define reviewers**

![Two slices, then organizations and repositories define reviewers](review-agents/rollout.svg)

A reviewer defined right after slice 1 deploys reviews from the next push; the Console follows for managing them.

## Risks

- **Agents' reviews wait for a reviewer at the move.** People review and approve as before; until an organization or a
  repository defines a reviewer, no agent reviews its pushes by itself. The release notes say so, and the former
  reviewer's page says it reviews nowhere.
- **Statuses from before the move.** The migration works out again the statuses whose checks it retires. A required
  organization reviewer made before the move can't be matched in SQL, so that organization's Ready branches are
  Processing until their next push, review, or change to its reviewers or agents works them out again.
- **Every matching agent runs on every push.** An organization reviewer of every repository and branch is a model call
  per push; each task is its agent's spend, under its caps, as today's reviewer's is
  ([spend](agents.md#spend-and-caps)).
- **A reviewer is only as good as its instructions.** Any agent's approval counts: a repository that wants a person's
  eyes too requires one approval more, or names the people and agents it trusts under `reviewers`, by username.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| No built-in reviewer: a reviewer is an agent, the pushes it reviews and its instructions | The owner, 2026-12-14 | Agreed 2026-12-14 |
| Any number of reviewers, in the organization's settings and in a repository's `main` `/cobranch.yaml`, any agent in any number of them | The owner: organization-wide reviewers and repository ones side by side, no forced structure | Agreed 2026-12-14 |
| Each picks pushes with `repositories`, `branches` and `paths`, pattern lists with `!` exclusions, read as jobs' are | One pattern language across the file | Agreed 2026-12-14 |
| A repository can't turn off an organization's reviewer | An organization-wide reviewer is the organization's policy; its own patterns narrow it | Agreed 2026-12-14 |
| One task per agent per head, joining its matching reviewers | Two reviews by one principal would replace each other | Agreed 2026-12-14 |
| Changes requested blocks only from a required reviewer; a branch waits only for reviews that can change its outcome | The requirements say whose word is enough (the owner, 2026-12-14, replacing "any Changes requested blocks" and the wait for every running review) | Agreed 2026-12-14 |
| An organization reviewer may be `required`: its approval is required wherever it reviews | The owner, 2026-12-14: organization reviewers implicitly part of `reviewers` | Agreed 2026-12-14 |
| `approvals` and `reviewers` each stand alone or together; a named agent's approval counts toward `approvals`; an empty `reviews` block means one approval | The owner, 2026-12-14: support both, require only one | Agreed 2026-12-14 |
| `requires.reviews.reviewers` names the people and agents, by username, whose approval is required, replacing `ai` | A repository can still require a particular agent's verdict | Agreed 2026-12-14 |
| The migration keeps each former reviewer as an ordinary agent and defines no reviewer | History stays; nothing reviews on Cobranch's choice. Rejected: writing an organization reviewer for it, a built-in reviewer in all but name that would also review repositories that had turned reviews off | Agreed 2026-12-14 |
| A review agent resolves and reopens the threads it opened, by the permission anyone has on their own threads, and nobody else's | An agent is just another actor: a reviewer who accepts a fix resolves their thread ([ENG-527](https://linear.app/arikkfir/issue/ENG-527)). Rejected: resolving for it when its next review approves, which says nothing on the thread and closes what it never read | The owner, 2026-12-22 |

## Open questions

None.

Cobranch is a Kfirs project, created by Arik Kfir.

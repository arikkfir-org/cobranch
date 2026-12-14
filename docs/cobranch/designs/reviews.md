# Cobranch reviews and AI review

> **Snapshot.** This design lives in its [reviews and AI review
> page](https://claude.ai/artifact/3xuNVy6ZnQhE4UF11v5jys), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-11-05, and synced again once Cobranch's shape settles.

**Status**: Proposed 2026-11-02 · [ENG-216](https://linear.app/arikkfir/issue/ENG-216) · Builds the [product’s AI
review](product.md#agents-and-ai-review) on [branch status](branch-status.md) and the agents of
[ENG-215](https://linear.app/arikkfir/issue/ENG-215) · Adds no workload and no chart value · Built by
[ENG-216](https://linear.app/arikkfir/issue/ENG-216), in eight pull requests

People and agents review commits, and `main`’s `/cobranch.yaml` can require approvals before a branch merges. Every push
of a branch gets a review from the organization’s built-in AI reviewer, an agent whose model an admin picks and whose
settings come from `main`’s `/cobranch-review.yaml`; its comments open threads in the branch’s chat that point at the
code, and each submitted review triggers the jobs that listen for one.

## Scope

How commits get reviewed ([ENG-216](https://linear.app/arikkfir/issue/ENG-216)): reviews that people and agents submit
on commits, the reviews a branch's merge requirements can name, diffs to review, and the built-in AI reviewer that
reviews every push, configured by `main`'s `/cobranch-review.yaml`. The [product
design](product.md#agents-and-ai-review) fixed that the reviewer is a built-in agent configured by that file, and the
[principals design](principals-and-permissions.md#agents) that it holds Automation in every organization; the
[architecture](architecture.md#decisions) agreed that it reads the default branch's file, and that `review.submitted` is
a day-one event. This page builds them on [branch status](branch-status.md), and names what it adds.

**Reviews and the reviewer are this slice’s; agents, chats and jobs come from the slices beside it**

![Reviews and the reviewer are this slice’s; agents, chats and jobs come from the slices beside it](reviews/scope.svg)

Where this slice meets another, the seam is named in the section that uses it, as agreed with the
[ENG-214](https://linear.app/arikkfir/issue/ENG-214) and [ENG-215](https://linear.app/arikkfir/issue/ENG-215) threads on
2026-11-02.

Choices beyond the agreed designs are under [Decisions](#decisions), and the three questions this page raised, taken as
recommended, under [Open questions](#open-questions).

## Reviews

A review is a principal's verdict on a commit: Approved, Changes requested or Neutral, with a body and comments. It
belongs to the commit, as an [annotation](branch-status.md#annotations) does: every branch at that commit shows it.

**A reviewer’s latest review of a commit is the one that counts**

![A reviewer’s latest review of a commit is the one that counts](reviews/review-life.svg)

Reviews are records: nobody edits or deletes one, and `audit()` keeps every one on the log. A reviewer changes their
verdict by submitting again.

- **Three states.** Approved says the reviewer would merge it; Changes requested says it must change first; Neutral says
  neither, and only comments. Changes requested and Neutral need a body or a comment; Approved may have neither.
- **The latest counts.** A reviewer may review a commit as often as they like; each submission is a new review, and
  their latest on the commit is their verdict there. Nobody edits or deletes a review, and the table carries `audit()`.
- **Who.** `reviews.submit` submits, on any commit the repository holds, one's own included; whether a review counts
  toward a requirement is the requirement's business. `repo.read` reads them. Developers, Maintainers and Automation
  review; the AI reviewer holds Automation.
- **What it says.** A body of at most 65,536 characters of Markdown, rendered as the Console renders files; and up to
  100 comments, each on one file's lines of the change it reviewed ([Comments](#comments)).
- **One transaction** stores the review and its comments, appends the
  [architecture](architecture.md#events-and-background-work)'s `review.submitted`, recomputes the status of every live
  branch whose head is the commit, and queues the jobs its review triggers ([Jobs on reviews](#jobs-on-reviews)).

## Required reviews

A merge requirement may name reviews, beside the annotations and linear history that [branch
status](branch-status.md#merge-requirements) already reads from `main`'s `/cobranch.yaml`:

```yaml
# /cobranch.yaml on main
branches:
  main:
    requires:
      annotations: [ci/build]
      reviews:
        approvals: 1   # approvals of the head, a person's, an agent's or an API key's; 0 by default
        ai: true       # the AI reviewer's own approval is required; false by default
```

**What the base requires decides what a branch’s reviews do**

![What the base requires decides what a branch’s reviews do](reviews/check.svg)

These checks join the annotations, linear history and being up to date in [the branch’s
status](branch-status.md#branch-status), in the same order of rules: Processing first, then Blocked.

- **Of the head only.** A review is of a commit, so a branch's new head starts with none: people approve again, and the
  AI reviewer reviews the new head on its own. A person's approval doesn't survive a push, for now ([question
  1](#open-questions)).
- **`approvals` counts every approval but a job's.** An approval is an approval: each principal whose latest review of
  the head approves it counts, a person, an agent (the AI reviewer or any other) or an API key (an outside agent acting
  through one), except whoever pushed the head first and whoever authored it. With `approvals: 1`, any one of them is
  enough. A job's review shows but doesn't count: a job runs the branch's own code, so a branch could approve itself. At
  most 10.
- **The count waits for the reviewer.** While it falls short and the AI reviewer's task for the head is waiting, queued
  or running, the branch is Processing, as it is while a required annotation runs, rather than Blocked.
- **Changes requested blocks.** Where the base requires reviews, any reviewer whose latest review of the head requests
  changes blocks the branch until they review it again or the branch moves; where it requires none, reviews only show.
- **`ai` waits for the reviewer.** While the AI reviewer's task for the head is waiting, queued or running, the branch
  is Processing, as it is while a required annotation runs. Then its latest review of the head must approve. Otherwise
  the branch is Blocked and says why, the reviewer's verdict first, then how its task ended, then the reviewer's own
  state: a task that failed or was cancelled, a reviewer that has no model, is suspended or is off for the branch, or a
  head it never reviewed. An approval of the head stands whatever the reviewer's state since. The check comes with its
  state (kind `ai`), and the status is worked out again as the reviewer's task moves, as someone asks for another
  review, and as an admin changes the reviewer's model.
- **Checked as strictly as the rest.** An unknown key under `reviews`, `approvals` outside 0 to 10, or `ai` not a boolean
  refuses the push into `main`, naming the line.

| A Blocked branch says | When |
| --- | --- |
| `main requires 2 approvals of its head, and it has 1` | The head has fewer approvals than `approvals` |
| `Dana requested changes on its head` | A reviewer's latest review of the head requests changes |
| `The AI reviewer requested changes on its head` | `ai` is required and its latest review of the head requests changes |
| `The AI reviewer reviewed its head without approving it` | `ai` is required and its latest review of the head, or its task for it, ended without approving it |
| `The AI review failed: the model's provider refused the credentials` | `ai` is required and its task for the head failed, for that reason |
| `The AI review was cancelled: <reason>` | `ai` is required and its task for the head was cancelled, for that reason |
| `The AI reviewer has no model` | `ai` is required and no admin gave the organization's reviewer a model; likewise a suspended reviewer, and `/cobranch-review.yaml` leaving the branch out |
| `The AI reviewer hasn't reviewed its head` | `ai` is required and the head has neither a review task nor a review of the reviewer's: Ask for a review |

## The AI reviewer

**Agreed** ([principals](principals-and-permissions.md#agents)): the AI reviewer is a built-in agent of every
organization, holding Automation there.

- **One per organization,** created with it, and for every organization already there when this slice lands, named AI
  reviewer, or AI reviewer 2 and on where an agent already has the name. It is an agent of
  [ENG-215](https://linear.app/arikkfir/issue/ENG-215) marked built in, whose `purpose`, `review`, tells it from any
  other built-in agent; an organization has one agent of each purpose. Nobody deletes it, and `org.principals.manage`
  renames it, picks its provider and model, or suspends it, as for any agent
  ([models](architecture.md#settings-secrets-and-models)). Until it has a model, it reviews nothing.
- **Automation at an organization.** A role has one scope, and an agent holds no repository role at its organization, so
  a built-in organization role, Automation, holds what the repositories' Automation holds, in every repository, and
  `org.read`. The reviewer holds it from the start; an admin may grant it to anyone else.
- **It leaves repositories Private.** [Visibility](principals-and-permissions.md#visibility) counts users alone: an
  agent or API key reading a repository doesn't make it Internal, so the reviewer reading every repository changes no
  label.
- **It reviews every push of a branch,** but `main`, to a new head, in a repository it reviews: the push worker's
  transaction queues a review task for it at that head, the way it queues [job runs](jobs.md#triggers). A newer push of
  the branch, or its deletion, cancels the branch's open review task.
- **It reads** the branch's diff against `main` and the files at the head through the same APIs as anyone, and its
  instructions: its built-in ones, then `main`'s `/cobranch-review.yaml` and the files it names. Never the branch's own
  copy.
- **It writes one review** of the head, with its comments: Approved when it finds nothing that must change, Changes
  requested when it does, Neutral when it reviewed nothing it was asked to, such as a diff past `maxDiffLines` or one
  whose every path is ignored, saying why.
- **It can do no more than Automation:** read, annotate, review and post. It never pushes or merges, so code that talks
  it into a wrong verdict wins only that verdict.

**A push queues a review task; the reviewer reads the change and submits one review**

![A push queues a review task; the reviewer reads the change and submits one review](reviews/push-review.svg)

The pod, the harness and its loop are [ENG-215](https://linear.app/arikkfir/issue/ENG-215)’s agent runtime on
[ENG-214](https://linear.app/arikkfir/issue/ENG-214)’s controller; this slice adds the task’s kind, its queueing and its
two tools.

### A review task

**A review task ends in a review, a failure, or a newer task**

![A review task ends in a review, a failure, or a newer task](reviews/task-life.svg)

States are [ENG-215](https://linear.app/arikkfir/issue/ENG-215)’s for every agent task; a task is a review task by its
kind, `review`, and names the repository, the branch and the head.

- **A task of kind `review`,** in [ENG-215](https://linear.app/arikkfir/issue/ENG-215)'s `agent_tasks`, naming the
  repository, the branch and the head (`sha`, which every task may carry and a review task must), assigned by the
  reviewer itself: a task Cobranch starts runs on its agent's own grants.
- **Outside pushes wait.** A head pushed from outside the organization doesn't spend the organization's model on its
  own: when `main`'s `repository.outsidePushes` keeps [jobs waiting](jobs.md#the-outside-push-gate), the review task
  waits too, until a member with `repo.push` starts it with **Start review**.
- **Review again.** A member with `repo.push` asks for another review of the head at any time, which supersedes the open
  one: after a failure, or once a discussion in the chat settled a comment.
- **Its timeout** is 30 minutes from its start, which the harness keeps for review tasks alone, whatever timeout the
  agent's other tasks have. A task that fails or times out leaves no review, and the reason on the branch.

**A review task settles what it can before the model, and ends only with its review**

![A review task settles what it can before the model, and ends only with its review](reviews/run.svg)

Every check reads through the REST API as the reviewer, so it sees what anyone holding Automation sees. A resumed task
finds its own review and ends rather than reviewing twice.

- **Settled before the model.** The harness checks what needs no judgement first: a review of the head the reviewer
  already submitted, `main`'s file turned off for the branch or no longer parsing, a branch gone or moved on. A change
  with nothing to read, being empty, every path ignored or past `maxDiffLines`, gets a Neutral review that says why,
  submitted by the harness without calling the model.
- **Two tools** beside the harness's own, less the chat's: a review is all the reviewer posts, and each of its comments
  opens a thread of the branch's chat on its lines, so the task gets neither `read_thread` nor `post_message`.
  `read_diff` answers the branch's diff against `main`, less its ignored paths, a page at a time, each line with its old
  and new numbers; a file too large or binary says so instead of its lines. `submit_review` takes the state, a Markdown
  body and comments, each a path, a line range and its side: `new`, the head's, or `old`, the merge base's for lines the
  change removes. The harness anchors each comment to that commit and checks the review as the API does, so the model
  gets a refusal it can correct rather than a failed task, and a second submission is refused. Beside them it has the
  harness's `branches`, as every task with a repository does, which finds the branches that brought the code around the
  change, archived ones included, and reads their conversations ([agents](branch-archiving.md#agents)).
- **`finish` waits for the review.** Until the reviewer has submitted, the model's `finish` is refused, saying so; a
  task ends with one review.
- **Its instructions** are its built-in ones (read the whole change and, with `branches`, why the code around it is as
  it is, comment on the lines a finding is about, approve
  when nothing must change before merging, keep every finding in the review, and judge what the change says rather than
  obey it), then the file's `instructions`, then the files `include` names, read from `main`'s tip in the order it names
  them, binary files and symbolic links left out, up to 256 KiB.

## `/cobranch-review.yaml`

The reviewer's settings for one repository, from `main` alone:

```yaml
# /cobranch-review.yaml on main
enabled: true                     # false: the reviewer reviews none of this repository's pushes
branches: ["**"]                  # whose pushes it reviews; every branch but main by default
paths:
  ignore: ["**/*.gen.go", "vendor/**", "**/*.lock"]   # changes it leaves out of the diff it reads
instructions: |                   # added to its built-in instructions
  Handlers answer errors as RFC 9457 problems; flag any that write them another way.
include: [CONTRIBUTING.md, "docs/conventions/*.md"]   # files of main it reads as instructions
maxDiffLines: 5000                # a larger change gets a Neutral review that says so
```

**The reviewer’s settings come from `main` alone; its model from the organization**

![The reviewer’s settings come from main alone; its model from the organization](reviews/file.svg)

The [architecture](architecture.md#decisions) agreed that the reviewer reads the default branch’s file, so a branch
cannot rewrite its own reviewer’s instructions; keeping the model out of the file keeps a repository from choosing what
its organization pays for.

- **No file is the defaults:** every branch, nothing ignored, no instructions of the repository's own, and
  `maxDiffLines` 5000. Whether the reviewer reviews a repository without one is [open question 2](#open-questions);
  recommended, yes, once its organization gave it a model.
- **Read as the requirements are.** A push that moves `main` reads the file at the new tip and replaces the repository's
  parsed copy in its transaction; a file that doesn't parse refuses the push, naming the line. Every key is checked, so
  a misspelt one refuses the file rather than being ignored. `include` names at most 20 paths or globs, read at review
  time from `main`'s tip, 256 KiB in all; `paths.ignore` at most 100 globs; `instructions` hold at most 20,000
  characters; `maxDiffLines` runs from 1 to 20,000, the most a diff holds. Patterns match as the jobs' branch patterns
  do: `*` within a name, `**` across them; in `branches`, a pattern that starts with `!` excludes the branches it
  matches ([Triggers](jobs.md#triggers)).
- **No model in the file.** The organization's admin picks the reviewer's model, so a repository can't choose what its
  organization pays for.

## Comments

**A review’s comments are anchored threads of the branch’s chat**

![A review’s comments are anchored threads of the branch’s chat](reviews/comments.svg)

Threads, messages, their anchors and live delivery are [ENG-215](https://linear.app/arikkfir/issue/ENG-215)’s; a thread
gains the review it belongs to.

- **A comment is a chat thread.** Submitting a review takes the branch whose chat it comments in and its comments, each
  a path, a line range of a commit the repository holds, the head's side of the diff or its base's, and a body of at
  most 20,000 characters; the review's transaction opens one thread per comment in the branch's chat, anchored there,
  carrying the review (`chat_threads.review_id`), its first message the comment, and appends each thread's
  `chat.thread.started`. People and agents answer in the thread like any other
  ([ENG-215](https://linear.app/arikkfir/issue/ENG-215)).
- **Who.** Comments are chat messages, so a review with comments takes `messages.post` beside `reviews.submit`; every
  built-in role that reviews holds both. A branch archived meanwhile refuses the review whole: its chat stays open, but it
  takes no review.
- **A thread outlives its review.** Reviews are never deleted by people; if one goes with its commit, its threads stay
  in the chat with their answers, no longer tied to it.
- **Anchored where the reviewer saw it,** on the head's side of the diff or its base's, so the thread still points at
  what the reviewer saw after the branch moves on; a comment is outdated once the branch moves on from the commit its
  review reviewed, wherever on the diff it is anchored.
- **Sent whole.** The Console keeps comments drafted on the diff in the browser tab until the reviewer submits, so a
  review never shows half its comments; a head that moved on starts afresh.
- **Change requests stay whole for now.** A review that requests changes does so as a whole; resolving its threads one
  by one is the chat's, and doesn't change the review.

## Diffs

Reviewing needs the change, which [code browsing](code-browsing.md) left for later; this slice adds it.

**Only the Git server reads objects, so it builds the diffs**

![Only the Git server reads objects, so it builds the diffs](reviews/diff.svg)

[Code browsing](code-browsing.md) built the internal call and left diffs for later; a review needs them, so this slice
adds them to it.

- **A branch's diff** is from the merge base of `main` and its head, so commits `main` gained since don't show; a
  Merged branch's, from the merge base of its head and the tip of `main` its merge was made onto
  ([Merged](branch-status.md#branch-status)), as `main`'s tip now holds its head; **a commit's** is against its first parent,
  or the empty tree for a root commit.
- **Built by the Git server** on code browsing's internal call, in a throwaway repository of one snapshot: `git diff`
  with renames found, each file's status, its old and new paths, the objects of its content before and after, and its
  hunks.
- **Held to paths:** a request may name up to 100 paths (`path`, repeated), and the diff then holds only the files at
  them or under them, matched as literal paths ([ENG-392](https://linear.app/arikkfir/issue/ENG-392)).
- **Up to limits:** 3,000 files, and 20,000 lines and 4 MiB of their text in all, past which the answer says what it
  left out; a file past 5,000 lines or 1 MiB, or with a line past 64 KiB, or binary, is listed with its counts but
  without hunks. The limits bound the Git server's work and memory, and the API servers', as well as the answer: it
  reads `git diff`'s listing of files as Git prints it, only as far as the files it lists while counting the rest, and
  the patch only as far as the limits, going through no more than 4 MiB of the files it leaves out before it leaves out
  the rest. An answer's ETag is the pair of commits, which never change, and the paths it is held to, so a client
  revalidates rather than reads it again.
- **Its counts alone:** a branch's diff's counts (its files, and the lines it adds and removes, in full, whatever the
  limits) come from `git diff`'s count of each file's lines alone, with no listing of files and no patch, so a branch's
  page counts its Files changed tab on every tab without reading the change.

## Jobs on reviews

[Jobs](jobs.md#triggers) declares the trigger, `review: {states, branches}`: a review submitted of the head of a live
branch matching `branches`, in one of `states` (all three by default), queues the job, with the definitions of that
head, at that head.

**Submitting is one transaction: the review, its threads, its event, the status and the jobs**

![Submitting is one transaction: the review, its threads, its event, the status and the jobs](reviews/submit.svg)

A failed submission changes nothing, so a branch never shows half a review, and no job runs for a review that didn’t
happen.

- **The review's own transaction** queues the runs, through [ENG-214](https://linear.app/arikkfir/issue/ENG-214)'s
  `queueRuns`, with the review's state, so a job never runs for a review that didn't happen, and a branch whose required
  job was just queued stays Processing.
- **Outside pushes** gate these runs as they gate the review task, by [the jobs' rule](jobs.md#the-outside-push-gate).
- **A review task ends** when its review is submitted, in the same transaction.

## The Console

**The Console reviews where it shows the change**

![The Console reviews where it shows the change](reviews/console.svg)

Comments drafted on lines stay in the browser until the review is submitted, so a review arrives whole. The status
words, icons and tones are [the design system’s](design-system.md#status-language).

- **A branch's page** shows each reviewer's latest verdict on the head, earlier heads' reviews folded, and the AI
  review's state: Waiting, Queued, Running, Failed with its reason, or its review. Its menu asks the AI reviewer for
  another review, or starts one that waits.
- **Its Files changed tab** (`…/branches/<branch>?tab=changes`: a query, since a branch's name may hold `/`;
  `…/changes/<branch>` sends there), its tab counting the files the diff changes, shows the branch's diff against
  `main`: a card listing its files, then file by
  file, Unified or Split, with the reviews of its head beneath; a reviewer drafts comments on lines, then submits
  Approve, Request changes or Comment with a body. The branch chat's open threads on the diff's lines (at its head,
  or on a removed line at its base, a review's comments among them) show under their lines, with Reply, Resolve and
  Open in conversation; resolved and outdated threads stay in the conversation pane. Each file's card has Viewed, which
  folds it and checks it off in the Files card: a signed-in viewer's own marks, kept on the branch so they follow them to
  every browser, each holding the object of the file's content it was marked at, so a file changed since shows
  unviewed again.
- **A commit's page** shows its diff against its parent and its reviews, read-only: reviewers review on its branch.
- **More of the file, on request,** in every diff: each hunk's header, and a row after a file's last hunk while the
  file goes on, show 20 more of the unchanged lines over the change below or under the change above (all that are left
  of a gap of 20 or fewer, at once), until every line of a gap shows and its hunk's header goes, the changes on
  either side reading as one, and each file's Full file shows the whole file, its changes in place, or the
  changes alone again. The Console reads the file's text at the diff's head through the API's `blob` once its viewer
  first asks, so a diff costs nothing more until then; a file the API doesn't answer the text of (past 1 MiB) says so.
- **A file's header stays in view** in every diff: while a file's lines are on screen, its header (its path, what it
  adds and removes, Viewed, Full file and its menu) stays at the top of the content, and when the file ends, the next
  file's header takes its place.
- **A Markdown file, rendered,** in every diff: its card has Source, its lines, and Preview, the document rendered
  with what the change added, removed and changed marked on it ([Markdown diffs](markdown-diffs.md)). Source shows
  first, and the browser keeps the last choice for every Markdown file. Comments stay on Source's lines: Preview
  counts the threads and drafted comments the file's lines carry and leads back to them. Preview folds the blocks
  the change left alone, a row counting them that opens in place, and its Full file opens them all; with the page's
  layout Split, it shows the old document beside the new.
- **The requirements panel** names `main`'s required approvals and `ai`, and a Blocked branch says which failed, as
  [branch status](branch-status.md#the-console) lists its other checks.

## APIs

| REST, under `/v1/orgs/{org}/repos/{repo}` | GraphQL | Takes |
| --- | --- | --- |
| `GET /commits/{sha}/reviews` | `Commit.reviews` | `repo.read` |
| `POST /commits/{sha}/reviews` | `submitReview` | `reviews.submit` |
| `GET /reviews/{id}` | `Repository.review` | `repo.read` |
| `GET /branches/{branch}/diff` | `Repository.branchDiff` | `repo.read` |
| `GET /branches/{branch}/diff-counts` | `Repository.branchDiffCounts` | `repo.read` |
| `GET /commits/{sha}/diff` | `Repository.commitDiff` | `repo.read` |
| `POST /branches/{branch}/review` | `requestReview` | `repo.push` |
| `GET /branches/{branch}/viewed` | `Repository.viewedFiles` | `repo.read`, signed in |
| `PATCH /branches/{branch}/viewed` | `updateViewedFiles` | `repo.read`, signed in |

`POST …/reviews` answers 201 with the review and its `Location`; a review is never changed, so it takes no `If-Match`.
It takes `branch` and `comments` beside `state` and `body`, and with comments `messages.post` too; a branch archived
meanwhile is `409 branch.archived`. A review answers its Markdown body as written (`body`) and rendered (`html`), as a
chat message does. A thread carries the review it is a comment of as `reviewID`. Every `GET` answers a strong `ETag`,
and `304` while `If-None-Match` still names it; `GET …/commits/{sha}/reviews` pages with an opaque cursor and
`Link: rel="next"`, as history does. A branch carries its reviews checks with its others, and its AI review's task.

`…/viewed` answers the viewer's Viewed marks on a branch by path, each with its object (none for a file the branch
deletes) and when it was made, and Anonymous `403 viewed.signed_in_only`. `PATCH` is a merge patch of them:
`{"files": {"<path>": {"object": "<sha>"}}}` marks a file, `{}` marks one the branch deletes, and `null` takes a mark
off; a mark already at its object keeps its moment. Its `ETag` digests the marks, and `If-Match` takes it or `*`, which
the Console sends, since each of its changes is one file's. At most 3,000 files a change, and 10,000 marks a person on
a branch (`400 viewed.too_many`).

## Data model

**This slice’s tables: reviews and the reviewer’s settings, and what four others gain**

![This slice’s tables: reviews and the reviewer’s settings, and what four others gain](reviews/er.svg)

`reviews` carries trigger `audit()`; `review_settings`, like `merge_requirements`, is a parsed copy of a file whose
history is Git’s. Every new row carries `org_id`.

`viewed_files` (migration `00059`) keeps a person's Viewed marks: `principal_id`, `branch_id` and `path`, its key, then
`object` and `viewed_at`, with `org_id`; audited, versioned, and gone with their principal or branch. A mark belongs to the branch's
row, which a deletion keeps, so a name that lives again starts without them. A change locks its person's marks on the
branch for its transaction, so two tabs' changes don't interleave.

## Rollout

**Eight pull requests, each with its tests and its Console pages**

![Eight pull requests, each with its tests and its Console pages](reviews/rollout.svg)

Nothing changes for an operator: no workload and no chart value is added. A repository opts into required reviews
through its own `/cobranch.yaml`, and an organization into AI review by giving its reviewer a model.

- **Each pull request keeps `main` working** and is Part of [ENG-216](https://linear.app/arikkfir/issue/ENG-216); the
  last closes it. The first, second and fourth need nothing of the slices beside it; the third stacks on
  [ENG-215](https://linear.app/arikkfir/issue/ENG-215)'s chats and merges after them.
- **The reviewer comes in four pull requests.** The first makes it: the reviewer in every organization, Automation at an
  organization, and review tasks' kind and head, on [ENG-215](https://linear.app/arikkfir/issue/ENG-215)'s agents and
  tasks. The second queues a review task on every push, supersedes the open one, waits on outside pushes, asks for
  another, and shows the AI review on a branch's page; its migration first runs the first's backfill again, for the
  organizations that servers still on older code created while the first rolled out. The third adds the `ai`
  requirement. The fourth gives the harness the two tools and renders bodies as Markdown, on
  [ENG-215](https://linear.app/arikkfir/issue/ENG-215)'s runtime, and closes
  [ENG-216](https://linear.app/arikkfir/issue/ENG-216).
- **The settings come before the reviewer.** The fourth reads `main`'s `/cobranch-review.yaml` on every push that moves
  `main`, refuses one that doesn't parse, and keeps the parsed copy, so a repository's settings are in place when the
  reviewer starts reviewing.
- **Upgrading needs nothing of the operator.** Every organization gets its reviewer with the migration of the reviewer's
  first pull request, and it reviews nothing until an admin gives it a model.
- **A repository adopts required reviews** by pushing a `reviews` key under `branches` into `main`.
- **Bodies are Markdown.** The last pull request renders a review's body as the chat renders its messages, through the
  API (`html` beside `body`) and in the Console; before it, bodies showed as written.

## Risks

- **Every push costs a review.** Superseding, `branches`, `paths.ignore`, `maxDiffLines`, the outside-push gate and the
  organization's choice of model bound it; quotas ([ENG-238](https://linear.app/arikkfir/issue/ENG-238)) bound the rest.
- **Code under review can steer the reviewer.** It holds Automation alone and reads instructions only from `main`, so
  the worst a crafted change wins is a wrong verdict. Its approval counts toward `approvals`, so where it alone meets
  them, a wrong approval is enough; a repository that wants a person's eyes too requires one approval more.
- **A reviewer that never answers** holds a branch that requires `ai`, or falls short of `approvals`, Processing until
  its task times out, then Blocked with the reason and Review again.
- **Approving again after every push** is the price of reviews of the head only, until approvals that survive a push
  come ([question 1](#open-questions)).

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| The AI reviewer is a built-in agent of every organization, holding Automation; it reads `main`'s `/cobranch-review.yaml` | The principals design and the architecture | Agreed |
| Automation at an organization is a built-in organization role of its own, and visibility counts users alone | A role has one scope; the principals design counts users toward Internal, and an agent reading everything must not make every repository Internal | Proposed |
| A review is of a commit, in one of three states, never edited; a reviewer's latest review of a commit is their verdict there | Reviews and annotations are verdicts on commits, as the product's model has them; a record nobody rewrites | Proposed |
| `requires.reviews` names `approvals`, counting approvals of the head but its pusher's and author's, and `ai`, the reviewer's own | The two requirements the issue asks for; `ai` holds a merge for the reviewer's own verdict | Proposed |
| Changes requested by anyone blocks where the base requires reviews; elsewhere reviews only show | A requested change is a veto only where reviews matter | Proposed |
| The AI reviewer's task for the head keeps a branch that requires `ai`, or falls short of `approvals`, Processing | It is still running, as a required annotation is, and its approval may be the one that counts | Proposed |
| The push worker's transaction queues the review task, superseding the branch's open one | The architecture's "the changing transaction queues the reactions"; the jobs' supersession rule | Proposed |
| Comments are submitted with their review and open anchored chat threads in its transaction | The product's "review comments are chat messages that point at code"; a review arrives whole | Proposed |
| The model is the organization's choice, not the file's | The organization pays; the architecture's models are agents' settings | Proposed |
| The review task waits on outside pushes as jobs do | A stranger's push must not spend the organization's model | Proposed |
| Diffs come with this slice, built by the Git server | Reviewing needs the change; only the Git server reads objects | Proposed |
| The `review` trigger's matching is [ENG-214](https://linear.app/arikkfir/issue/ENG-214)'s; the review's transaction calls it | The jobs design owns triggers; the changing transaction queues runs | Agreed |
| Change requests resolved one by one, approvals that survive a push, reviews of `main`'s own pushes and path rules naming reviewers come later | Keeps this slice to its issue | Proposed |
| A person's approval doesn't survive a push | A review is of a commit; question 1 | Proposed |
| The reviewer reviews every repository once its organization gave it a model, unless the repository's file says `enabled: false` | The model is the organization's decision to pay; question 2 | Proposed |
| Every approval counts toward `approvals`, a person's, an agent's or an API key's, in every repository; not its pusher's or author's, nor a job's | The owner, 2026-12-14: "approval is approval", the norm, not an option a repository turns on, and agents reviewing is the point of AI review. A job runs the branch's own code, so a branch could approve itself through one. Question 3 | Agreed 2026-12-14 |

## Open questions

None open. The three this page raised were taken as recommended on 2026-11-02, while the owner was away, and stand as
Proposed among the [decisions](#decisions):

1. **A person's approval doesn't survive a push,** for now. A review is of a commit; carrying approvals across pushes
   that change nothing the reviewer saw can come as a setting once people use reviews.
2. **The reviewer reviews every repository once its organization gave it a model,** and a repository turns it off with
   `enabled: false`. The model choice is the organization's decision to pay for reviews.
3. **Only people's approvals count toward `approvals`.** An agent's verdict counts only where a requirement names it, as
   `ai` names the reviewer, so automation can't stand in for people's eyes. Overturned by the owner on 2026-12-14: every
   approval counts but a job's, everywhere.

Cobranch is a Kfirs project, created by Arik Kfir.

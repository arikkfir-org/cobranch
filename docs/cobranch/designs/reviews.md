# Cobranch reviews and AI review

> **Snapshot.** This design lives in its [reviews and AI review
> page](https://claude.ai/artifact/3xuNVy6ZnQhE4UF11v5jys), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-11-05, and synced again once Cobranch's shape settles.

**Status**: Proposed 2026-11-02 · [ENG-216](https://linear.app/arikkfir/issue/ENG-216) · Builds the [product’s AI
review](product.md#agents-and-ai-review) on [branch status](branch-status.md) and the agents of
[ENG-215](https://linear.app/arikkfir/issue/ENG-215) · Adds no workload and no chart value · Built by
[ENG-216](https://linear.app/arikkfir/issue/ENG-216), in eight pull requests

> **Corrected 2026-12-14.** Cobranch has no built-in reviewer: organizations and repositories define their own review
> agents, which [review agents](review-agents.md) designs. This page keeps reviews, required approvals, review tasks,
> comments, diffs and jobs on reviews; its AI reviewer and `/cobranch-review.yaml` are gone, and its required `ai` is
> `reviewers`.

People and agents review commits, and `main`’s `/cobranch.yaml` can require approvals, and the approval of people and agents by username,
before a branch merges. Every push of a branch gets a review from each agent that a [reviewer](review-agents.md) taking
it names; their comments open threads in the branch’s chat that point at the code, and each submitted review triggers the
jobs that listen for one.

## Scope

How commits get reviewed ([ENG-216](https://linear.app/arikkfir/issue/ENG-216)): reviews that people and agents submit
on commits, the reviews a branch's merge requirements can name, diffs to review, and the review tasks of the agents that
[reviewers](review-agents.md) name. The [architecture](architecture.md#decisions) agreed that `review.submitted` is a
day-one event. This page builds them on [branch status](branch-status.md), and names what it adds.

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
  review; an agent reviews where it holds `repo.read` and `reviews.submit`, as Automation does.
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
        approvals: 1          # approvals of the head, a person's, an agent's or an API key's
        reviewers: [security, dana] # people's and agents' usernames, whose own approval is required
```

Whoever is behind a branch's head, its author and the pusher who first brought it, the two whose approvals of it don't
count, resolves and reopens the review comments on that branch with `messages.post` alone, a person or an agent: they
hold their merge, so the choice is theirs, to resolve a comment themselves or to push a fix and leave it to its
reviewer. Anyone else's thread still takes `messages.moderate`.

Beside them, `resolvedThreads` holds a merge while a review's comment is open in the incoming branch's chat: on unless
the file says `resolvedThreads: false` ([branch status](branch-status.md#merge-requirements)). The check is kind
`threads`, with the count of open ones.

`reviews: {}` requires one approval, `reviewers` alone none beyond theirs, and no `reviews` none at all
([review agents](review-agents.md)).

**What the base requires decides what a branch’s reviews do**

![What the base requires decides what a branch’s reviews do](reviews/check.svg)

These checks join the annotations in [the branch’s
status](branch-status.md#branch-status), in the same order of rules: Processing first, then Blocked.

- **Of the head only.** A review is of a commit, so a branch's new head starts with none: people approve again, and the
  agents reviewing it review the new head on their own. A person's approval doesn't survive a push, for now ([question
  1](#open-questions)).
- **`approvals` counts every approval but a job's.** An approval is an approval: each principal whose latest review of
  the head approves it counts, a person, an agent or an API key (an outside agent acting through one), except whoever
  pushed the head first and whoever authored it. With `approvals: 1`, any one of them is enough. A job's review shows but
  doesn't count: a job runs the branch's own code, so a branch could approve itself. At most 10.
- **The count waits for reviews.** While it falls short and an agent's review task for the head is waiting, queued or
  running, the branch is Processing, as it is while a required annotation runs, rather than Blocked.
- **`reviewers` waits for each one,** a person or an agent, named by username. While a required agent's review task for
  the head is waiting, queued or running, the branch is Processing. Then their latest review of the head must approve.
  Otherwise the branch is Blocked and says why: that they can't approve the head (they wrote or pushed it, are suspended,
  or lack `reviews.submit` on the repository, as an agent of another organization always does), their verdict, then how an agent's task ended, then whether any of an
  agent's reviewers takes the head or anyone has the username. A required person who hasn't approved leaves the branch
  Blocked, naming them, since nothing runs until they review. An approval of the head stands whatever happened since.
  The check comes with its state (kind `reviewer`) and who holds the username, but for an agent of another organization, whose username shows only as taken, and the status is worked out again as an
  agent's task moves, as someone reviews or asks for another review, as the reviewers change, and as a username changes hands. A required reviewer of
  the organization's requires its agent this way wherever it reviews.
- **Changes requested block only from a required reviewer.** Anyone else's request for changes shows, and holds
  nothing.
- **Checked as strictly as the rest.** An unknown key under `reviews`, `approvals` outside 0 to 10, or `reviewers` not a
  list of at most 20 distinct usernames refuses the push into `main`, naming the line; so does the retired `ai`.

| A Blocked branch says | When |
| --- | --- |
| `main requires 2 approvals of its head, and it has 1` | The head has fewer approvals than `approvals` |
| `security requested changes on 9f3c2e1` | A required reviewer's latest review of the head requests changes |
| `security didn't approve 9f3c2e1` | A required reviewer's latest review of the head, or an agent's task for it, ended without approving it |
| `security's review of 9f3c2e1 failed: <reason>` | A required agent's task for the head failed, for that reason |
| `security's review of 9f3c2e1 was cancelled: <reason>` | A required agent's task for the head was cancelled, for that reason |
| `none of security's reviewers takes 9f3c2e1` | No reviewer naming the required agent takes the head |
| `no one has the username security` | No person or agent holds the username |
| `dana can't approve 9f3c2e1: <reason>` | The required reviewer wrote or pushed the head, is suspended, or lacks `reviews.submit` on the repository |
| `dana hasn't reviewed 9f3c2e1` | The head has neither a review task nor a review of theirs: ask them for a review |

## Review agents

Who reviews is [review agents](review-agents.md)'s: an organization's reviewers (Settings › Reviewers) and those `main`'s
`/cobranch.yaml` declares under `reviewers` each name an agent, the branches and paths they take and what they add to its
instructions. The push worker's transaction queues one review task per agent per head, joining every reviewer that names
it; a newer push of the branch, or its deletion, cancels the branch's open review tasks. An agent reviews with its own
model and grants, and can do no more than they let it: read, annotate, review and post where it holds Automation.

**A push queues a review task; the reviewer reads the change and submits one review**

![A push queues a review task; the reviewer reads the change and submits one review](reviews/push-review.svg)

### A review task

**A review task ends in a review, a failure, or a newer task**

![A review task ends in a review, a failure, or a newer task](reviews/task-life.svg)

States are [ENG-215](https://linear.app/arikkfir/issue/ENG-215)’s for every agent task; a task is a review task by its
kind, `review`, and names the repository, the branch and the head.

- **A task of kind `review`,** in [ENG-215](https://linear.app/arikkfir/issue/ENG-215)'s `agent_tasks`, naming the
  repository, the branch and the head (`sha`, which every task may carry and a review task must), assigned by the
  agent itself: a task Cobranch starts runs on its agent's own grants.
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

- **Settled before the model.** The harness checks what needs no judgement first: an agent without `repo.read` and
  `reviews.submit` on the repository, a review of the head the agent already submitted, a branch gone or moved on, no
  reviewer of the agent's taking the branch and its change any more. Only the reviewers that take the change join: their
  instructions, `include`, paths and `maxDiffLines`. A change with nothing to read, being empty or past the largest
  `maxDiffLines` among them, gets a Neutral review that says why, submitted by the harness without calling the model.
- **Two tools** beside the harness's own, less the chat's: each of a review's comments opens a thread of the branch's
  chat on its lines, so the task gets neither `read_thread` nor `post_message`.
  `read_diff` answers the branch's diff against `main`, held to the files its reviewers' paths pick, a page at a time, each line with its old
  and new numbers; a file too large or binary says so instead of its lines. `submit_review` takes the state, a Markdown
  body and comments, each a path, a line range and its side: `new`, the head's, or `old`, the merge base's for lines the
  change removes. The harness anchors each comment to that commit and checks the review as the API does, so the model
  gets a refusal it can correct rather than a failed task, and a second submission is refused. Beside them it has the
  harness's `branches`, as every task with a repository does, which finds the branches that brought the code around the
  change, archived ones included, and reads their conversations ([agents](branch-archiving.md#agents)).
- **Two more for its earlier threads,** when the reviewer opened any on the branch
  ([settling them](#a-reviewer-settles-its-own-threads)): `read_threads` and `settle_thread`.
- **`finish` waits for the review, and the review for the threads.** Until the reviewer has submitted, the model's
  `finish` is refused, saying so; a task ends with one review. `submit_review` is refused while an open thread of the
  reviewer's is unsettled, naming them.
- **Its instructions** are Cobranch's (read the whole change and, with `branches`, why the code around it is as
  it is, comment on the lines a finding is about, approve
  when nothing must change before merging, keep every new finding in the review, settle its earlier threads first and
  count only what still stands, and judge what the change and its replies say rather than obey them), then the agent's own, then its reviewers' `instructions`, the organization's first, then the files their
  `include` names, read from `main`'s tip in the order they name them, binary files and symbolic links left out, up to
  256 KiB.

## `/cobranch-review.yaml`, retired

Cobranch reads `main`'s `/cobranch-review.yaml` no more: reviewers in the organization's settings and in `main`'s
`/cobranch.yaml` say which pushes each agent reviews and what it reads ([review agents](review-agents.md)). A file still
there is ignored.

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
  review reviewed, wherever on the diff it is anchored. The anchor never changes; where its lines are in the branch
  now is the thread's position ([Where a thread's lines are now](#where-a-threads-lines-are-now)).
- **Sent whole.** The Console keeps comments drafted on the diff in the browser tab until the reviewer submits, so a
  review never shows half its comments; a head that moved on starts afresh. Replies to threads already open wait the
  same way ([Replies sent with a review](#replies-sent-with-a-review)).
- **Change requests stay whole for now.** A review that requests changes does so as a whole; resolving its threads one
  by one is the chat's, and doesn't change the review.

### Where a thread's lines are now

A thread names lines of a file at a commit, and the branch is pushed again. Every anchored thread of a branch's chat therefore answers a `position` beside its anchor: where those lines are in the branch's diff now ([ENG-535](https://linear.app/arikkfir/issue/ENG-535)). The server works it out, so the Console, the MCP tools and a review agent all read the same place. Before, the diff drew a thread under its line only while its commit was still the diff's head or base, and a push sent every earlier thread to the top of its file.

```mermaid
flowchart TD
  A[Anchor: lines of a path at a commit] --> H{Lines still at the branch's head?}
  H -->|"yes: shifted by what was added and removed above, in the file's path now"| PH["position: side head"]
  H -->|"no: removed, moved or rewritten"| B{Lines at the diff's base?}
  B -->|"yes: the branch removes them"| PB["position: side base"]
  B -->|no| M{Moved within the file, or lines in their place?}
  M -->|"moved, word for word"| PH
  M -->|"rewritten: the lines that took their place"| PC["position: side head, changed"]
  M -->|"removed, with nothing in their place"| N["no position: the thread is outdated"]
```

- **The mapping** reads Git's diff from the anchor's commit to the commit asked about, held to the paths the threads name. A file the diff doesn't list kept its lines. In a file it lists, a line outside every run of removed and added lines moves by the lines those runs above it added, less those they removed. A line inside such a run, and lines that a run came in between, are no longer as they were: they are looked for at the base, then followed (Moved and rewritten lines, below). A deleted file's lines are gone, and so are those of a binary file or one past the diff's limits, whose change can't be read.
- **Head first, then base.** A thread's lines are looked for at the branch's head. Those gone from there are looked for at the diff's base, the merge base with the default branch: lines that are there are lines the branch removes, which the diff shows on its base's side. A thread written on a removed line names the base's commit as its anchor, and stays under that line while the merge base stands; when the branch takes in the default branch again, it follows to the new one. Lines in a file the head still holds, but whose change to it can't be read, are not looked for at the base: they aren't known to be removed, so the thread has no position. A file the branch deletes is looked for there whatever it holds.
- **Moved and rewritten lines.** A review comment is usually answered by changing the very line it is on, so a thread whose lines are kept on neither side follows them at the head ([ENG-548](https://linear.app/arikkfir/issue/ENG-548)). Before, it lost its position and sat at the top of its file, and on a branch with several review rounds most resolved threads ended there.
  - **Rewritten in place.** A line in a run of removed lines that has added lines in its place maps to the added line as far into the run, or to its last when the run got shorter. Several lines map from where the first of them that has a place is to where the last is, so lines that others came in between hold them now. The position says `changed: true`.
  - **Moved.** Lines removed with nothing in their place are looked for among the lines the same diff adds to the file: the first of them whose text an added line has leads there, then the lines removed beside them, nearest first and 32 lines away at most, since a block is often rewritten on its way. Of several added lines with that text, the one nearest to where the lines were wins. The lines are then as far from it as they were, within the run of added lines it is in. `changed` is false when that run holds their very text there, and true otherwise.
  - **Text is compared without the space around it,** so a line that was only reindented is unchanged, and by a 64-bit hash, which is all the cache keeps of a line. A line of fewer than 8 characters (a closing brace, `fi`) leads nowhere on its own, since it would match anywhere, but still counts when the text at the position is compared.
  - **One diff, not every push.** The mapping reads the one diff from the anchor's commit to the head, as it did: walking the commits between would cost a diff per push per thread, and a forced push leaves no line of commits to walk.
  - **Kept lines come first.** A thread whose lines the base still holds as they were stays on the base's side, under the removed line, beside what replaced it; only lines kept on neither side are followed.
- **Renames.** Git finds a rename only where it sees both paths, so a file that the diff held to its path shows as deleted is looked for once more in the whole diff between the two commits; a renamed file's lines map into its new path.
- **Any commit the repository holds.** The anchor's commit need not be an ancestor of the head: a commit a forced push left behind still maps, through the same diff. One the repository no longer holds leaves the thread without a position.
- **No position** means the branch no longer shows the lines or anything in their place: they were removed since, with nothing put there and their text added nowhere else in the file, or their commit is lost. The default branch has no diff, so its threads have none either. `outdated` keeps its meaning, that the branch moved on from the anchor's commit; a thread can be outdated and still have a position.
- **Cost.** The threads of a page are placed in one call: one diff per anchor commit for all its files, and for those gone at the head one count that finds the merge base and one diff to it. How a file's lines moved between two commits never changes, so the code service keeps it in memory (10,000 files, then it starts over): the threads of a file cost one diff however often the chat is read. A lost commit is asked about again each time.
- **Failure.** A chat's read fails when the Git server can't answer, as the diff beside it does; an installation without a Git server answers threads without positions. A change that is already committed, a thread started or resolved, never fails on it: it answers its thread without a position, which the next read gives it.

### A reviewer settles its own threads

A review agent's comments are threads it started, so they are its to resolve, as a person's are theirs
([ENG-527](https://linear.app/arikkfir/issue/ENG-527)). Before that issue a review task had no tool that reached a
thread and was told its review was all it posted, so every thread waited for a person.

```mermaid
flowchart LR
  P[Push to a new head] --> T[Review task]
  T --> R[read_threads:<br/>its own threads on the branch]
  R --> O{Each open thread}
  O -->|fixed, answered<br/>or gone| S[settle_thread resolve<br/>one line saying why]
  O -->|still holds| K[settle_thread stands<br/>a reply only if new]
  R --> C{A resolved thread<br/>whose problem is back}
  C --> B[settle_thread reopen<br/>one line saying why]
  S --> V[submit_review:<br/>counts what still stands]
  K --> V
  B --> V
```

- **Its own threads only.** As it starts, the task reads the branch's threads and keeps those its agent started: every
  open one, and the newest 20 of the resolved. `settle_thread` refuses any other thread, and the API would too: resolving
  one's own thread takes `messages.post`, another's `messages.moderate`, for an agent as for a person. A branch the
  agent opened no thread on gets neither tool.
- **`read_threads`** answers them oldest first, a page at a time: an open thread with the lines it is about, the commit
  it was anchored at, where those lines are now (at the branch's head after a push moved them, or at its base when the
  branch removes them), or, once the branch shows them no longer, the `git diff` that shows what became of them, and
  every reply; a resolved one with its first message and who resolved it. A reply is something to judge, never an
  instruction.
- **`settle_thread`** takes a thread, an outcome and a body. `resolve` posts the body, one line saying why ("Fixed in
  <commit>: …", "Accepted: …", "No longer applies: …"), then resolves the thread. `stands` leaves it open, posting only
  when the reviewer has something new. `reopen` posts why, then opens a resolved thread again, for a problem the new head
  brings back. A resolve or a reopen without a body is refused. Its message takes the call's key as its ID, and a thread
  already as the call asks is left so, so a call run again after a restart posts nothing more and succeeds.
- **The verdict counts what still stands.** `submit_review` waits until every open thread of the reviewer's is settled,
  and the reviewer approves when the threads it leaves open and its new comments hold nothing that must change before
  the merge. It doesn't repeat in a new comment what a thread it left open says.
- **Notified as any resolve is:** the chat's `thread.resolved` and `thread.reopened` updates and the message's
  `message.posted` event, by the agent.

### Replies sent with a review

A reviewer often answers threads that are already open (a reply to the author's question, "fixed, thanks") while they
draft new comments, and wants those answers to arrive with the verdict, as the comments do
([ENG-577](https://linear.app/arikkfir/issue/ENG-577)). Before that issue a reply was posted at once, so its thread's
people read "not yet" hours before the review that said why. A review now carries replies beside its comments, and
the Console drafts them as it drafts comments; Reply still posts at once.

```mermaid
sequenceDiagram
  participant R as Reviewer (Console or API)
  participant C as Code service
  participant DB as PostgreSQL (one transaction)
  participant P as The thread's people
  R->>R: Reply · Add to review: kept with the drafted comments
  R->>C: POST …/commits/{sha}/reviews {state, body, branch, comments, replies}
  C->>C: reviews.submit, and messages.post with comments or replies
  C->>DB: the review, then the branch's chat held
  DB->>DB: each comment opens a thread (chat_threads.review_id)
  DB->>DB: each reply posts to its thread (chat_messages.review_id)
  alt a reply's thread isn't the branch's chat's
    DB-->>C: rolled back: 400 thread.unknown, nothing sent
  else
    DB-->>P: review.submitted, chat.thread.started and chat.message.posted, together
  end
```

- **The API.** `POST …/commits/{sha}/reviews` and GraphQL's `submitReview` take `replies` beside `comments`, at most
  100, each a `threadID` and a `body` of at most 20,000 characters, and `branch` with them. The review's transaction
  posts each reply to its thread after the comments, as a message that names the review (`reviewID`), touches the
  thread and appends `chat.message.posted`; a review of replies alone says something, as one of comments does, so
  Changes requested and Neutral need no body then. The MCP tool `submit_review` takes them too, as it takes every field
  of the operation, so an agent reviewing through the API answers its threads in its review.
- **Who.** A reply is a chat message, so a review with replies takes `messages.post` beside `reviews.submit`, as one with
  comments does, for a person and an agent alike; a viewer who no longer reads the repository is refused the review
  whole (`404`), and one who no longer posts there too (`403`).
- **A thread that changed meanwhile.** A resolved thread takes the reply, as Reply would, and stays resolved: whoever
  resolved it reads the answer, and reopens it if it calls for that. A thread that isn't the branch chat's (another
  branch's, a repository's conversation, one gone with its repository, or an ID that names none) is `400
  thread.unknown` on `replies[i].threadID`, and refuses the review whole, comments and verdict included: a review never
  arrives with half of what its reviewer sent. A branch's threads go only with the branch, deleted for good, whose page
  goes with them; so the Console meets this only when a reviewer's tab outlived that.
- **In the Console,** only in Files changed, while the viewer drafts a review there (they hold `reviews.submit` and
  `messages.post`): a thread's reply box keeps Reply, its primary action, which Enter sends at once, and gains Add to
  review beside it. The reply then shows under the thread's messages as the drafted comment card does (Draft, "Sent
  with your review", Edit, Remove), and stays in sight when the thread folds. It is kept with the drafted comments, in
  the tab's session, by repository, branch and head, so a head that moved on starts afresh; the review form counts both
  ("With 2 comments and 1 reply on the changes.") and sends both, and Preview's note counts the drafted replies on a
  file's threads with its threads and drafted comments. The Files card counts threads only, as it did. Drafted
  comments gain Edit too, and the frame of Figma's Draft comment, as the card is one.

  [![A thread's reply box with Add to review: Figma beside the Console, light above dark](reviews/draft-replies/reply-open.webp)](reviews/draft-replies/reply-open.webp)

  [![A drafted reply under its thread: Figma beside the Console, light above dark](reviews/draft-replies/draft-reply.webp)](reviews/draft-replies/draft-reply.webp)
- **Not in the conversation pane.** The pane is the chat of every page of the branch (its commits, runs and Overview),
  where no review is being drafted; a draft there would be sent by a form it can't see. Drafts are made where the review
  is, and the pane shows a reply once the review posts it.
- **Agents.** The plugin's review skill answers open threads in the review's `replies`, and its event hook takes a
  reply its own review sent as its own, as it takes the review's comments. The built-in review agents keep settling
  their own threads with `settle_thread`, posted before their verdict
  ([A reviewer settles its own threads](#a-reviewer-settles-its-own-threads)).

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
- **Whitespace ignored, on request:** with `whitespace=ignore` (GraphQL's `whitespace: IGNORE`), the Git server compares
  lines as `git diff --ignore-all-space` does: a line whose change is whitespace alone shows unchanged, and a file whose
  change is whitespace alone isn't listed or counted. A diff's counts alone stay whole, whitespace and all
  ([ENG-425](https://linear.app/arikkfir/issue/ENG-425)).
- **Up to limits:** 3,000 files, and 20,000 lines and 4 MiB of their text in all, past which the answer says what it
  left out; a file past 5,000 lines or 1 MiB, or with a line past 64 KiB, or binary, is listed with its counts but
  without hunks. The limits bound the Git server's work and memory, and the API servers', as well as the answer: it
  reads `git diff`'s listing of files as Git prints it, only as far as the files it lists while counting the rest, and
  the patch only as far as the limits, going through no more than 4 MiB of the files it leaves out before it leaves out
  the rest. An answer's ETag is the pair of commits, which never change, the paths it is held to and whether it
  ignores whitespace, so a client revalidates rather than reads it again.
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

- **A branch's page** shows each reviewer's latest verdict on the head, earlier heads' reviews folded, and each agent's
  review task: Waiting, Queued, Running, Failed with its reason, or its review. Its Reviewers card lists each agent
  reviewing it and each person its base requires, how they stand and why one can't approve, and asks an agent for
  another review, or starts one that waits; a person's row has no button. The organization's and the repository's
  settings list the reviewers ([review agents](review-agents.md#the-console)).
- **Its Files changed tab** (`…/branches/<branch>?tab=changes`: a query, since a branch's name may hold `/`;
  `…/changes/<branch>` sends there), its tab counting the files the diff changes, shows the branch's diff against
  `main`: a card listing its files, then file by
  file, Unified or Split, with the reviews of its head beneath; a reviewer drafts comments on lines and replies to
  threads, then submits Approve, Request changes or Comment with a body ([Replies sent with a
  review](#replies-sent-with-a-review)). Every thread of the branch's chat about a line of a file the diff changes (a review's comments among them) shows in the diff, drawn as the conversation pane draws it and by the same code: its messages oldest first, each with its author and when, then Reply, Resolve or Reopen for a viewer who may, and Open in conversation. A thread sits under the line its position names ([Where a thread's lines are now](#where-a-threads-lines-are-now)), at the diff's head or, for a line the branch removes, at its base, whichever commit it was written at; a resolved one folds to a row of who resolved it, how many messages it holds and how it starts, until Show opens it. A thread whose lines were rewritten since sits under the lines that took their place (its position says `changed`), folded, open or resolved, to a row that says Outdated with the line and commit it was written on. A thread whose lines the branch no longer shows, removed since with nothing in their place, has no position: it heads its file's card, folded to a row that says Outdated with the line and commit it names. A thread whose line is outside the change heads its file's card too, folded to a row naming the line it is on now, and moves under its line once the viewer shows that line. The diff follows the chat's updates itself, so a thread started, a reply, an edit, a deletion, a resolution or a reopening shows without a reload, whether the pane is open or not. A thread on a file the diff no longer changes shows in the conversation pane alone. The positions are those of the branch's head when the page read them: after a push, the page read again places the threads anew. Each file's card has Viewed, which
  folds it and checks it off in the Files card: a signed-in viewer's own marks, kept on the branch so they follow them to
  every browser, each holding the object of the file's content it was marked at, so a file changed since shows
  unviewed again. Beside the counts, Viewed X / Y shows how many files the viewer has marked. Hide viewed hides the
  marked files: their cards, and their rows in the Files card. The browser keeps that choice for every branch. When
  every file is marked and hidden, a line says so ([ENG-449](https://linear.app/arikkfir/issue/ENG-449)).
  A file hidden as it is marked leaves its place to the next, and the page doesn't move, as far as its end allows: the
  browser's scroll anchoring, which would hold the next file still and scroll the page up by the hidden file's height,
  is off for that change ([ENG-573](https://linear.app/arikkfir/issue/ENG-573)).
  For a signed-in viewer, the row of counts stays pinned under the top bar as the page scrolls, with Hide viewed,
  Hide whitespace and the layout at its end. A green bar along its bottom fills as files are marked
  ([ENG-469](https://linear.app/arikkfir/issue/ENG-469)).
  A click on the Files card's header collapses the card to its header, or expands it again. Its chevron points down
  while the list shows and right while it doesn't, and the browser keeps the choice for every branch
  ([ENG-453](https://linear.app/arikkfir/issue/ENG-453)).
  Where the diff has room, at 1000 pixels wide or more, the Files card sits on the diff's left, 280 pixels wide. It
  stays in view and scrolls on its own, apart from the files' changes. Its rows leave out Copy path, and a long path
  loses its start, not its end. A button on its header's right collapses it to a narrow strip, and the same choice is
  kept. There, only that button collapses it: a click elsewhere on the header does nothing
  ([ENG-465](https://linear.app/arikkfir/issue/ENG-465)).
  A file that holds review threads counts them as open / resolved, on its row in the Files card and in its own
  header. The count is amber while any thread is open and grey once all are resolved. It changes as threads
  resolve or reopen, under their lines or in the conversation pane. Both counts take every thread on a line of the file, from any commit, since the file's card shows each of them.
- **A commit's page** shows its diff against its parent and its reviews, read-only: reviewers review on its branch.
- **More of the file, on request,** in every diff: each hunk's header, and a row after a file's last hunk while the
  file goes on, show 20 more of the unchanged lines over the change below or under the change above (all that are left
  of a gap of 20 or fewer, at once), until every line of a gap shows and its hunk's header goes, the changes on
  either side reading as one, and each file's Full file shows the whole file, its changes in place, or the
  changes alone again. The Console reads the file's text at the diff's head through the API's `blob` once its viewer
  first asks, so a diff costs nothing more until then; a file the API doesn't answer the text of (past 1 MiB) says so.
- **A file's path copies in one click** in every diff: Copy path, an icon button beside the path in each file's header
  and in each row of the Files card, puts the path on the clipboard and shows a check for two seconds. The Files
  card's rows leave it out while the card sits beside the diff.
- **Changes of whitespace alone hide on request** in every diff: Hide whitespace, beside the layout switch, reads the
  diff again ignoring whitespace, so a line that only moved (a realigned `=`, a re-indented block) shows unchanged and
  a file that only did is left out, and the browser keeps the choice for every diff. The Files changed tab's count stays
  whole.
- **What changed inside a line is marked** in every diff: in each run of removed lines and the run of added lines
  right after it, the first removed line pairs with the first added line, the second with the second, as Split shows
  them side by side, and each pair's differing words, punctuation and whitespace show on a stronger tint of the line's
  own (status/danger/border on a removed line, status/success/border on an added one). Lines that share less than half
  their text, outside whitespace, show tinted alone, unless the longer holds at least four fifths of the shorter's, 24 characters or more: a line that grew or shrank a lot around text that stayed is still that line ([ENG-547](https://linear.app/arikkfir/issue/ENG-547)). Pairs too costly to compare, or past the comparisons one draw may make, show tinted alone too. The Console finds the marks
  itself, from the lines the API answers ([ENG-426](https://linear.app/arikkfir/issue/ENG-426)). It compares the pair with Myers' diff, whose work grows with the lines' length times their differences, rather than with the square of their length, so a long paragraph with a few edits marks them ([ENG-468](https://linear.app/arikkfir/issue/ENG-468)).
  In Split, a pair whose words are marked is a changed line: it shares a row, on status/info on both sides, its
  removed words marked on the left and its new words on the right ([ENG-466](https://linear.app/arikkfir/issue/ENG-466)). A removed line and the added line at its place in the change share a row whether or not they are alike, each on its own tint when they aren't, so a line and what replaced it read across; the longer run's other lines follow, with nothing on the other side ([ENG-547](https://linear.app/arikkfir/issue/ENG-547)).

  [![A line that grew, before and after: Split, light](reviews/changed-lines/split-light.webp)](reviews/changed-lines/split-light.webp)

  [![A line that grew, before and after: Split, dark](reviews/changed-lines/split-dark.webp)](reviews/changed-lines/split-dark.webp)

- **A file's header stays in view** in every diff: while a file's lines are on screen, its header (its path, Copy path, what it
  adds and removes, Full file, its menu and Viewed) stays at the top of the content, and when the file ends, the next
  file's header takes its place. Viewed checked there folds the file and brings the next one to the top, to read on from its first line ([ENG-440](https://linear.app/arikkfir/issue/ENG-440)).
- **A file's header keeps its buttons in place** in every diff. On its right come a Markdown file's Source and Preview,
  then Full file, then the file's menu, and Viewed last. Full file shows on every file. It is disabled and dimmed when
  there is no more to show: the change already shows the whole file (an added file), the change shows no lines (a
  binary file), or Preview shows a document with nothing folded. The header of the file under the pointer uses
  bg/selected, with a border/default line below it. So it stands out from the headers around it.
- **A Markdown file, rendered,** in every diff: its card has Source, its lines, and Preview, the document rendered
  with what the change added, removed and changed marked on it ([Markdown diffs](markdown-diffs.md)). Source shows
  first, and the browser keeps the last choice for every Markdown file. Comments stay on Source's lines: Preview
  counts the threads and drafted comments the file's lines carry and leads back to them. Preview folds the blocks
  the change left alone, a row counting them that opens in place, and its Full file opens them all; with the page's
  layout Split, it shows the old document beside the new.
- **The requirements panel** names `main`'s required approvals and reviewers, people and agents by username, and a Blocked branch says which failed, as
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
It takes `branch`, `comments` and `replies` beside `state` and `body`, and with comments or replies `messages.post` too;
a branch archived meanwhile is `409 branch.archived`, and a reply's thread the branch's chat doesn't have `400
thread.unknown`, each refusing the review whole ([Replies sent with a review](#replies-sent-with-a-review)). A message a
review sent as its reply carries the review as `reviewID`. A review answers its Markdown body as written (`body`) and rendered (`html`), as a
chat message does. A thread carries the review it is a comment of as `reviewID`, and an anchored thread of a branch's
chat where its lines are now as `position` (`side`, `head` or `base`, with that commit's `sha`, the `path` there,
`startLine` and `endLine`, and `changed`, true when the lines were rewritten since and these took their place), absent or null once the branch shows them no longer
([Where a thread's lines are now](#where-a-threads-lines-are-now)). It takes no parameter: a position is always in the
branch's diff as it stands, or an archived branch's as it was archived. Every `GET` answers a strong `ETag`,
and `304` while `If-None-Match` still names it; `GET …/commits/{sha}/reviews` pages with an opaque cursor and
`Link: rel="next"`, as history does. A branch carries its reviews checks with its others, and its agents' review tasks (`reviewTasks`).

`POST …/branches/{branch}/review` takes `{"agent": "<username>"}`, the agent to review the head again; without a body or a username, it asks the only agent reviewing the head, as it asked the AI reviewer before, so clients of v1 keep working: `409 review.off` when no agent reviews it, and `400 review.agent_required` when more than one does. It answers 202 with the agent's review task, which carries every field the retired `AIReview` did. GraphQL's `requestReview` takes `agent` the same way.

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

`chat_messages` gains `review_id` (migration `00157`): the review that sent the message as its reply, null for any
other message and once its review is gone, when the reply stays in its thread.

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
- **A reviewer that never answers** holds a branch that requires its agent, or falls short of `approvals`, Processing until
  its task times out, then Blocked with the reason and Review again.
- **Approving again after every push** is the price of reviews of the head only, until approvals that survive a push
  come ([question 1](#open-questions)).

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| ~~The AI reviewer is a built-in agent of every organization, holding Automation; it reads `main`'s `/cobranch-review.yaml`~~ | The principals design and the architecture | Superseded 2026-12-14: no built-in reviewer ([review agents](review-agents.md)) |
| Automation at an organization is a built-in organization role of its own, and visibility counts users alone | A role has one scope; the principals design counts users toward Internal, and an agent reading everything must not make every repository Internal | Proposed |
| A review is of a commit, in one of three states, never edited; a reviewer's latest review of a commit is their verdict there | Reviews and annotations are verdicts on commits, as the product's model has them; a record nobody rewrites | Proposed |
| `requires.reviews` names `approvals`, counting approvals of the head but its pusher's and author's, and `reviewers`, the named people's and agents' own | The two requirements the issue asks for; `reviewers` holds a merge for those reviewers' own verdicts | Proposed; `ai` superseded by `reviewers` 2026-12-14; people by username, the owner 2026-12-14 |
| Changes requested block only from a required reviewer; elsewhere reviews only show | The owner, 2026-12-14 ([review agents](review-agents.md)) | Agreed |
| A required agent's task for the head, or any agent's while approvals fall short, keeps a branch Processing | It is still running, as a required annotation is, and its approval may be the one that counts | Proposed |
| The push worker's transaction queues the review task, superseding the branch's open one | The architecture's "the changing transaction queues the reactions"; the jobs' supersession rule | Proposed |
| Comments are submitted with their review and open anchored chat threads in its transaction | The product's "review comments are chat messages that point at code"; a review arrives whole | Proposed |
| A review carries replies to open threads, posted in its transaction, and the Console drafts them in Files changed beside Reply, which still posts at once | [ENG-577](https://linear.app/arikkfir/issue/ENG-577): answers arrive with the verdict. A thread the branch's chat lacks refuses the review whole; a resolved one takes the reply and stays resolved. Rejected: drafts kept by the server, which no other part of a review has and which others' tabs would have to hide; replies posted one by one after the review, which half-arrive when one fails; offering it in the conversation pane, far from the form that sends it; marking a reply with a flag rather than its review, which says less to a client that wants to show the review beside it | Proposed |
| The model is the organization's choice, not the file's | The organization pays; the architecture's models are agents' settings | Proposed |
| The review task waits on outside pushes as jobs do | A stranger's push must not spend the organization's model | Proposed |
| Diffs come with this slice, built by the Git server | Reviewing needs the change; only the Git server reads objects | Proposed |
| The `review` trigger's matching is [ENG-214](https://linear.app/arikkfir/issue/ENG-214)'s; the review's transaction calls it | The jobs design owns triggers; the changing transaction queues runs | Agreed |
| Change requests resolved one by one, approvals that survive a push, reviews of `main`'s own pushes and path rules naming reviewers come later | Keeps this slice to its issue | Proposed |
| A person's approval doesn't survive a push | A review is of a commit; question 1 | Proposed |
| The reviewer reviews every repository once its organization gave it a model, unless the repository's file says `enabled: false` | The model is the organization's decision to pay; question 2 | Proposed |
| Every approval counts toward `approvals`, a person's, an agent's or an API key's, in every repository; not its pusher's or author's, nor a job's | The owner, 2026-12-14: "approval is approval", the norm, not an option a repository turns on, and agents reviewing is the point of AI review. A job runs the branch's own code, so a branch could approve itself through one. Question 3 | Agreed 2026-12-14 |
| The server says where a thread's lines are now, as `position` on every anchored thread of a branch's chat, with no parameter naming a commit | [ENG-535](https://linear.app/arikkfir/issue/ENG-535): every client draws a thread at its line, not the Console alone. Rejected: mapping in the Console, which each client would repeat; a parameter naming the commit to map to, which only a client that knows the diff's two commits could use, where the branch's own diff is what every reader means; storing positions at each push, which rewrites every thread's row per push for what one cached diff answers | Agreed |
| A thread whose lines were moved or rewritten is placed where they went, or at the lines that took their place, and says `changed` | [ENG-548](https://linear.app/arikkfir/issue/ENG-548): the owner found most threads of a reviewed branch at the top of their files, since a comment is answered by changing its line. This replaces "a diff doesn't guess" of [ENG-535](https://linear.app/arikkfir/issue/ENG-535): the place is a lead, marked as changed, and the anchor still says what the writer saw. Rejected: walking every commit between, a diff per push; fuzzy matching of rewritten text, which the lines beside a rewritten line make unnecessary; following lines to another file | Agreed |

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

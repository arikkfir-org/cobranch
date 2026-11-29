# Cobranch archived branches

> **Snapshot.** This design lives in its [archived branches page](https://claude.ai/artifact/EFyKPDrYyucRJtu141y4yq),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-28, and synced
> again once Cobranch's shape settles.

**Status**: Agreed 2026-11-28 · Builds on [deleting a branch](branch-status.md#deleting-a-branch) · Keeps what [Git
hosting](git-hosting.md#storage-and-clean-up) stores · Read by [remote
mirrors](https://claude.ai/artifact/A9S5Jo6DbpDBUe7HByEkWo#parity)

In Cobranch a branch is also the request to merge it: its conversation, reviews, approvals, runs and environments. That
record is worth keeping for years, and a repository with hundreds of branches is not. Archiving takes a branch out of
Git and off the branch list, tears down what it ran, and keeps its record readable, findable and restorable, for people
and for agents.

## Scope

What it means to archive a branch, what stays and what goes, how people and agents find archived work again, and how it
relates to deleting a branch, which exists today. This is a plan: it settles the model, slices the work into issues, and
leaves the screens to Figma.

**Archiving takes a branch out of Git and out of the way, and keeps everything it recorded**

![Archiving takes a branch out of Git and out of the way, and keeps everything it recorded](branch-archiving/overview.svg)

Nothing a person wrote is lost by archiving, and nothing an archived branch held keeps running.

- **Out of Git.** An archived branch is no longer a ref: clones, fetches and `git branch -r` stop showing it, and so do
  [remote mirrors](https://claude.ai/artifact/A9S5Jo6DbpDBUe7HByEkWo#parity).
- **Out of the way.** The Branches tab shows live branches. Archived ones are a switch away, never mixed in.
- **Nothing running.** Its environments are torn down and its unfinished runs and agent tasks cancelled.
- **Everything recorded stays:** its conversation, reviews and approvals, its changes, its runs and deliveries, its
  merge, for as long as the repository lives. Its code and approvals are frozen; its conversation stays open.
- **Findable,** by browsing and by tracing a line of code back to the branch that brought it, for people in the Console
  and for agents through one tool.
- **Restorable.** The commit it was at is kept, so the same branch can come back.
- **Out of scope:** tags, which are not requests to merge; archiving a whole repository; reclaiming the storage of
  branches deleted for good ([open questions](#open-questions)).

## Live, archived, gone

**A branch is live, archived or gone; only the last step loses anything**

![A branch is live, archived or gone; only the last step loses anything](branch-archiving/states.svg)

An archived branch’s code and approvals never change: restoring it is the only way to push to it, review it or run on it
again.

| | Live | Archived | Gone |
| --- | --- | --- | --- |
| Git ref, in clones and mirrors | Yes | No | No |
| On the Branches tab | Active | Archived, behind the switch | No |
| Conversation | Read and written | Read and written | Deleted |
| Reviews and approvals | Submitted | Kept; none submitted | Kept with their commits |
| Changes against `main` | Follow each push | As they were when archived | No |
| Environments | Delivered | Torn down; deliveries kept as history | Deliveries kept as history |
| Job runs | Triggered by pushes, schedules, people | None start; finished runs and their annotations kept | Kept with their commits |
| Commits | Reachable from the ref | Kept: the head is a root | No longer rooted |
| Needs anyone ("What needs you") | When Blocked or Ready | Never | Never |
| Its name | Taken | Free for a new branch | Free |

- **The branch keeps its identity.** Archiving changes a state on the branch's row; its ID, and everything that hangs
  from it, stays. A branch pushed later under the same name is a new branch with a new record, as it is today after a
  deletion.
- **Its status is frozen.** An archived branch shows Archived and whether it Merged; one that never merged also keeps
  how many commits `main` lacked when it was archived.
- **`main` is never archived.** A push that deletes it is refused, whoever pushes it.

## Archiving replaces deleting

**Deleting already keeps the branch’s row; archiving makes what it keeps findable, and says so**

![Deleting already keeps the branch’s row; archiving makes what it keeps findable, and says so](branch-archiving/before-after.svg)

One road instead of two near-identical ones: there is no separate Delete beside Archive.

Deleting a branch today ([ENG-241](https://linear.app/arikkfir/issue/ENG-241),
[ENG-314](https://linear.app/arikkfir/issue/ENG-314)) already keeps its row and its chat, because merges, reviews and
annotations refer to them. What it lacks is everything that makes the kept record useful: no list shows it, its page is
reached only by its old address, a second deletion of the same name hides the first, and nothing promises its commits
stay.

- **One road.** Every way a branch's ref is removed archives the branch: Archive in the Console, `DELETE` in the API,
  `git push --delete`, a merge that archives, the policy. Git has one verb for removing a ref, so Cobranch gives it one
  meaning.
- **"Delete" in the Console becomes "Archive",** with the archive icon, on the branch's page, on its row
  ([ENG-314](https://linear.app/arikkfir/issue/ENG-314)) and beside Merge, where the dialog says what the repository's
  [policy](#the-policy) does with the branch once merged ([in the Console](#in-the-console)). The harder confirmation for
  a branch with commits `main` lacks goes: nothing is lost any more.
- **Deleting for good is a different act,** rare and deliberate: one archived branch at a time, by hand, by someone
  holding `repo.manage` ([below](#deleting-for-good)).
- **Every branch deleted so far becomes archived** by the migration, with its conversation: nothing was ever dropped, so
  nothing needs recovering ([rollout](#rollout)).
- **Rejected: Archive beside Delete.** Two buttons whose results differ only in whether the record can be found again;
  `git push --delete` would have to pick one silently, and the wrong pick is the one that hides history.

## Refs and objects

**An archived head leaves the refs Git serves and stays on the branch’s row, where everything else reads it**

![An archived head leaves the refs Git serves and stays on the branch’s row, where everything else reads it](branch-archiving/refs.svg)

A commit of an archived branch is still fetched by its SHA, which is how the Console draws its changes and an agent
reads it.

- **The ref is removed, by a push.** Archiving is recorded as a push that moves `refs/heads/<name>` to nothing, through
  the Git server's push transaction, as a deletion is today. The same transaction marks the branch's row archived.
- **The head stays on the branch's row,** not in `refs`. A hidden ref per archived branch (`refs/cobranch/archived/…`)
  was rejected: every fetch builds its repository from the listed refs, so thousands of archived refs would slow every
  clone to keep what one column keeps.
- **Objects are kept.** Compaction keeps every object today, reachable or not ([storage and
  clean-up](git-hosting.md#storage-and-clean-up)). This plan adds the rule that outlives that: an archived branch's head
  is a root, exactly as a live ref is, for anything that ever prunes.
- **Kept means kept.** A commit that never reached `main` and lives only in an archived branch stays in the repository
  for as long as the branch stays archived. Only deleting the branch for good lets it go.
- **Never cloned.** A clone or fetch receives what live branches and tags reach, so an archived branch's own commits are
  not downloaded and its name is not listed. They leave the server only when someone asks for one by its exact SHA.
- **Read by SHA.** The Console's Files changed, a commit's page and an agent's `git fetch origin <sha>` read an archived
  branch's commits by their SHAs, which the Git server already serves to anyone holding `repo.read`.
- **A merged branch's changes stay exact.** Its diff is the one recorded at its merge (`merged_base` to its head,
  [ENG-281](https://linear.app/arikkfir/issue/ENG-281)). A branch archived unmerged keeps the base it had then, so its
  diff doesn't drift as `main` moves on.
- **Names are reused, IDs are not.** Several archived branches may share a name. Each is addressed by its ID; a name
  alone means the live branch, or else the latest archived one of that name, with its earlier namesakes linked.

## Archiving a branch

**Archiving is the push that deletes the ref, so everything that follows a push follows it**

![Archiving is the push that deletes the ref, so everything that follows a push follows it](branch-archiving/archive.svg)

No new machinery: the transaction, the worker and the teardown are the ones deleting a branch uses today.

| Who archives | How | Recorded as |
| --- | --- | --- |
| A person | Archive on the branch's page or row; `DELETE …/branches/{branch}`; GraphQL `archiveBranch` | That person, cause `request` |
| A person, at the merge | "Archive it once merged", offered unchecked when the policy doesn't archive merged branches at once | That person, cause `request` |
| A Git client | `git push --delete origin add-sso` | The pusher, cause `push` |
| Cobranch | The repository's [policy](#the-policy) | Cobranch, the installation's own principal, cause `merged` or `inactive` |

- **At the head the requester saw,** with `If-Match`, exactly as a deletion today: a branch that moved meanwhile answers
  412 and nothing changes.
- **Then as any push.** The push worker processes it, so the teardown of its environments, the mirrors' sync and the
  activity event follow without code of their own.
- **Event `branch.archived`** names the branch, its head, who and why, in the repository's activity and the
  organization's.

## The policy

**The policy archives merged branches, and those nobody has touched, and leaves the rest**

![The policy archives merged branches, and those nobody has touched, and leaves the rest](branch-archiving/policy.svg)

Protected: `main` and every branch `/cobranch.yaml` names under `branches`. At work: an agent task on it hasn’t ended.

```
# /cobranch.yaml on main
archive:
  merged: 0d      # a Merged branch, this long after its merge
  inactive: 90d   # any other branch, this long after its last push, message or review
```

- **In `/cobranch.yaml` on `main`,** beside `branches`, because it is a rule about the repository's branches that should
  change by review, as merge requirements do. Each key is a whole number of days or hours (`0d`, `90d`, `12h`), at most
  `3650d`, or `never`; a key left out or empty keeps its default. While main's file doesn't parse, the policy archives
  nothing: what it says is unknown.
- **Defaults:** `merged: 0d`, so a branch is archived as soon as it merges, however it merged, and `inactive: never`.
  Archiving loses nothing and restoring takes one dialog, so the safe default is the tidy one.
- **Never by policy:** `main`; a branch `/cobranch.yaml` names under `branches`, such as a release branch; a branch an
  agent task hasn't finished working on.
- **At the merge, by the push worker:** once it has processed a push that moved `main`, it archives the branches that
  push merged which the policy names by then, so with `merged: 0d` a branch is archived as it merges, however it merged.
- **The rest, by maintenance,** hourly: every branch the policy names by then, longest due first, at most five of each
  repository a run, so the backlog of branches merged before the policy arrived spreads its teardowns over the runs.
- **Recorded as Cobranch's push** (transport `api`), at the head the branch was found at, with its cause: the same push
  a person's archive is. Cobranch is the installation's own principal, built in like Anonymous, holding no grant and
  no credential; the events name it and the audit names nobody. A branch that moved since it was found is left as it is,
  for the policy to weigh again.
- **Activity is a push, a message in its chat or a review.** A branch someone is still discussing is not idle.

## Jobs, environments and tasks

| What the branch had | When it is archived | On its archived page |
| --- | --- | --- |
| Environments | Each gets a [teardown](delivery.md#teardown), queued by the push, paused or not | The Environment tab lists its past deliveries and the teardown; no live objects |
| Runs queued or running | Cancelled by the push worker as it processes the archiving, saying the branch was archived, for whoever archived it; their jobs' annotations fail with the same words. Runs queued on its name after the archiving are a later namesake's and stay | Shown Cancelled |
| Finished runs, their annotations | Kept; logs for as long as the installation keeps logs | The Jobs tab, as it was |
| Scheduled and manual jobs | None start on it; Run is not offered | |
| Agent tasks working on it, the AI reviewer's review of its head among them | A person's Archive names them, 409 `branch.tasks_at_work`, and with `cancelTasks` the push worker cancels them, for that person, saying the branch was archived; a task private to someone else is named only as a private task. The policy waits for them. An agent that archives the branch it works on keeps its own task, and a task asked in the archived branch's conversation afterwards is left to run | Each task's page stays, linked from the conversation |
| Its conversation | Stays open: threads, messages and resolving. A question to an agent there asks for a task that reads the branch at its head and pushes nothing ([ENG-325](https://linear.app/arikkfir/issue/ENG-325)) | Read and written, as on a live branch |
| Reviews and approvals | Refused with 409: there is nothing left to merge | Shown as they were |
| Linked issue | The link stays; the issue lists the branch as Archived | Linked from the banner |

- **The repository's Jobs and Delivery pages** leave archived branches' runs and environments out unless asked: a
  filter, off by default.
- **Quotas** count live branches and live environments; an archived branch counts only toward stored bytes.

## Restoring

- **The same branch, live again.** Restoring clears the archived state on the same row and is recorded as a push that
  creates `refs/heads/<name>` at the kept head. Its conversation continues where it stopped.
- **Then as any push:** its status is worked out again against today's `main`, its environments are delivered, and jobs
  triggered by a push run.
- **Under its own name, or another** when a live branch has taken the name: the Console asks for one, and the API
  answers 409 `branch.name_taken` until given one.
- **Takes `repo.push`,** and `repo.bypass` for a name `/cobranch.yaml` protects, as creating that branch by a push does.
  Without it, the push that restores is refused as that push would be: 409 `branch.refused`.
- **A merged branch may be restored too;** it comes back Merged, or Empty, as a branch that was never archived would be.
- **Recorded as a push over the API** (`POST …/archived-branches/{id}/restore`, GraphQL `restoreBranch`), which names the
  branch it brings back. Event `branch.restored` names the branch's ID, the name it lives under, its head and the name it
  was archived under; the push's activity says which archived branch it restored (`restoredBranchID`). A branch already
  restored is archived no longer, so its ID answers 404 `branch.not_found`.
- **A restoring another push overtakes is made again** over the repository as it then stands: a name that push took
  answers 409 `branch.name_taken`, and a branch it restored, or archived again at another head, is refused (409
  `branch.refused`), as is a restoring that other pushes keep overtaking.
- **Its past runs and deliveries are found by name and time,** as an archived branch's are: those on its name since it
  was created and before another branch took the name. Restored under another name, or after a namesake held its name,
  it lists them incompletely until runs and environments name their branch by ID.

## In the Console

**In the Console: one switch on the Branches tab, and an archived branch’s page that reads like a live one**

![In the Console: one switch on the Branches tab, and an archived branch’s page that reads like a live one](branch-archiving/console.svg)

Screens are drawn in Figma first: the switch, the archived row, the banner, the archive and restore icons, the
Restore dialog, and Delete for good's danger card and dialog are new there.

- **The switch is a segmented control on the Branches tab,** Active and Archived, each with its count, kept in the URL
  (`?state=archived`). A switch, not another tab: the repository's tabs name kinds of things, and these are the same
  kind in another state. The Archived count is the list's `archivedCount`, which the tab follows.
- **The archived list** is paged, newest archived first, Older branches adding the next page. A row shows the name,
  who archived it and when, who merged it or that it never merged, Merged or Not merged, and its archiver's avatar;
  it ends in Restore for those who may push. Its linked issue shows on its page, as a live
  branch's does.
- **Filters,** all kept in the URL beside the state: a part of the name, All, Merged or Not merged, the person who
  pushed, merged or archived (Anyone, Me, or one of the organization's members and agents), the linked issue's number,
  and the days it was archived between. A filter that keeps nothing says so, with Clear filters.
- **The archived branch's page** is the branch's page with a banner in place of its actions: Archived by whom and when,
  after its merge or without one, the head it was at, and, for one that never merged, that no branch holds its commits
  any more; and Restore, for those who may push. The Overview shows its head's annotations and reviews, Files changed its
  changes with its conversation's threads, Jobs the runs it had and Environment the deliveries its environments took,
  all without buttons but one: for those who manage the repository, the Overview ends in a danger card whose Delete for
  good opens a dialog that waits for the branch's name ([Deleting for good](#deleting-for-good)). The conversation
  keeps its composer. It replaces the deleted-branch page.
- **Restore** opens a dialog that says what comes back (the same branch at its head, with its conversation, reviews
  and issue; its status worked out again, its environments delivered, its jobs run) and asks for the name, its own
  to start with. A name a live branch holds marks the field as soon as the dialog opens, or once the API answers
  `branch.name_taken`, and takes another; any other refusal shows above the field. Once restored, the live branch's
  page opens, and the organization's activity says who restored which branch. A branch someone else restored
  meanwhile (`branch.not_found`) opens as the live branch it became when it kept its name; otherwise the dialog says
  it is no longer archived.
- **Addresses.** `/acme/web/branches/add-sso` shows the live branch, or else opens the latest archived one of that
  name; `/acme/web/archived/<id>` always names one archived branch, and is what lists and agents link.
- **Live updates.** Both lists follow changes as the Branches tab does today: a branch archived elsewhere leaves Active
  and joins Archived without a reload.
- **The merge dialog says what the policy does.** Under `merged: 0d`, the default, it says that merging archives the
  branch and tears down its environments, and offers nothing to choose: a checkbox there would not decide. Under a wait
  or `never` it offers "Archive it once merged", unchecked, and says what happens otherwise: the policy archives the
  branch that long after its merge, or it stays. A branch the policy never archives (`main`'s file names it, or doesn't
  parse) says so the same way. One who may merge but not archive the branch has nothing to choose either, and is told
  what happens in the default's Info banner. Figma: Branch · Merge, with its states Archived after a wait, Merged
  branches kept and May not archive.
- **The archive dialog names the tasks at work** on the branch, each with its link, its agent and its state, and its
  button says it cancels them ("Archive and cancel 2 tasks"). A task that starts while the dialog is open turns the
  answer into a warning that names it, and the button into Confirm and archive. Figma: Branch · Archive, with its states
  Tasks at work and Task started meanwhile.
- **Figma first:** the switch, the archived row, the banner, the archive and restore icons, the Restore dialog with a
  name a live branch holds, Delete for good's danger card and dialog, and the empty and no-match states are added to the design system before any page changes.

## Finding archived work

**Two roads lead to an archived branch: browsing the list, and tracing a line of code back to it**

![Two roads lead to an archived branch: browsing the list, and tracing a line of code back to it](branch-archiving/finding.svg)

The trace is what makes blame useful a year later: a line leads to the discussion that shaped it, not only to a commit
message. Search across branches is its own discussion, later.

- **Browse** the archived list with its filters. Enough when you know roughly what and when.
- **Trace.** Every commit knows the branch its first push brought it to. A commit's page, a file's blame and a line's
  history each link it, live or archived, so a line of code leads to the discussion and the approvals behind it: the
  page says the commit was committed on `sso-retries`, tagged Archived once it is; a blamed run names it under its
  subject, or shows its icon alone on a run of one line; a history's row names it, unless it is the live branch whose
  history it is. A live branch shows `git-branch` and links its page, an archived one `archive` and its archived page.
- **Which branch brought a commit.** The push's transaction records it with the commit: a move of a branch to a commit
  brings it the push's new commits its head reaches. One that several moves of one push reach came with `main`, when
  `main` is one of them, since a branch moved with it no longer changes it, and otherwise with the first branch the
  push moved. A commit pushed again later keeps the branch its first push gave it, so a branch pushed from a stale
  clone doesn't take an archived branch's commits; one only a tag brought has none.
- **Search is not in this plan.** Cobranch has no search today, and searching branches, conversations and code deserves
  a scope of its own ([phase 2](product.md#phase-2)). When it comes, it covers archived branches as it does live ones,
  with their state as a filter.
- **Reads take `repo.read`,** archived or not: an archived branch is as visible as its repository, public repositories
  included ([public access](https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9)).

## Agents

**An agent answers “why is it like this?” by tracing a line to its archived branch and reading the discussion**

![An agent answers “why is it like this?” by tracing a line to its archived branch and reading the discussion](branch-archiving/agent.svg)

One new tool, `branches`; the rest is Git and the chat tools an agent already has.

- **One new tool, `branches`,** in every task kind that has a repository: `find` (a name, a commit, an issue, a person,
  live or archived) and `read` (a branch's record: status, merge, issue, people, and its conversation by thread).
  `find` keeps the branches that match every filter given, live ones first; a person is who wrote a branch's head,
  merged it or archived it, by ID or a member's name; a commit, by its full SHA, finds the one branch that brought it
  (`getCommit`'s `branch`). `read` takes a branch's ID, live or archived, or its name, the live branch of it or else
  the one archived last, and lists the other archived branches of that name.
- **It calls the front door,** REST with the task token, as the chat tools do: an agent sees the branches its assigner
  may read, capped as ever ([agents](agents.md)), and an issue's branches only with `issues.read`.
- **Git covers the code.** Merged work is in `main`'s history in the agent's checkout; an archived branch that never
  merged is fetched by its head's SHA.
- **The prompt says when:** before answering why something is as it is, or how a feature evolved, trace the lines to
  their branches and read their conversations; cite the branches read.
- **The AI reviewer gets it too,** so a review can say "this was tried in `sso-backoff` and dropped, here is why".
- **Nothing is written.** An agent restores a branch only as a person would, through the API, when its task asks for it
  and its cap allows `repo.push`.

## Remote mirrors

- **No change to the mirrors plan.** A mirror holds every ref Cobranch keeps, and an archived branch is not a ref:
  archiving deletes the branch on every mirror at the next sync, and restoring pushes it back ([what parity
  means](https://claude.ai/artifact/A9S5Jo6DbpDBUe7HByEkWo#parity)).
- **Merged work is on the mirror anyway,** in `main`'s history. Cobranch never squashes.
- **Unmerged archived commits are not kept on a mirror,** since no ref there reaches them. A mirror was never a copy of
  the record either: conversations and reviews live only in Cobranch, whose backup is the database.
- **Later, if asked for:** a mirror option that pushes archived heads under `refs/cobranch/archived/`, which hosts keep
  and hide ([open questions](#open-questions)).

## Deleting for good

- **For what must not stay:** a branch pushed to the wrong repository, a conversation that should not have been written.
- **One archived branch at a time,** from its page, where a danger card ends its Overview, typing its name to confirm. Never in bulk, never by policy, never by
  a Git client.
- **Takes `repo.manage`.**
- **Deletes the record:** the row, its conversation, its issue link and the Viewed marks on it. Event `branch.deleted` keeps its name, head, who and when, in the repository's activity, and the audit log keeps the row as it was, so the dialog says a record of what was deleted stays. What hangs from its commits stays with them, whether they reached `main` or not: their reviews, annotations and runs. So do its deliveries, and its agents' tasks with what they spent, naming no branch any more.
- **Not while an agent works on it:** a task on it that hasn't ended refuses the deletion, 409 `branch.tasks_at_work`, naming the tasks as archiving does, each by its number, title and agent and another's private task as a private task. Nothing is cancelled for the person: they wait, or cancel the tasks, then delete.
- **At the head they saw:** the deletion names the head, as archiving does, so a branch restored, pushed and archived again in the meantime is refused, 412, rather than deleted unseen.
- **Its other commits stop being roots,** and no more than that today: Cobranch prunes nothing yet, so the dialog says
  the commits are still served by their SHAs. A secret pushed by mistake is rotated, not deleted.

## Who may do what

| To | Takes | Same as |
| --- | --- | --- |
| Read and trace archived branches | `repo.read` | Reading live ones |
| Archive a branch | `repo.push`; `repo.bypass` too for a branch `/cobranch.yaml` names | Deleting it today |
| Restore one | `repo.push`; `repo.bypass` too for a protected name | Creating that branch by a push |
| Change the policy | A merge into `main` that changes `/cobranch.yaml` | Merge requirements |
| Delete one for good | `repo.manage` | Deleting the repository |
| Post in an archived branch's conversation | `messages.post` | A live branch's |
| Review or approve an archived branch | Nobody | |

No new permission and no change to any role.

## APIs

| Where | What |
| --- | --- |
| `DELETE …/repos/{repo}/branches/{branch}` | Archives, as it deletes today: `If-Match`, 204, now with the archived branch's `Location`. 409 `branch.tasks_at_work` while agent tasks work on it, naming them, unless `cancelTasks=true` |
| `GET …/repos/{repo}/branches`, `…/branches/{branch}`, and the branches of `GET /orgs/{org}/attention` | Each branch the policy applies to carries `archivePolicy`, `mergedAfterSeconds` and `inactiveAfterSeconds` (left out for never, both under a policy that archives nothing): what the merge dialog says of it. main, a branch main's file names under `branches`, and every branch while main's file doesn't parse leave it out |
| `GET …/tasks?branchID={id}` | The tasks that work on a branch, live or archived; with `state=queued&state=running&state=waiting`, those archiving it cancels. Like `repositoryID`, it leaves out the private tasks of others |
| `GET …/repos/{repo}/archived-branches` | The archived list: filters `name`, `person`, `issue`, `merged`, `since`, `until`; an opaque cursor and `Link: rel="next"`; its ETag and `wait` follow changes. Beside the page, `archivedCount`: how many the repository has, whatever the filters keep, which the Branches tab's switch shows |
| `GET …/archived-branches/{id}` | One archived branch, with its ETag and, for those who read issues, the `issue` it worked on, which the list leaves out as the live list does; beneath it `/chat…`, read and written as a live branch's, and, read-only, `/diff` and `/diff-counts`, its change as it was when archived, and `/deliveries`, those to every environment it had, its teardowns among them |
| `GET …/runs?branchID={id}` | A branch's runs by its ID, live or archived: those on its name queued before another branch took it. Its reviews are its head commit's, `GET …/commits/{sha}/reviews` |
| `POST …/archived-branches/{id}/restore` | Restores, optionally under another `name`: 201 with the live branch's `Location`, its ID and name; 409 `branch.name_taken`, or `branch.refused` for a push the restoring breaks a rule of; 404 `branch.not_found` for an ID no archived branch has, one restored already included |
| `DELETE …/archived-branches/{id}` | Deletes for good, for `repo.manage`: `If-Match` names the head, as the archived branch's ETag, the head alone or `*`; 204; 412 at another head, 428 without `If-Match`; 409 `branch.tasks_at_work` while agent tasks work on it; 404 `branch.not_found` for one deleted already. The archived branch's ETag starts with its head, as a live branch's does |
| `GET …/commits/{sha}` | Gains `branch`, `{id, name, archived}`: the branch that brought the commit, live or archived, read at `branches/{name}` or `archived-branches/{id}`; left out for a commit no branch brought. Every commit the API answers carries it, in history, blame and branches' heads too |
| `GET …/deleted-branches/{branch}` | Superseded: keeps answering, with `Deprecation` and `Sunset`, and a link to its successor |
| GraphQL | `repository.archivedBranches`, `archivedBranch(id)`, `archivedBranchDiff(id)`, `archivedBranchDiffCounts(id)`, `archivedBranchDeliveries(id)`, `runs(branchID)`, `chat(archivedBranchID)`, `commit.branch`, `branch.archivePolicy`, `organization.tasks(branchID)`; mutations `archiveBranch` (with `cancelTasks`), `restoreBranch`, `deleteArchivedBranch` (its `expectedHead` required); `deleteBranch` stays as a deprecated name for `archiveBranch` |
| Events | `branch.archived`, `branch.restored`, `branch.deleted`; the organization's activity lists the last as kind `branch_deleted` (GraphQL `BRANCH_DELETED`), with the name (`branch`) and head (`sha`) it had |
| Agents | Tool `branches`, over the REST routes above |

## Data model

| Table | Change |
| --- | --- |
| `branches` | `deleted_at`, `deleted_by` become `archived_at`, `archived_by`; new `archive_cause` (`request` and `push`; `merged` and `inactive` come with the [policy](#the-policy), migration 00090); new `archived_base`, `main`'s tip when the branch was archived, which one archived unmerged shows its changes against. Indexes `branches_live` and `branches_deleted` follow, the latter as `branches_archived`; a new one, `branches_archived_recent`, orders a repository's archived branches by when |
| `commits` | `first_branch_id`, the branch its first push brought it to, written with the commit by the push's transaction and, for commits pushed before, backfilled from `pushes` by migration 00089: the branch of the move's name that lived when the push was recorded. Commits the previous release's Git servers record while the new ones roll out have none |
| `agent_tasks` | `branch_id` is set to null, no longer cascading, when its branch is deleted for good, so tasks and their spend stay (migration 00092); a review task names its branch until it ends |
| `environments`, `runs` | Unchanged: they name their branch by its name. An archived branch's runs and deliveries are those queued since it was created and before another branch took its name, so its page lists its own and not a later namesake's. One queued for the earlier branch after the later one was created counts as the later one's |
| `settings_files` | Unchanged: the JSON it keeps of a `/cobranch.yaml` gains `archive`, `mergedAfterSeconds` and `inactiveAfterSeconds` (null for never), read through `main`'s `settings_blob`; a file kept before has none and reads as the default |
| `principals` | One built-in row, Cobranch (kind `installation`, `00000000-0000-7000-8000-000000000002`), that archives by the policy (migration 00090) |

Every table keeps its row-level security policy; migration numbers come from the registry when each slice starts.

## Decisions

| Proposal | Why | Rejected | Decision |
| --- | --- | --- | --- |
| Removing a branch's ref always archives it | One meaning for one Git verb; the kept record is always findable | Archive beside Delete: two near-identical results, and `git push --delete` must guess | Agreed |
| The archived head lives on the branch's row | Clones and fetches stay as fast as the live branches allow | A hidden ref per archived branch: every fetch would carry them all | Agreed |
| Archived heads are roots for anything that prunes | "Kept" is a promise, not a side effect of today's compaction | Relying on compaction keeping everything | Agreed |
| Archiving is a push that deletes the ref | Teardown, mirrors and events follow with no code of their own | A state change outside the push road: every reaction written twice | Agreed |
| An archived branch's code, runs and approvals are frozen; its conversation stays open | Questions about old work belong beside it, where the next reader finds them; nothing said there can change what merged | Closing the conversation too: follow-ups scatter into other branches and issues | Proposed |
| Restoring revives the same row | The conversation continues; links to the branch keep working | A new branch that points at the old one: the record splits in two | Agreed |
| A switch on the Branches tab | Same kind of thing, another state; no new place to learn | A tab or page of its own: more navigation for the same list | Agreed |
| The policy lives in `/cobranch.yaml` | A rule about branches, changed by review like merge requirements | Repository settings as data: changes with no review and no history | Agreed |
| Merged branches archive at once by default | Archiving loses nothing; the default should be the tidy repository | Opt-in: every repository accumulates until someone configures it | Agreed |
| No search in this plan | Cobranch has none yet; it deserves its own discussion and scope, and will account for archived branches then | A narrow full-text search of branches' records now | Deferred |
| Mirrors hold live refs only | Parity stays "the refs Cobranch keeps"; mirrors get tidy too | Mirroring archived heads by default: the clutter moves to the remote | Agreed |
| Deleting for good takes `repo.manage`, by hand | It is the only step that loses anything | `repo.push`, as archiving: too easy to lose a team's record | Agreed |
| Deleting for good keeps what hangs from its commits, its deliveries and its agents' tasks | Reviews, annotations and runs belong to commits that `main` or other branches may hold; tasks and deliveries are the organization's record of what ran and what it spent | Deleting them with the branch, as the first draft's Gone column had it: a review of a commit `main` holds would vanish, and spend would leave the usage reports | Agreed (slice 7) |
| Deleting for good waits for tasks at work | Cancelling them for the person would be a second step that can't be undone, hidden in the first | Cancelling them, as archiving does | Agreed (slice 7) |

## Security and failure modes

| What goes wrong | What happens |
| --- | --- |
| The branch moved while someone archived it | 412; nothing changed, the page shows the new head |
| A push to an archived branch's name | Creates a new live branch of that name, as after a deletion today; the archived one is untouched |
| A stale local clone pushes a merged, archived branch again | A new branch appears, Merged or Empty; the policy archives it again |
| The policy archives a branch someone was about to use | It says who (Cobranch) and why on the banner; Restore brings it back with its conversation |
| A teardown fails after archiving | The environment stays listed on the archived page as failing, and the schedule tears it down again, as today |
| Restoring under a name a live branch holds | 409 `branch.name_taken`; the Console asks for another name |
| A repository's visibility changes | Archived branches follow it: they are read with `repo.read`, like live ones |
| Someone without `repo.read` traces a commit | 404, as for the repository itself |
| A leaked secret sits in an archived branch | Rotate it. Deleting the branch for good removes the record; its commits are still served by SHA until Cobranch prunes |
| Someone posts in an archived branch years later | Its participants are notified as on a live branch; the banner still says archived, and nothing posted reopens it |
| An agent is asked for work in an archived branch's conversation | It reads the branch at its head, fetched by the commit since no ref reaches it, and answers in that conversation; its token is refused `repo.push`, `repo.merge` and `repo.bypass`, so it pushes nothing there ([ENG-325](https://linear.app/arikkfir/issue/ENG-325)). Work that needs pushes starts by restoring the branch |
| The organization is deleted | Archived branches go with their repositories; there is nothing left to tear down for them |
| A task starts on a branch between the policy's lookup and its archiving | The push worker cancels it with the branch's runs, for Cobranch |
| A Git client deletes a branch agents work on | Nothing asks it to confirm: the push worker cancels the tasks, for the pusher, as it cancels the runs |

## Slices

**Seven slices; the first changes what deleting means, and each later one deploys alone**

![Seven slices; the first changes what deleting means, and each later one deploys alone](branch-archiving/slices.svg)

Slices 2, 3 and 4 run in parallel once slice 1 is in; so do 5 and 7 once slice 2 is.

One Linear project, "Archived branches", an issue per slice. Implementation starts once the repository-wide renaming
(Linear project "Names say what they hold") has landed, since it touches most of the files these slices do.

| Slice | Done when | Pull requests |
| --- | --- | --- |
| 1 · Deleting archives | Removing a branch's ref any way records it archived, with who and why; every branch deleted before appears archived with its conversation; the archived list and one archived branch read through REST and GraphQL by ID, with changes, chat, runs and deliveries; `deleted-branches` answers deprecated; archived heads are roots in maintenance | 2: the model and migration; the APIs |
| 2 · The Console | The Branches tab switches between Active and Archived; rows and the archived page match their Figma screens, light and dark; Delete reads Archive everywhere; both lists follow live | 2: the list and switch; the archived page |
| 3 · Restoring | An archived branch comes back as the same branch through the API and the Console, under its name or another; its conversation continues and its environments are delivered | 2: the APIs; the Console |
| 4 · Automatic archiving | `archive` in `/cobranch.yaml` is parsed with the push; maintenance archives merged and idle branches and skips protected ones and those at work; unfinished runs and tasks are cancelled or waited for as the plan says | 3: the policy and maintenance; runs and tasks; the merge and archive dialogs |
| 5 · Tracing | A commit's page, a file's blame and a line's history link the branch that brought the commit, live or archived, through REST, GraphQL and the Console | 1 |
| 6 · Agents | An agent asked "why" in a chat traces a line to an archived branch, reads its conversation and cites it; the AI reviewer has the tool | 1 |
| 7 · Deleting for good | A holder of `repo.manage` deletes one archived branch after typing its name; the event keeps what it was; nobody else is offered it | 1 |

Each slice's design changes ship with it: this page becomes `docs/cobranch/designs/branch-archiving.md`, and the branch
status, Git hosting, delivery, jobs and agents designs are corrected by the slices that change them.

## Rollout

- **Slice 1's migration renames, it doesn't move data:** every row deleted so far is archived from then on, its cause
  read from the push that deleted it. Their conversations, reviews and merges were never dropped, and their
  conversations open again.
- **Nothing breaks for Git clients:** `git push --delete` works as before. `DELETE` in the API keeps its contract and
  gains a header.
- **Between slices 1 and 2** the Console still said Delete and showed its deleted-branch page, both of which kept
  working against the same routes; with slice 2 it says Archive, and no page of it reads `deleted-branches` any more.
- **The default policy arrives with slice 4:** from then on merged branches are archived as they merge. Branches merged
  earlier and still live are archived by maintenance's first pass, a few per repository per run so the teardowns don't
  land at once. A repository that keeps its merged branches merges `archive: {merged: never}` into `main` once the
  release serves, since the release before refuses the key on `main`, and before maintenance's next hourly run; a file
  with the key pushed to a branch earlier reads as written once it reaches `main`. A branch archived meanwhile is
  restored in one click.
- **For an operator** there is nothing to configure and no new workload.

## Open questions

1. **Conversations on an archived branch.** The plan now keeps them open, on your question of whether further discussion
   does any harm. It does little: the costs are a notification about old work now and then, and comments on code that
   can no longer change, which is the point of a question asked later. Reviews and approvals stay closed. Yours to
   confirm.
2. **Reclaiming storage.** Nothing is ever pruned today, deleted for good or not. Recommended: an issue of its own,
   after this project, with archived heads and live refs as its roots.
3. **A number per branch.** Archived branches are addressed by ID, which is exact but unfriendly. A per-repository
   number for every branch (`#412`) would give people and agents something to cite. Recommended: decide separately; it
   touches every branch, not only archived ones.
4. **Tasks at work when a person archives.** Settled: the archive names them and cancels them once confirmed; the
   policy waits instead.

Settled on 2026-11-28: one road, with archiving replacing deleting; merged branches archived at once by default; mirrors
hold live refs only; no search in this plan.

Cobranch is a Kfirs project, created by Arik Kfir.

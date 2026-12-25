---
name: ship-a-branch
description: Take a change in a Cobranch repository from push to merge - name and describe the branch, follow its runs and fix failures, get it reviewed and answer the review, then add it to the merge queue with auto-merge. Use when pushing work to Cobranch or getting a branch merged.
---

# Shipping a branch

A branch in Cobranch is its own request to merge into `main`: there is no pull request to open. You push it, describe it, follow it until it is Ready, and add it to `main`'s merge queue, which merges it. The `working-in-cobranch` skill has the model, the Git credential and how the tools page and wait.

## Before you start

This skill is written for Cobranch built from a `main` that has commit 08be671; release v0.0.1 is older. Call `get_version` first. If the installation runs an older release, or a tool named here is missing from your tools, tell the person which version it runs and which step needs a newer one, and do what the tools you have allow.

## 1. Name it and push it

- **Name the branch after its issue** when it has one: the issue's key and number, lowercase, then a few words, such as `acme-42-fix-login` for ACME-42. Cobranch links it to the issue by its name, as fixing it. The description links the issues it names too: `Part of ACME-30` links one the branch is part of, and `Fixes ACME-43` one it fixes. Otherwise `link_branch_issue` links it by hand, with the verb `fixes` or `part-of`.
- **Link an issue where `main` requires one.** A repository's `/cobranch.yaml` may say `linkedIssue: true` under `main`'s requirements. There a branch without a linked issue is Blocked (check `issue`) and can't join the merge queue. A link made in any of those ways, with either verb, meets it without a push. If the work has no issue yet, file one as `work-an-issue` says.
- **Never push to `main`.** It moves only by merges.
- Push with a credential `create_git_credential` made with `access` `write`.

## 2. Describe it

Write the description with `set_branch_description`, as you would a pull request's: what it changes, why, and what merging it does. Pass `ifMatch` `*` the first time, and the description's version from `get_branch` after. Keep it true when the branch changes.

## 3. Follow it until it is Ready

`get_branch` shows the branch's status, its checks and what a merge still needs. Don't ask it again and again while the branch is Processing: wait with the script, as `working-in-cobranch` says under "Waiting for events", and read the branch when the wait ends. Becoming Ready ends a wait only when you name `ready`, which a wait doesn't take by itself: pass `--on "failed review message unqueued ready"`. Once the branch is in the merge queue you need no `ready`: the merge ends the wait.

| Status | What to do |
| --- | --- |
| Processing | Wait: Cobranch is working out the last push, or a required check or review is still running |
| Blocked | Read what holds it back in the requirements and checks: a failed run, a missing review, changes requested, a review comment still open, no issue linked |
| Empty | Nothing to merge: the branch is at `main`'s commit |
| Ready | Merge it, below |
| Ready, with `autoMerge.queue` | It is in the merge queue: `queue.position` is its place, and `queue.candidate` is there while the queue tests it. Wait for the merge; the Console shows it as "In queue" |
| Merged | Done. Where the repository delivers `main`, wait on for the delivery that carries the merge, as `follow-a-delivery` says |

**A failed run:**

1. `list_runs` with the branch finds its runs; `get_run` says how one ended and why.
2. `list_run_steps` names its containers and how each ended; `read_run_log` reads the failing one, last lines first. Read earlier lines with `fromLine` rather than the whole log at once.
3. Fix the cause, commit and push: the push runs the jobs again. Use `rerun_run` only for a failure your change didn't cause, such as a timeout reaching an outside service, and say so.

## 4. Get it reviewed, and answer the review

- `list_repository_reviewers` shows the agents that review this repository's pushes: they review each head by themselves. People review when they choose to; where a merge needs a person's approval, `get_branch`'s requirements name them, and an @mention of their username in the branch's chat asks them.
- `list_reviews` with the branch's head shows the verdicts; each reviewer's latest counts.
- `list_branch_threads` reads the chat; `list_branch_chat_updates` reads on from its `updatesCursor`. Answer every open thread with `post_branch_message`: what you changed and in which commit, or why it stays as it is.
- Resolve a thread with `resolve_branch_thread` once its point is settled, unless the repository's rules leave that to the reviewer. An open thread of a review's comment holds the merge (check `threads`), unless the repository's `/cobranch.yaml` says `resolvedThreads: false`; resolving the last one makes the branch Ready without a push.
- After pushing fixes, `request_review` asks a reviewing agent to review the new head, if it doesn't by itself.

## 5. Merge it

Merge only when the task or the person asks for it, and as the repository's rules say.

Every merge into `main` goes through the repository's merge queue: `enable_auto_merge` with `ifNoneMatch` `*` adds the branch to it, Ready or not yet.

- **What the queue does.** Once the branch is Ready, behind `main` or not, the queue takes it in turn, merges `main`'s tip and the branch into one commit, the candidate, and runs the branch's jobs and deliveries on it. `main` moves to the candidate once every one of them ended, none failed, and every annotation `main` requires passed. So a merge takes one more round of the branch's jobs.
- **Follow it.** `get_branch` says the branch's place and its candidate under `autoMerge.queue`, and `get_merge_queue` shows the queue. Don't poll them: your wait ends when the branch merges (`merged`) or leaves the queue short of a merge (`unqueued`).
- **When it leaves the queue.** Any job or delivery that fails or is cancelled on the candidate, whether `main` requires it or not, a conflict with `main` or the queue's timeout turns auto-merge off: `get_branch`'s `autoMergeEnded` says why. Fix it, push, and add the branch again. A push by someone who may not merge it turns it off too.
- **`merge_branch` doesn't merge.** It answers 409 `merge.queue_required`. Only someone holding `repo.bypass` merges past the queue, with `skipQueue`, and only when the person asks for that in so many words.

Merging moves each issue the branch fixes to Merged, and its delivery to Delivered. A repository where nothing delivers `main` delivers at the merge. An issue the branch is only part of stays In progress, since more work is to come. Follow what the merge delivers with the `follow-a-delivery` skill.

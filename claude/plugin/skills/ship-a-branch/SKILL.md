---
name: ship-a-branch
description: Take a change in a Cobranch repository from push to merge - name and describe the branch, follow its runs and fix failures, get it reviewed and answer the review, then merge it or turn on auto-merge. Use when pushing work to Cobranch or getting a branch merged.
---

# Shipping a branch

A branch in Cobranch is its own request to merge into `main`: there is no pull request to open. You push it, describe it, follow it until it is Ready, and merge it. The `working-in-cobranch` skill has the model, the Git credential and how the tools page and wait.

## Before you start

This skill is written for Cobranch built from `main` at commit a48cd3a or later; release v0.0.1 is older. Call `get_version` first. If the installation runs an older release, or a tool named here is missing from your tools, tell the person which version it runs and which step needs a newer one, and do what the tools you have allow.

## 1. Name it and push it

- **Name the branch after its issue** when it has one: the issue's key and number, lowercase, then a few words, such as `acme-42-fix-login` for ACME-42. Cobranch links it to the issue by its name. Otherwise `link_branch_issue` links it by hand.
- **Never push to `main`.** It moves only by merges.
- Push with a credential `create_git_credential` made with `access` `write`.

## 2. Describe it

Write the description with `set_branch_description`, as you would a pull request's: what it changes, why, and what merging it does. Pass `ifMatch` `*` the first time, and the description's version from `get_branch` after. Keep it true when the branch changes.

## 3. Follow it until it is Ready

`get_branch` shows the branch's status, its checks and what a merge still needs. Wait for it to change by passing its `etag` as `ifNoneMatch` with `waitSeconds` 50, and ask again with the new `etag` until the status settles.

| Status | What to do |
| --- | --- |
| Processing | Wait: Cobranch is working out the last push, or a required check or review is still running |
| Blocked | Read what holds it back in the requirements and checks: a failed run, a missing review, changes requested |
| Empty | Nothing to merge: the branch is at `main`'s commit |
| Ready | Merge it, below |
| Merged | Done. The delivery that carries the merge reaches you as an event when it ends, as `follow-a-delivery` says: don't poll for it |

**A failed run:**

1. `list_runs` with the branch finds its runs; `get_run` says how one ended and why.
2. `list_run_steps` names its containers and how each ended; `read_run_log` reads the failing one, last lines first. Read earlier lines with `fromLine` rather than the whole log at once.
3. Fix the cause, commit and push: the push runs the jobs again. Use `rerun_run` only for a failure your change didn't cause, such as a timeout reaching an outside service, and say so.

## 4. Get it reviewed, and answer the review

- `list_repository_reviewers` shows the agents that review this repository's pushes: they review each head by themselves. People review when they choose to; where a merge needs a person's approval, `get_branch`'s requirements name them, and an @mention of their username in the branch's chat asks them.
- `list_reviews` with the branch's head shows the verdicts; each reviewer's latest counts.
- `list_branch_threads` reads the chat; `list_branch_chat_updates` reads on from its `updatesCursor`. Answer every open thread with `post_branch_message`: what you changed and in which commit, or why it stays as it is.
- Resolve a thread with `resolve_branch_thread` once its point is settled, unless the repository's rules leave that to the reviewer.
- After pushing fixes, `request_review` asks a reviewing agent to review the new head, if it doesn't by itself.

## 5. Merge it

Merge only when the task or the person asks for it, and as the repository's rules say.

- **Ready now:** `merge_branch` with the head you checked as `head`, so a branch that moved since is refused. It answers `commitSHA`, the commit `main` moved to.
- **Not yet Ready:** `enable_auto_merge` with `ifNoneMatch` `*`, and Cobranch merges it for you the moment it is Ready, never past a requirement. A push by someone who may not merge it turns it off again: `get_branch` says why.

Merging moves its issue to Done. Follow what the merge delivers with the `follow-a-delivery` skill.

## In a Claude project

If you are a thread of a Claude project and its memory holds the note `cobranch-watchers`, list yourself for this branch when you start, write the merge commit when it merges and the date when your work ends, as the `working-in-cobranch` skill says.

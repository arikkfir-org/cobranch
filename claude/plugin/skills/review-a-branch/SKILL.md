---
name: review-a-branch
description: Review someone's branch in a Cobranch repository - read its change, description, issues and conversation, comment on lines, and submit a review with its verdict. Use when asked to review a Cobranch branch or a commit.
---

# Reviewing a branch

A branch in Cobranch is its own request to merge into `main`, and a review is of its head commit. The `working-in-cobranch` skill has the model and how the tools page and wait.

## Before you start

This skill is written for Cobranch built from a `main` that has commit dcbb181; release v0.0.1 is older. Call `get_version` first. If the installation runs an older release, or a tool named here is missing from your tools, tell the person which version it runs and which step needs a newer one, and do what the tools you have allow.

## 1. Read before you judge

1. `get_branch`: its head, status, checks, description and issues. The head's full commit name is what you review.
2. `get_issue`, for each issue it fixes or is part of: what the change is for.
3. `count_branch_changes` sizes the change; `get_branch_diff` reads it, all of it or the paths you name. `get_markdown_diff` shows a Markdown file's change rendered. `read_file` at the head reads a file whole, for context the diff leaves out.
4. `list_branch_threads`: what was said already, and which threads are still open. Don't repeat a point someone made.
5. `list_reviews` with the head: the verdicts already given, each reviewer's latest counting.

Check the change against the repository's own rules, its `CLAUDE.md` and `/cobranch.yaml`, as well as for bugs.

## 2. Comment where the problem is

Put each finding on the lines it is about: a comment in the review's `comments`, each with an anchor of the head's commit, the file's path and its first and last line, and the branch's name as the review's `branch`. Every comment opens a thread in the branch's chat. One point per comment, with what to change and why.

To answer a thread that is already open, put the answer in the review's `replies`, each the thread's ID and a body: the review posts them to their threads with its verdict, in one go, so the thread's people read both together. `post_branch_message` answers a thread at once, outside a review. An installation whose `submit_review` takes no `replies` gets the answers through `post_branch_message`.

To ask something outside a review, `start_branch_thread` opens a thread, on lines with an anchor or on the branch as a whole.

## 3. Submit the verdict

`submit_review` with the head as the commit, a body that sums up, your comments and replies, and a state:

| State | When |
| --- | --- |
| approved | The change may merge as it is. A comment you leave open still holds the merge until its thread is resolved, by you or by the branch's author, unless `/cobranch.yaml` says `resolvedThreads: false`: comment only on what someone should answer |
| changes_requested | Something must change first. It holds the branch back where `main` requires reviews, until you review again |
| neutral | Comments only, or to take back an earlier verdict of yours |

## 4. Review again after a push

When the branch moves, review the new head: read what changed since your review with `get_branch_diff`, check each of your threads was answered or fixed, answer in the new review's `replies` those that need a word, and submit it. Your latest review is the one that counts.

Don't merge a branch you review unless you are asked to.

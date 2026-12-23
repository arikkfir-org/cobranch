---
name: work-an-issue
description: Start work from a Cobranch issue - read it and its comments, link a branch to it, keep it informed, and close it through the merge. Use when given a Cobranch issue to work on, such as ACME-42, or asked to file one.
---

# Working an issue

An issue belongs to an organization and is named by its key and number, such as ACME-42; the tools take the number alone. The `working-in-cobranch` skill has the model and how the tools page and wait.

## Before you start

This skill is written for Cobranch built from `main` at commit a48cd3a or later; release v0.0.1 is older. Call `get_version` first. If the installation runs an older release, or a tool named here is missing from your tools, tell the person which version it runs and which step needs a newer one, and do what the tools you have allow.

## 1. Read it

1. `get_issue`: its title, description, state, priority, assignee, repository and labels. The repository is where the work most likely goes.
2. `list_issue_threads`: its comments, which often change what the description asks.
3. `list_issue_branches`: branches already working on it. Continue one rather than start another.

If the issue is unclear, ask in its chat before writing code: `start_issue_thread`, or `post_issue_message` in a thread already about it.

## 2. Link a branch to it

Name the branch after the issue, its key and number lowercase and a few words, such as `acme-42-fix-login`, and Cobranch links it by its name. A branch named otherwise needs `link_branch_issue`. Linking moves an issue in Backlog or Todo to In progress.

Then take the branch to its merge with the `ship-a-branch` skill.

## 3. Keep it informed

- Say on the issue what you are doing when the work takes long or changes course, with the branch's name.
- Change its fields with `update_issue`, passing the `etag` of the issue you read as `ifMatch`: assign it, set its priority or labels, or move it.
- Merging a linked branch moves the issue to Done by itself. When the issue ends without a merge, such as a question answered or a duplicate, close it with `update_issue`, state done or canceled, and say why in its chat.
- Work you find along the way that is out of scope becomes an issue of its own, with `create_issue`, rather than a bigger change.

## In a Claude project

If you are a thread of a Claude project and its memory holds the note `cobranch-watchers`, list yourself for this issue, and for its branch, when you start, and write the date your work on each ended, as the `working-in-cobranch` skill says.

---
name: work-an-issue
description: Start work from a Cobranch issue - read it and its comments, link a branch to it, keep it informed, and close it through the merge. Use when given a Cobranch issue to work on, such as ACME-42, or asked to file one.
---

# Working an issue

An issue belongs to one repository of an organization, and whoever may read issues there may read it. It is named by the organization's key and its number, such as ACME-42; the tools take the number alone. The `working-in-cobranch` skill has the model and how the tools page and wait.

## Before you start

This skill is written for Cobranch built from a `main` that has commit 08be671; release v0.0.1 is older. Call `get_version` first. If the installation runs an older release, or a tool named here is missing from your tools, tell the person which version it runs and which step needs a newer one, and do what the tools you have allow.

## 1. Read it

1. `get_issue`: its subject line, description, status, priority, estimate, assignee, repository and labels. The issue belongs to that repository, where the work most likely goes. Its branches can be in any.
2. `list_issue_threads`: its comments, which often change what the description asks.
3. `list_issue_artifacts`: its files, such as screenshots and logs. `get_raw_artifact_version` reads one, a picture included.
4. `list_issue_branches`: branches already working on it. Continue one rather than start another.

If the issue is unclear, ask in its chat before writing code: `start_issue_thread`, or `post_issue_message` in a thread already about it.

## 2. Link a branch to it

Name the branch after the issue, its key and number lowercase and a few words, such as `acme-42-fix-login`, and Cobranch links it by its name: the branch fixes the issue. A branch that does only part of the work says `Part of ACME-42` in its description, and Cobranch links it as part of the issue. Its description links every issue it names this way, and `Fixes ACME-43` links one it fixes. A branch whose text doesn't name the issue needs `link_branch_issue`, with the verb `fixes` or `part-of`. Linking moves the issue to In progress.

Then take the branch to its merge with the `ship-a-branch` skill.

## 3. Keep it informed

- Say on the issue what you are doing when the work takes long or changes course, with the branch's name.
- Change its fields with `update_issue`, passing the `etag` of the issue you read as `ifMatch`: assign it, set its priority, estimate or labels, or move it to another status.
- Relate it to the issues around it with `add_issue_relation`: it blocks another, another blocks it, or it is related. `list_issue_relations` reads what it has. An issue's `blockedBy` names the open issues that block it. It is a mark beside the status, and changes no status.
- The branches move the issue by themselves: In review once every branch has a review by someone other than its author, Merged once they merge, and Delivered once their delivery succeeds. Only a branch that fixes the issue takes it to Merged. A branch that is only part of it leaves it In progress, since more work is to come. `list_issue_branches` says each branch's stage. A status you set holds until a branch changes stage or a link changes, and canceled holds for good. When the issue ends without a merge, such as a question answered, close it with `update_issue`, status delivered or canceled, and say why in its chat.
- Add a screenshot, a log or any other file with `create_issue_file_upload`, which answers a `url` and a `password` for that one file. Send it with the command the tool's description gives. `openToReaders` says whether everyone who can read the issue may open it, which on a public repository's issue is anyone on the internet: ask your person unless they told you. `list_issue_artifacts` lists the files it has, and `attach_issue_artifact` adds an artifact that exists.
- When the work can't go on until something else happens, such as an answer or an access, set status blocked with `update_issue` and say in its chat what it waits for. No branch sets it. Set it back to in_progress once the work goes on: a linked branch that changes stage moves the issue by itself.
- When another issue covers the same work, mark this one a duplicate of it: `add_issue_relation` with kind `duplicates`. That closes it as Duplicate. `update_issue` refuses status duplicate.
- Work you find along the way that is out of scope becomes an issue of its own, rather than a bigger change.

## File one

`create_issue` files an issue. It takes `repositoryID`, the `id` that `get_repository` answers: every issue belongs to a repository. Pick the one the work is about, among those where you hold `issues.write`. Everyone who may read that repository's issues reads this one, and in a public repository that is anyone, so say nothing there that shouldn't be public.

- **Assign it** only to someone who may read it. Cobranch refuses anyone else, with 400 `assignee.unreadable`.
- **Move it** with `update_issue` and another `repositoryID`, which takes `issues.write` in both. It keeps its number, and the new repository's readers read it from then on. Ask your person before you move one to a public repository.

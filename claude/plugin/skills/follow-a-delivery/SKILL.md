---
name: follow-a-delivery
description: Follow what Cobranch delivers - environments, their deliveries and roots, logs, and redelivering, pausing or resuming an environment. Use after a branch merges, or when an environment is failing, out of sync or unhealthy.
---

# Following a delivery

A repository's `main` `/cobranch.yaml` maps branches to delivery targets, each a cluster and a namespace, and names the roots each branch renders: Helm charts, kustomizations, plain manifests and Terraform. A branch a target matches has an environment there, and every push to it queues a delivery of the pushed commit. A target may name tags instead of branches: it then has one environment, with no branch, and each pushed tag that matches it delivers the tag's commit there; the environment and its deliveries say the tag (`tag`) where others say `branch`. The `working-in-cobranch` skill has the model and how the tools page and wait.

## Before you start

This skill is written for Cobranch built from `main` at commit a48cd3a or later; release v0.0.1 is older. Call `get_version` first. If the installation runs an older release, or a tool named here is missing from your tools, tell the person which version it runs and which step needs a newer one, and do what the tools you have allow.

## 1. Find the delivery

1. `list_delivery_targets`: which branches, or tags, deliver where. A branch no target matches delivers nothing.
2. `list_environments`, for the branch: each environment's state, health and newest delivery.
3. `list_deliveries` for an environment, newest first, and `get_delivery` for one: its commit, state and why it ended. After a merge, look for the delivery of the commit `main` moved to.

**After a merge, wait to be told.** The end of a delivery is an event, `delivery.ended`, and a delivery of `main` names the branches whose merges it carries (`delivery.branches`): the delivery of your merge's own commit, or a later one that brings it when a newer merge passed yours by. So you don't poll for it:

- In a session on your own computer, the plugin's mod gives you a turn when a delivery that carries your branch's merge succeeds or fails, and when your branch's own environment is delivered. The line names the delivery, its commit and its target.
- In a thread of a claude.ai project, the project's webhook sends the same event, and its line names your branch, as `working-in-cobranch` says under project threads.
- Any other client reads `list_repository_webhook_events` with `kind` `delivery.ended` and `branch` your branch's name, from a cursor, with `waitSeconds`.

**A delivery that can't start says so.** When Cobranch has failed to start a queued delivery, or one of its roots, for ten minutes, the same channels bring `delivery.stalled` with `action` `stalled`: the delivery's `startProblem` (and a root's, in `list_delivery_roots`) says the step that failed, since when and when it is tried next. Cobranch keeps trying, up to once an hour, and it starts once it can; the cause is the installation's, not the commit's, so change nothing in the branch for it. Tell your person, who can ask the installation's operator or cancel the delivery. A run that can't start says the same with `run.stalled`. So does a running root, or a running run, whose pod the cluster hasn't started for ten minutes (no node for it, an image it can't pull): its `startProblem` has `attemptCount` 0, and `retryAt` is when it fails if its pod still waits. An image that can't be pulled may be the commit's own: check the image the job or root names.

A succeeded delivery of a commit means the change is live in that target: say so, and check it works if you can. A dry delivery, which the mod names so and the thread's line marks `dry`, applied nothing: its change is not live, whatever its state. An installation older than this gives no such turn for a merged branch, and a repository that delivers nothing gives none: then find the delivery as above.

`get_delivery` answers at once and doesn't wait. To wait for the newest delivery to end, pass `get_environment`'s `etag` as `ifNoneMatch` with `waitSeconds` 50: it answers when the environment changes, its newest delivery included, and you ask again until that delivery has ended. `list_deliveries` waits the same way for the rest of the environment's deliveries.

## 2. When it failed, find out why

1. `list_delivery_roots`: each root, in the order it ran, with its state and why it ended. A root waits for the roots it depends on, so look at the first that failed.
2. `read_delivery_logs` reads every root's logs, last lines first; `read_delivery_log` reads one root's container, `render` for a Kubernetes root's render, an image root's copy and a bucket root's upload, and `terraform` for a Terraform root's command.
3. `list_delivery_terraform_roots`: what each Terraform root planned to add, change and destroy, how its apply ended for each resource, a failed one with Terraform's error, and its outputs, a sensitive one's value never. `list_delivery_bucket_roots`: what each bucket root synced, each object written, unchanged or deleted. `list_delivery_image_roots`: what each image root copied, with the digest at its source and at each destination.
4. `get_environment`, `list_environment_objects` and `list_environment_releases`: what the environment holds now, each object's health and each Helm release's status.

## 3. Act on it

| Situation | What to do |
| --- | --- |
| The change itself is wrong | Fix it on a new branch and ship it with the `ship-a-branch` skill. A delivery is never fixed by hand in the cluster |
| A failure outside the change, such as a timeout | `redeliver_environment` delivers the head of its branch again, or the tag an environment of tags was last given. Say why you did |
| Deliveries must stop while someone fixes it | `pause_environment`, then `resume_environment` once fixed, which delivers again |
| A delivery waits for a member, because its commit came from outside the organization | `start_delivery`, once you have read what it would apply |

Redelivering, pausing, resuming and starting take `delivery.run`. Report what you found and did to whoever asked, with the delivery's number and its environment.

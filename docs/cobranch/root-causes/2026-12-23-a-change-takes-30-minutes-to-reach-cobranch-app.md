# A change to Cobranch takes about 30 minutes from push to cobranch.app

**Status**: 🟡 API changes no longer conflict in `rest.gen.go` since [ENG-584](https://linear.app/arikkfir/issue/ENG-584), and a new chart starts delivering within 30 seconds since [ENG-583](https://linear.app/arikkfir/issue/ENG-583); the rest still on `main` · **Seen in**: Cobranch's check `Continuous Integration` (Octomaton on the hub), its GitHub merge queue, pipeline `main`, `kfirs/infra`'s delivery to cobranch.app · **Since**: CI has grown back from the five minutes [ENG-242](https://linear.app/arikkfir/issue/ENG-242) reached in November · **Issue**: [ENG-582](https://linear.app/arikkfir/issue/ENG-582), [ENG-583](https://linear.app/arikkfir/issue/ENG-583), [ENG-584](https://linear.app/arikkfir/issue/ENG-584), [ENG-585](https://linear.app/arikkfir/issue/ENG-585), [ENG-586](https://linear.app/arikkfir/issue/ENG-586), [ENG-587](https://linear.app/arikkfir/issue/ENG-587), [ENG-588](https://linear.app/arikkfir/issue/ENG-588)

## 🎯 TL;DR

A clean change spends about 30 minutes from push to running on cobranch.app, and about 20 of them are waiting or work done twice: the merge queue tests again a tree the pull request already passed (8 minutes), cobranch.app looks for a new chart only every 10 minutes (5 on average), pipeline `main` builds again the images CI built (3), the delivery runs every unchanged root before upgrading (2), and CI's pods wait for a new node (1 a run). Each extra round multiplies this: four in five pull requests get a review round, and one in six must merge `main` in again, often more than once, because any two API changes conflict in generated `rest.gen.go`: each another 8-minute run, or about 28 more (a median 37 minutes from queue to merge, against 8) when it ejects the pull request from the queue.

## 🧭 How it's meant to work

```mermaid
flowchart LR
  P[Push] --> CI1[CI on the head<br/>~8 min]
  P --> R[AI review<br/>~2.5 min]
  CI1 --> Q[Merge queue]
  R --> Q
  Q --> CI2[CI on the merge group<br/>~8 min]
  CI2 --> M[Merge into main]
  M --> PUB[pipeline main:<br/>images, then chart<br/>~4 min]
  PUB --> REG[(Artifact Registry)]
  REG -. drift look,<br/>every 10 min .-> D[kfirs/infra delivery<br/>of every root]
  D --> H[root cobranch-app:<br/>helm upgrade]
  H --> L[cobranch.app runs<br/>the change]
  classDef waste fill:#ffe4e6,stroke:#e11d48,color:#881337
  class CI2,REG waste
```

A push to a pull request runs check `Continuous Integration` (pipeline `ci`, six tasks side by side) and the AI review. Auto-merge puts the pull request in GitHub's merge queue once both pass; the queue builds a merge group commit, runs `ci` on it, and merges. The push to `main` runs pipeline `main`, which publishes the images and then the chart `0.0.0-main.<n>.g<sha>`. `kfirs/infra`'s environment `production` follows those charts through a version range on root `cobranch-app`: at each drift look, Cobranch reads the registry's tags and, when the newest differs from the release's, queues a delivery of the environment, whose root `cobranch-app` runs `helm upgrade` ([cobranch.app design](https://cobranch.app/kfirs/infra/blob/main/docs/designs/cobranch-app.md), [a version range](../designs/delivery.md#a-version-range)).

## 💥 Root cause

No one stage is broken; the minutes go to waiting and to work done twice, in these places:

| Where | What it costs | Code or configuration at fault |
|-------|---------------|-------------------------------|
| Merge queue | A second full CI run, about 8 minutes, on a tree the head's run already passed (44 of the last 60 merges) | Octomaton starts pipeline `ci` for every `merge_group` event of `.octomaton.yaml`, whatever ran on the same tree; kept, as the owner canceled [ENG-582](https://linear.app/arikkfir/issue/ENG-582) |
| Chart to delivery | 0 to 10 minutes, measured 5 to 9.5, waiting for the next drift look | A Helm root's version range was read only every `delivery.driftInterval` (10m); nothing tells cobranch.app when a chart is pushed. Fixed by [ENG-583](https://linear.app/arikkfir/issue/ENG-583): a registry's chart is read every `delivery.versionRangeInterval`, 30 seconds ([a version range](../designs/delivery.md#a-version-range)) |
| CI itself | 7.2 minutes of work at the median, against five in November; four tasks finish within two minutes of each other | `.tekton/chart.task.yaml` builds three images in an empty Docker daemon and runs seven install and test steps in sequence; each task restores caches for ~50 s; `test-database` and `lint` take 5 to 6 minutes |
| Pipeline `main` | 3.5 to 7 minutes (median 4) to the chart, most of it rebuilding the images CI built; up to 14 more waiting behind the previous merge's run | `.tekton/main.yaml`: task `publish` builds again, and task `warm` shares the run that the concurrency group serializes; [ENG-585](https://linear.app/arikkfir/issue/ENG-585) publishes the chart ahead of the images, which name the commit, so its pods wait for them |
| CI pods | About a minute waiting for a node and pulling images, per run | Node pool `ci` of cluster `hub` scales with the runs, has spot nodes with empty disks, no image streaming |
| Delivery | 2 minutes of unchanged roots before the upgrade, 2.5 minutes after the pods are ready | A new chart delivers the whole environment; the tail after the rollout is unexplained |
| Rounds | 8 minutes per extra round; an ejected pull request merges a median 37 minutes after entering the queue, against 8 | `embedded-spec: true` in `internal/adapters/rest/oapi-codegen.yaml` makes `rest.gen.go` hold the API document as one compressed blob, which every API change rewrites; since [ENG-584](https://linear.app/arikkfir/issue/ENG-584), the API documents are embedded as written instead |

## 🔍 Evidence

One change end to end: pull request #441, 2026-12-23, UTC. Red is waiting or repeated work.

```mermaid
gantt
  title Pull request #441, push to cobranch.app in 30 minutes
  dateFormat HH:mm:ss
  axisFormat %H:%M
  section Pull request
  Octomaton starts CI                 :a0, 13:58:06, 13:58:24
  CI, waiting for a node and images   :crit, a1, 13:58:24, 14:00:29
  CI, task chart works (critical)     :a2, 14:00:29, 14:07:39
  AI review, approves                 :a3, 13:58:28, 14:01:13
  section Merge queue
  Queue builds the group              :crit, b0, 14:07:39, 14:08:08
  CI again, same tree                 :crit, b1, 14:08:08, 14:15:23
  GitHub merges                       :crit, b2, 14:15:23, 14:15:56
  section Release
  main builds the images again        :crit, c0, 14:16:00, 14:18:19
  main pushes the chart               :c1, 14:18:19, 14:19:40
  section Delivery
  Waiting for the drift look          :crit, d0, 14:19:40, 14:25:28
  Unchanged roots first               :crit, d1, 14:25:28, 14:27:27
  helm upgrade until pods ready       :d2, 14:27:27, 14:28:06
  cobranch.app runs 7b9a157           :milestone, d3, 14:28:06, 0s
  Root and delivery run on            :crit, d4, 14:28:06, 14:31:30
```

| Stage of a clean change | Typical minutes | Of which waiting or repeated | Status |
|-------------------------|-----------------|------------------------------|--------|
| Push to CI start | 0.1 | All: Octomaton takes 3 to 8 s | ✅ |
| CI on the head | 8.1 (p90 10.1) | ~1 for a node and images; ~0.8 restoring caches | ✅ |
| AI review | 2.5, beside CI | None on the path: it approved before CI ended in 57 of 60 | ✅ |
| CI end to merge group's run | 0.5 | All | ✅ |
| CI on the merge group | 7.8 (p90 9.4) | All of it in 73% of merges: same tree as the head | ✅ |
| Merge group's run to merged | 0.5 | All: GitHub | ✅ |
| Merge to chart in the registry | 4.1 (3.6 to 6.9) | ~3 rebuilding images; at times 2 to 14 behind the previous run | ✅ |
| Chart to delivery start | 5 on average (0 to 10) | All: drift look | ✅ |
| Delivery start to `helm upgrade` | 2 | All: unchanged roots | ✅ |
| `helm upgrade` to new pods ready | 0.7 | | ✅ |
| **Push to live** | **~30** | **~20** | ✅ |
| Live to the delivery's end, which sessions wait for | +3.4 | All; cause unknown | ❓ |

| Claim | Evidence | Status |
|-------|----------|--------|
| The merge queue re-tests the head's tree | 44 of the last 60 merge commits have a tree equal to their pull request's head; the branch had merged `main` in before its last push | ✅ |
| cobranch.app waits for the drift look | Charts of `0860c23`, `504549e`, `af7ee77`, `7b9a157` pushed 9m27s, 9m16s, 5m01s, 5m48s before the drift deliveries of `kfirs/infra` that took them (#163 and #164 the last two) | ✅ |
| `chart` is the usual critical task, others close behind | It ended the run in 9 of 15 runs, `lint` in 3, a test group in 3; median work: chart 6.9, test-database 6.2, lint 5.9, test-servers 5.1, test-others 4.8, build 3.0 minutes | ✅ |
| Runs wait for nodes | 12 of 15 runs had a pod waiting over a minute for a scale-up (`FailedScheduling` `Insufficient cpu`, `TriggeredScaleUp`) and its image pulls; the critical task waited a median 54 s | ✅ |
| `main` builds the images again | `publish` 139 to 215 s over 5 runs; `chart` built the same three images from the same tree in the merge group's run | ✅ |
| `main` runs queue behind `warm` | 5 of 59 merges waited 2 to 14 minutes for the previous `main` run; #425 waited 14 for #424's | ✅ |
| The delivery runs unchanged roots first | Delivery #164: root `cobranch-app` started 1m59s after the delivery, #163: 2m04s | ✅ |
| The upgrade's root runs on after the rollout | #164: migrate Job done 14:27:52, every pod ready 14:28:06, root ended 14:30:48 | ✅ fact, ❓ cause |
| `rest.gen.go` forces extra rounds | Since 2026-12-15: 35 of 39 merges of `main` into a branch conflicted, 28 in `rest.gen.go`, always inside `swaggerSpec`; 7 of the 10 traceable queue ejections | ✅ |
| Octomaton adds no delay | Check suite to PipelineRun 3 to 8 s; PipelineRun end to check completion 0 s | ❌ ruled out |
| The queue's settings limit it | Up to 5 groups built at once; its own overhead is ~23 s to start a group's run and ~32 s to merge after it | ❌ ruled out |

<details>
<summary>🔎 Inside a CI run: each task's steps (15 runs, 2026-12-22 and 23, medians)</summary>

| Task | Waiting for its pod | Work | Steps |
|------|---------------------|------|-------|
| `chart` | 53 s (max 125) | 6.9 min | `cluster` 238 s, `install` 37, `upgrade` 31, `test` 20, `retest` 20, `test-compacted` 21, `maintenance` 6, `backup` 5 |
| `test-database` | 15 s (max 136) | 6.2 min | `restore` 55 s, `test` 306 |
| `lint` | 41 s (max 126) | 5.9 min | `restore` 51 s, `lint` 277, `vet` 11 |
| `test-servers` | 13 s (max 135) | 5.1 min | `restore` 47 s, `test` 248 |
| `test-others` | 102 s (max 125) | 4.8 min | `restore` 47 s, `test` 276 |
| `build` | 10 s (max 113) | 3.0 min | `restore` 49 s, `generated` 56, `build` 61 |

Step `cluster` of `chart`, run `cobranch-ci-619dc77-2` (259 s): seeding Go's caches into the Docker daemon 56 s, image cobranch 100 s (Go compile 69 s, base images 15 s, export 12 s), cobranch-console 52 s (`npm ci` 20 s), cobranch-back-office 2 s, PostgreSQL's image 12 s, `docker save` and `kind load` 33 s; kind's cluster came up beside them, its node image pulled again each run.

</details>

<details>
<summary>🔎 Rounds: what multiplies the 30 minutes (119 pull requests merged 2026-12-15 to 23)</summary>

| Round | How often | Cost each |
|-------|-----------|-----------|
| Review asks for changes | 139 times; 94 pull requests (79%) at least once | A push: a CI run (~8 min) and a new review |
| `main` merged into a branch | 39 times, 35 with conflicts, 28 in `rest.gen.go` (19 pull requests) | A push: a CI run and a new review, which may ask for more |
| Ejected from the queue for `merge_conflict` | 14 pull requests | The above, then both checks again: a median 37 minutes (19 to 70) from first entering the queue to merging |
| CI fails on the head | 10 of 136 runs since 2026-12-18 (7%), in `test-servers`, `test-others`, `test-database`, `build` | A rerun or a fix push; flaky or real is unknown, the runs' logs are pruned |
| `test-others` killed for memory | #440's run of 2026-12-23, on a node just added for it | A rerun ([ENG-572](https://linear.app/arikkfir/issue/ENG-572), in progress) |

The median pull request was merged 28 minutes after it was opened, before its ~15 minutes to reach cobranch.app.

</details>

<details>
<summary>🔎 Sources</summary>

- PipelineRuns, TaskRuns, pods and events of namespace `ci-cobranch` in cluster `hub`, read on 2026-12-23 (they keep about a day).
- GitHub check runs of the heads and merge commits of the last 60 merged pull requests, and the timelines of the 119 merged since 2026-12-15 (`RemovedFromMergeQueueEvent.reason`).
- `git merge-tree` of each `Merge remote-tracking branch 'origin/main'` commit's parents, for the files that conflicted.
- `kfirs/infra`'s environment `production`: its drift deliveries of 2026-12-22 and 23, their roots, and the pods and events of namespace `cobranch-app`.
- Node pool `ci` and cluster `hub`'s autoscaling settings, from GKE.

</details>

## 🌍 Blast radius

Every change to Cobranch: 119 pull requests merged in the 8 days to 2026-12-23, up to 28 merges a day. Everyone waiting on a change waits through it: the owner, and the agents' sessions that follow a branch until its delivery ends. The CI node pool's waits hit Octomaton's, Fin's and tooling's runs too, and each new chart re-applies all of `kfirs/infra`'s roots on the cluster.

## 🩺 Still on `main`?

🟡 Partly. Since [ENG-584](https://linear.app/arikkfir/issue/ENG-584) (#451), API changes no longer rewrite a compressed blob in `rest.gen.go`. Since [ENG-583](https://linear.app/arikkfir/issue/ENG-583)'s fix, which ships this write-up, a chart pushed into a registry's range starts delivering within `delivery.versionRangeInterval`, 30 seconds. The rest stands as it was at Cobranch's `7cab688`, 2026-12-23.

## 📊 Confidence

High for the stage times, the repeated merge group runs, the drift wait, the rebuilt images and the `rest.gen.go` conflicts: each is measured on several runs. Not verified: why root `cobranch-app` runs on for 2.5 minutes after its pods are ready, and whether the 7% of failed head runs were flaky.

## 🏁 Outcome

Filed, ranked by the minutes they save on a clean change, with the owner's decisions:

| Rank | Issue | Saves | Decision |
|------|-------|-------|----------|
| 1 | [ENG-582](https://linear.app/arikkfir/issue/ENG-582): a pull request already up to date with `main` merges as soon as it enters the queue | ~8 min on 73% of merges | ❌ Canceled: the merge queue keeps running CI on the merge group |
| 2 | [ENG-583](https://linear.app/arikkfir/issue/ENG-583): a new chart starts rolling out within a minute | ~5 min on average, up to 10 | ✅ Fixed with this write-up: a registry's chart in a range is read every 30 seconds, apart from the drift look ([a version range](../designs/delivery.md#a-version-range)) |
| 3 | [ENG-588](https://linear.app/arikkfir/issue/ENG-588): CI passes in about five minutes again | ~2 min a run, ~4 a change | Open |
| 4 | [ENG-585](https://linear.app/arikkfir/issue/ENG-585): the chart is in the registry within a minute of the merge | ~3 min, up to 14 when merges are close | 🔧 In progress: pipeline `main` publishes the chart ahead of the images; the chart names the commit's images, and its pods wait until they are pushed |
| 5 | [ENG-586](https://linear.app/arikkfir/issue/ENG-586): a CI run's pods start within 15 seconds | ~1 min a run, ~2 a change | Open |
| 6 | [ENG-587](https://linear.app/arikkfir/issue/ENG-587): a new chart's delivery takes about a minute | ~2 min to live, ~5 to the delivery's end | Open |
| ⚠️ | [ENG-584](https://linear.app/arikkfir/issue/ENG-584): API changes stop conflicting in `rest.gen.go` | Nothing on a clean change; 8 min a forced merge, ~28 an ejection, on about one pull request in six | ✅ On `main` (#451): the API documents are embedded as written, not as a compressed blob in `rest.gen.go` and `adminapi.gen.go`; the rest of the generated Go stays committed, so a clone compiles as it is |

With the others done and the merge queue's second run kept, a clean change would reach cobranch.app in about 18 minutes. This write-up ships with [ENG-583](https://linear.app/arikkfir/issue/ENG-583)'s fix.

# A change to Cobranch takes about 30 minutes from push to cobranch.app

**Status**: 🟡 API changes no longer conflict in `rest.gen.go` since [ENG-584](https://linear.app/arikkfir/issue/ENG-584), pipeline `main` publishes the chart at once since [ENG-585](https://linear.app/arikkfir/issue/ENG-585), and a new chart starts delivering within 30 seconds since [ENG-583](https://linear.app/arikkfir/issue/ENG-583); the rest still on `main` · **Seen in**: Cobranch's check `Continuous Integration` (Octomaton on the hub), its GitHub merge queue, pipeline `main`, `kfirs/infra`'s delivery to cobranch.app · **Since**: CI has grown back from the five minutes [ENG-242](https://linear.app/arikkfir/issue/ENG-242) reached in November · **Issue**: [ENG-582](https://linear.app/arikkfir/issue/ENG-582), [ENG-583](https://linear.app/arikkfir/issue/ENG-583), [ENG-584](https://linear.app/arikkfir/issue/ENG-584), [ENG-585](https://linear.app/arikkfir/issue/ENG-585), [ENG-586](https://linear.app/arikkfir/issue/ENG-586), [ENG-587](https://linear.app/arikkfir/issue/ENG-587), [ENG-588](https://linear.app/arikkfir/issue/ENG-588), [ENG-603](https://linear.app/arikkfir/issue/ENG-603), [ENG-604](https://linear.app/arikkfir/issue/ENG-604), [ENG-605](https://linear.app/arikkfir/issue/ENG-605), [ENG-606](https://linear.app/arikkfir/issue/ENG-606)

## 🎯 TL;DR

A clean change spends about 30 minutes from push to running on cobranch.app, and about 20 of them are waiting or work done twice: the merge queue tests again a tree the pull request already passed (8 minutes), cobranch.app looks for a new chart only every 10 minutes (5 on average), pipeline `main` builds again the images CI built (3), the delivery runs every unchanged root before upgrading (2), and CI's pods wait for a new node (1 a run). Each extra round multiplies this: four in five pull requests get a review round, and one in six must merge `main` in again, often more than once, because any two API changes conflict in generated `rest.gen.go`: each another 8-minute run, or about 28 more (a median 37 minutes from queue to merge, against 8) when it ejects the pull request from the queue.

CI's own run grew from five minutes to seven mostly because its tests run four at a time against about 860 PostgreSQL databases a run, each copied from a template and dropped, which writes 17 GiB and forces a checkpoint per drop; memory and thrashing are ruled out.

## 🧭 How it's meant to work

```mermaid
flowchart LR
  P[Push] --> CI1[CI on the head<br/>~8 min]
  P --> R[AI review<br/>~2.5 min]
  CI1 --> Q[Merge queue]
  R --> Q
  Q --> CI2[CI on the merge group<br/>~8 min]
  CI2 --> M[Merge into main]
  M --> PUB[pipeline main:<br/>the chart beside the images,<br/>since ENG-585]
  PUB --> REG[(Artifact Registry)]
  REG -. look at version ranges, every 30 s,<br/>since ENG-583: the drift look,<br/>every 10 min, before .-> D[kfirs/infra delivery<br/>of every root]
  D --> H[root cobranch-app:<br/>helm upgrade]
  H --> L[cobranch.app runs<br/>the change]
  classDef waste fill:#ffe4e6,stroke:#e11d48,color:#881337
  class CI2 waste
```

A push to a pull request runs check `Continuous Integration` (pipeline `ci`, six tasks side by side) and the AI review. Auto-merge puts the pull request in GitHub's merge queue once both pass; the queue builds a merge group commit, runs `ci` on it, and merges. The push to `main` runs pipeline `main`, which publishes the chart `0.0.0-main.<n>.g<sha>` beside the images since [ENG-585](https://linear.app/arikkfir/issue/ENG-585), after them before. `kfirs/infra`'s environment `production` follows those charts through a version range on root `cobranch-app`: every `delivery.versionRangeInterval`, 30 seconds, since [ENG-583](https://linear.app/arikkfir/issue/ENG-583), and at each drift look, every 10 minutes, before, Cobranch reads the registry's tags and, when the newest differs from the release's, queues a delivery of the environment, whose root `cobranch-app` runs `helm upgrade` ([cobranch.app design](https://cobranch.app/kfirs/infra/blob/main/docs/designs/cobranch-app.md), [a version range](../designs/delivery.mdx#a-version-range)).

## 💥 Root cause

No one stage is broken; the minutes go to waiting and to work done twice, in these places:

| Where | What it costs | Code or configuration at fault |
|-------|---------------|-------------------------------|
| Merge queue | A second full CI run, about 8 minutes, on a tree the head's run already passed (44 of the last 60 merges) | Octomaton starts pipeline `ci` for every `merge_group` event of `.octomaton.yaml`, whatever ran on the same tree; kept, as the owner canceled [ENG-582](https://linear.app/arikkfir/issue/ENG-582) |
| Chart to delivery | 0 to 10 minutes, measured 5 to 9.5, waiting for the next drift look | A Helm root's version range was read only every `delivery.driftInterval` (10m); nothing tells cobranch.app when a chart is pushed. Fixed by [ENG-583](https://linear.app/arikkfir/issue/ENG-583): a registry's chart is read every `delivery.versionRangeInterval`, 30 seconds ([a version range](../designs/delivery.mdx#a-version-range)) |
| CI itself | 7.2 minutes of work at the median, against five in November; four tasks finish within two minutes of each other | `.tekton/chart.task.yaml` builds three images in an empty Docker daemon and runs seven install and test steps in sequence; each task restores caches for ~50 s; `test-database` and `lint` take 5 to 6 minutes. The tests run 4 at a time (`GOMAXPROCS=4`), each test task compiles the change again with `-race`, and each test copies and drops a database: ~860 a run, each drop forcing a checkpoint ([inside the test tasks](#inside-the-test-tasks-where-the-minutes-go)) |
| Pipeline `main` | 3.5 to 7 minutes (median 4) to the chart, most of it rebuilding the images CI built; up to 14 more waiting behind the previous merge's run | `.tekton/main.yaml`: task `publish` builds again, and task `warm` shares the run that the concurrency group serializes; since [ENG-585](https://linear.app/arikkfir/issue/ENG-585) (#452), pipeline `main` publishes the chart at once, beside the images, which the chart names by the commit, so its pods wait for them |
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
| The tests run too few at a time | `-parallel` and `-p` follow `GOMAXPROCS=4`; `test-database` keeps about 2 of its node's 8 cores busy; locally `internal/adapters/postgres` takes 118 s at 4, 72 at 8, 54 at 16 | ✅ |
| Test databases cost the disk | ~860 databases created and dropped a run, 17 GiB written, 39 s of forced checkpoints in `test-database` alone | ✅ |
| Nodes run out of memory and thrash | Node memory peaked at 54% of allocatable over 301 nodes and 30 hours; no evictions; OOM kills only during [ENG-572](https://linear.app/arikkfir/issue/ENG-572) | ❌ ruled out |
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

### Inside the test tasks: where the minutes go

Measured on 2026-12-23 from cluster `hub`'s Cloud Logging (every CI test step's `ok` lines since 2026-11-25, and the PostgreSQL sidecars' checkpoint log), Cloud Monitoring (every `ci-cobranch` container's CPU and memory, and pool `ci`'s nodes and disks, for the last 30 hours: 148 runs, 301 nodes), the TaskRuns of 15 runs of 2026-12-22 and 23, and local runs of the same tests (`go test -race -count=1`, `GOMAXPROCS=4` as CI sets it, PostgreSQL 18.6 with CI's flags and 512Mi limit, on a 12-core Mac; local seconds are about half of CI's).

#### A typical run's test tasks, step by step (medians)

| Task | Wait for its pod | Clone | Restore caches | Compile and link | Tests run | Work |
|------|------------------|-------|----------------|------------------|-----------|------|
| `test-database` | 15 s ([ENG-586](https://linear.app/arikkfir/issue/ENG-586)) | 4 s | 55 s | 48 s (4 to 166) | 249 s: `internal/adapters/postgres` alone | 6.2 min |
| `test-servers` | 13 s | 4 s | 47 s | ~100 s (21 to 498) | ~160 s: `rest` 157, `gitserver` 143, `cmd/cobranch` 130, side by side | 5.1 min |
| `test-others` | 102 s | 4 s | 48 s | interleaved | ~190 s today (273 before [ENG-595](https://linear.app/arikkfir/issue/ENG-595)): 95 packages, 4 at a time; `helmrelease` 57, `graphql` 52, `render` 47, `mcpserver` 21 (95 before ENG-595) | ~4 min |

"Compile and link" is the step's time beyond its slowest package. Linking alone is cheap (four of the biggest test binaries link in 7.6 s locally on a warm cache), so it is recompiling, with `-race`, the packages a change touched and those importing them; each of the three test tasks does it again.

Inside `test-database`'s 249 s:

| Where | Share | Numbers |
|-------|-------|---------|
| 481 tests on a copy of the template database | 74% of test time | median 0.77 s each, locally |
| 42 tests that migrate a database of their own (migrations up and down) | 26% | median 4.4 s, longest 13 s (`TestCustomRolesRollback`), locally |
| Run 4 at a time | all of it | `-parallel` follows `GOMAXPROCS=4`; the tests' process keeps 0.74 of a core busy, PostgreSQL 1.19 |
| PostgreSQL's forced checkpoints | 39 s per run, in 660 checkpoints | one per `DROP DATABASE`, each test's cleanup waits for it; p50 37 ms, p99 0.5 s, max 2.5 s |
| PostgreSQL's writes | 13 GiB per run | 8 GiB by those checkpoints, 5 GiB of WAL: each copy of the 14 MB template goes through the WAL (`CREATE DATABASE`'s default `WAL_LOG`) |

#### The suspects

| Suspect | Verdict | Numbers |
|---------|---------|---------|
| Lack of parallelism | ✅ confirmed, the largest | `go test`'s `-parallel` and `-p` both follow `GOMAXPROCS=4`. `test-database` keeps 0.74 core (tests) + 1.19 (PostgreSQL) busy on an 8-core node; `test-servers` 2.0 + 0.6. Locally, `internal/adapters/postgres` takes 118 s at 4, 72 at 8, 54 at 16; the servers group 153 s at 4, 79 at 16 (`gitserver` 113 → 58). What stays serial: `cmd/cobranch` 21 of 21 tests (16 use `t.Setenv`, each migrating a fresh database; 71 s locally, 130 in CI, whatever `-parallel` is), `rest` 229 of 256 (56 s locally), `graphql` 139 of 155 |
| Too many PostgreSQL instances | ❌ ruled out as servers, ✅ confirmed as databases | Three servers a run, one per test task, each under 1 core on average and 185 to 421 MiB of its 512 MiB. But `test-database` creates and drops ~660 databases a run, `test-servers` ~180, `test-others` ~16: each a WAL-logged copy of a 14 MB template and a drop that forces a checkpoint. That writes 13 GiB (database) and 4 GiB (servers) a run, and it is what stops more parallelism from helping: locally, PostgreSQL capped at 2 CPUs gives 109 s at 4 and 110 s at 16; capped also at 60 MB/s of writes, 128 s at 4 and a 10-minute timeout at 16, having written 18 GB |
| Nodes out of memory and thrashing | ❌ ruled out | Node memory peaked at 54% of allocatable (median 12%) over 301 nodes and 30 hours. No eviction (4,643 `TaintManagerEviction` events in 30 days, all "Cancelling deletion"). OOM kills only on 2026-12-23 14:00 to 14:24 ([ENG-572](https://linear.app/arikkfir/issue/ENG-572), gone with [ENG-595](https://linear.app/arikkfir/issue/ENG-595)). Major page faults: `test-others` ~4,900 a run (peak 37/s), PostgreSQL ~0. Close to their limits, though no slower for it: `test-others` peaks at a median 2.5 GiB of its 3 GiB working set (47 of 147 runs above 85%, page cache included), `lint` 4.6 of 6 GiB (19 above 85%) |
| Nodes' CPU saturated | ⚠️ confirmed, small | During a third of the minutes a test or lint task works, its node is over 90% of its allocatable CPU (over 98% in 14 to 23%). Runs on such nodes are slower: `postgres` +13% (~33 s), `render` +16%, `graphql` +19%, `rest` +3%, `gitserver` +4%, `cmd/cobranch` 0. About 8 s on an average `test-database` run |
| Disk I/O on spot nodes | ⚠️ confirmed, small directly | Pool `ci`'s 50 GB pd-balanced boot disks reach their write cap (160 to 220 MiB/s in a second) in 73% of node-minutes; average writes 38 MiB/s (p90 99); I/O latency a median 17 ms while writing 20 to 80 MiB/s (p90 45 ms), queue depth p90 30. Never reported degraded. The tests' PostgreSQL is the largest writer found (~17 GiB a run). Locally, capping PostgreSQL's writes at 60 MB/s slows `internal/adapters/postgres` by 17% at today's parallelism |
| Cache restore | ⚠️ known, cause unverified | 47 to 55 s. `race.tar.gz` is 625 MB, 2.7 GiB and 16,924 files unpacked, all restored whatever the group compiles; the node's disk writes only 40 to 60 MiB/s meanwhile, so the single `curl \| tar -xz` stream, not the disk, looks like the limit |
| Compile and link | ✅ confirmed | 48 s (`test-database`) and ~100 s (`test-servers`) before the first test; linking is ~2 s a binary, so it is the change's packages compiled again with `-race` in each of the three tasks, at 4 at a time |

#### What it means for the check

`chart` (6.9 min), `test-database` (6.2), `lint` (5.9) and `test-servers` (5.1) end within two minutes of each other, so each fix below shortens its task by its minutes but the check only by what the next-longest task allows; together with [ENG-588](https://linear.app/arikkfir/issue/ENG-588)'s other parts (chart's images, lint) they bring the check back toward five minutes: [ENG-603](https://linear.app/arikkfir/issue/ENG-603) to [ENG-606](https://linear.app/arikkfir/issue/ENG-606), ranked in the outcome below.

Evidence also added to [ENG-588](https://linear.app/arikkfir/issue/ENG-588) (this breakdown) and [ENG-591](https://linear.app/arikkfir/issue/ENG-591) (Cloud Monitoring has every CI container's memory; `test-others`' median peak fell from 2.49 to 1.63 GiB after [ENG-595](https://linear.app/arikkfir/issue/ENG-595), 3 of 34 runs above 85% since).

<details>
<summary>🔎 Sources</summary>

- PipelineRuns, TaskRuns, pods and events of namespace `ci-cobranch` in cluster `hub`, read on 2026-12-23 (they keep about a day).
- GitHub check runs of the heads and merge commits of the last 60 merged pull requests, and the timelines of the 119 merged since 2026-12-15 (`RemovedFromMergeQueueEvent.reason`).
- `git merge-tree` of each `Merge remote-tracking branch 'origin/main'` commit's parents, for the files that conflicted.
- `kfirs/infra`'s environment `production`: its drift deliveries of 2026-12-22 and 23, their roots, and the pods and events of namespace `cobranch-app`.
- Node pool `ci` and cluster `hub`'s autoscaling settings, from GKE.
- For the test tasks: Cloud Logging's CI test steps since 2026-11-25 and PostgreSQL sidecars' checkpoint logs, Cloud Monitoring's containers, nodes and disks of pool `ci` for 30 hours, and local runs of the same tests (see [inside the test tasks](#inside-the-test-tasks-where-the-minutes-go)).

</details>

## 🌍 Blast radius

Every change to Cobranch: 119 pull requests merged in the 8 days to 2026-12-23, up to 28 merges a day. Everyone waiting on a change waits through it: the owner, and the agents' sessions that follow a branch until its delivery ends. The CI node pool's waits hit Octomaton's, Fin's and tooling's runs too, and each new chart re-applies all of `kfirs/infra`'s roots on the cluster.

## 🩺 Still on `main`?

🟡 Partly. Since [ENG-584](https://linear.app/arikkfir/issue/ENG-584) (#451), API changes no longer rewrite a compressed blob in `rest.gen.go`. Since [ENG-585](https://linear.app/arikkfir/issue/ENG-585) (#452), pipeline `main` publishes the chart at once, beside the images. Since [ENG-583](https://linear.app/arikkfir/issue/ENG-583)'s fix, which ships this write-up, a chart pushed into a registry's range starts delivering within `delivery.versionRangeInterval`, 30 seconds. The rest stands as it was at Cobranch's `7cab688`, 2026-12-23.

## 📊 Confidence

High for the stage times, the repeated merge group runs, the drift wait, the rebuilt images, the `rest.gen.go` conflicts and the test tasks' parallelism and databases: each is measured on several runs, the last also locally. Not verified: why root `cobranch-app` runs on for 2.5 minutes after its pods are ready; whether the 7% of failed head runs were flaky; how much of CI's 2x over local time is the e2 CPUs' speed rather than contention; the Docker daemon's CPU in task `chart` (its nested containers' CPU does not show in the sidecar's metrics); and what limits the cache restore, which would need a profile on a node.

## 🏁 Outcome

Filed, ranked by the minutes they save on a clean change, with the owner's decisions:

| Rank | Issue | Saves | Decision |
|------|-------|-------|----------|
| 1 | [ENG-582](https://linear.app/arikkfir/issue/ENG-582): a pull request already up to date with `main` merges as soon as it enters the queue | ~8 min on 73% of merges | ❌ Canceled: the merge queue keeps running CI on the merge group |
| 2 | [ENG-583](https://linear.app/arikkfir/issue/ENG-583): a new chart starts rolling out within a minute | ~5 min on average, up to 10 | ✅ Fixed with this write-up: a registry's chart in a range is read every 30 seconds, apart from the drift look ([a version range](../designs/delivery.mdx#a-version-range)) |
| 3 | [ENG-588](https://linear.app/arikkfir/issue/ENG-588): CI passes in about five minutes again | ~2 min a run, ~4 a change, through 3a to 3d and the chart's images and lint | Open |
| 3a | [ENG-604](https://linear.app/arikkfir/issue/ENG-604): task `test-database` tests `internal/adapters/postgres` in under 100 seconds | ~2.5 min of `test-database` | Open |
| 3b | [ENG-603](https://linear.app/arikkfir/issue/ENG-603): a CI run's test databases write under 2 GiB to its nodes' disks | Needed for 3a; ~17 GiB of writes a run off every node's disk | Open |
| 3c | [ENG-605](https://linear.app/arikkfir/issue/ENG-605): task `test-servers` runs its slowest package in under 80 seconds | ~1.3 min of `test-servers` | Open |
| 3d | [ENG-606](https://linear.app/arikkfir/issue/ENG-606): CI's test tasks start their tests within 20 seconds of restoring their caches | ~0.5 to 1.5 min of each test task | Open |
| 4 | [ENG-585](https://linear.app/arikkfir/issue/ENG-585): the chart is in the registry within a minute of the merge | ~3 min, up to 14 when merges are close | ✅ On `main` (#452): pipeline `main` publishes the chart at once, beside the images; the chart names the commit's images, and its pods wait until they are pushed |
| 5 | [ENG-586](https://linear.app/arikkfir/issue/ENG-586): a CI run's pods start within 15 seconds | ~1 min a run, ~2 a change | Open |
| 6 | [ENG-587](https://linear.app/arikkfir/issue/ENG-587): a new chart's delivery takes about a minute | ~2 min to live, ~5 to the delivery's end | Open |
| ⚠️ | [ENG-584](https://linear.app/arikkfir/issue/ENG-584): API changes stop conflicting in `rest.gen.go` | Nothing on a clean change; 8 min a forced merge, ~28 an ejection, on about one pull request in six | ✅ On `main` (#451): the API documents are embedded as written, not as a compressed blob in `rest.gen.go` and `adminapi.gen.go`; the rest of the generated Go stays committed, so a clone compiles as it is |

With the others done and the merge queue's second run kept, a clean change would reach cobranch.app in about 18 minutes. This write-up ships with [ENG-583](https://linear.app/arikkfir/issue/ENG-583)'s fix.

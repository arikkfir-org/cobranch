# Cobranch delivery reconciliation

> **Snapshot.** This design lives in its [delivery reconciliation
> page](https://claude.ai/artifact/GJCGxU3sktnyPQPzAiUGdA), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-12-12, and synced again once Cobranch's shape settles.

**Status**: Agreed 2026-12-12 · v9 · dry mode · Reworks [delivery](delivery.md#applying) · Uses [run ID
tokens](run-id-tokens.md) · Six slices

An environment names the branches it serves and runs every root the file declares, but those that [name other environments](#a-root-for-some-environments), of any kind, Terraform, Kustomize,
Helm, plain manifests, [an image](image-delivery.md) or [files for a bucket](bucket-delivery.md), each after the roots it depends on. It is always in one of four states, sync, drift, error or
paused: the controller keeps observing it, applies a drift, retries with backoff and gives up in error, and a member can
Sync now or Pause. Terraform runs in a sandboxed pod through an optional adapter, in a workspace per environment.

## What changes

The rules for the delivery module, against what cobranch `main` (`9bdf47f`) did before them:

**Delivery today: a push applies; the timer re-applies without comparing**

![Delivery today: a push applies; the timer re-applies without comparing](delivery-reconciliation/today.svg)

The timer is there; the comparison is not. This design adds the comparison to both kinds of target, and a state machine
around it.

| | Before | This design |
| --- | --- | --- |
| Shape | Targets (a cluster and namespace per branch pattern) and roots | **Environments** (branch patterns), **roots** by kind and name, each with what it depends on, **options** per kind |
| States | Synced or Out of sync (was the branch head delivered), Paused beside it, health apart | **sync, drift, error, paused**; health stays beside them for Kubernetes |
| Reconciling | A push applies; every 10 minutes a resync re-applies the last render without comparing | **Observe, compare, apply** on every push, timer and Sync now |
| Drift | Never seen: hand edits are put back silently | **A difference is drift**, shown with what differs, then applied |
| Failures | A failed delivery fails; the next resync tries again, for ever | **Exponential backoff**, then **error**, which gives up until Sync now |
| Controls | Redeliver, Pause, Resume, Start | **Sync now** (Redeliver renamed, also leaves error), **Pause**, Resume, Start |
| Kubernetes | Helm, Kustomize, plain manifests | The same three, each observed by dry-run; a Helm root a real Helm release since [ENG-428](https://linear.app/arikkfir/issue/ENG-428) ([Helm releases](delivery.md#helm-releases)) |
| Terraform | None | Plan: changes are drift, none is sync; drift applies; a failed apply is error until Sync now; a **workspace per environment** |

## `/cobranch.yaml`

```yaml
# /cobranch.yaml
delivery:
  options:                                   # per kind, for every environment; from main only
    terraform:
      image: ghcr.io/opentofu/opentofu:1.10.7
      command: tofu                          # terraform by default
      driftInterval: 1h                      # how often to plan for drift
    kubernetes:
      clusterSecretID: 0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90   # none: this installation's own cluster
      driftInterval: 10m
  roots:                                     # named, by kind; from the delivered branch
    terraform:
      cloud:
        path: infra/cloud
        env:
          CLOUDFLARE_API_TOKEN: {secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63}
        vars:
          region: me-west1
          prefix: acme-${branch.slug}
      github:                                # depends on nothing: runs beside cloud
        path: infra/github
    kustomize:
      crds:
        path: deploy/manifests/crds
        dependsOn: [cloud]                   # optional; roots of any kind
      app:
        path: deploy/overlays/${environment}
        dependsOn: [crds]
    manifests:                               # plain: every .yaml, .yml and .json under path
      extra:
        path: deploy/extra
        dependsOn: [app]
        adopt: true                          # optional: takes objects that exist and are no environment's
  environments:                              # from main only
    production:
      branches: [main]
      dryRun: true                           # optional: observe only, apply nothing
      kubernetes:
        namespace: acme-api
    preview:
      branches: ["feature/**"]
      kubernetes:
        namespace: acme-api-${branch.slug}
        url: https://${branch.slug}.preview.example.com
```

- **`options`** hold each kind's settings for every environment; an environment may override any of them under its own
  `terraform` or `kubernetes` key, such as a production cluster of its own.
- **`roots`** are named once, by kind: `terraform`, `kustomize`, `manifests` and `helm`. A name is unique across kinds.
  Roots come from the delivered branch, so a branch tests its own changes to them.
- **`environments`** come from `main` only, as targets do today, so a branch can't send itself somewhere. An environment
  is the pattern; each live branch it matches gets an instance of it, as today. A branch that several environments match
  gets each. One that names `tags` in `branches`' place, and `reachableFrom` beside it, delivers each tag pushed that
  matches them to its one instance ([tags](delivery.md#tags)).
- **`dependsOn`** on a root names the roots, of any kind, that must succeed before it runs. Roots with nothing between
  them run at the same time.
- **Every environment runs every root,** unless the root names its own. An environment lists none: only `dependsOn`
  orders them, and roots that name none run at the same time (decided 2026-12-10).
- **`environments`** on a root, of any kind, names the environments that deliver it, by their plain names:
  `environments: [production]`. Without the key every environment does. See [a root for some environments](#a-root-for-some-environments).
- **`dryRun: true`** puts an environment in [dry mode](#dry-mode): its deliveries observe its roots and apply nothing.
- **`kubernetes.namespace`** is optional: without it, an environment's namespace is named after the organization, the
  repository, the environment and the branch. **`kubernetes.serviceAccount`** is optional too, for the installation's
  own cluster: the account Cobranch makes in the namespace and delivers as, named after the repository by default
  ([delivery](delivery.md#this-installations-cluster)).
- **Variables** are today's, plus `${environment}`: `${branch}`, `${branch.slug}`, `${commit}`, `${namespace}`,
  `${repository}`, `${organization}`, and `${tag}` in place of the branch's two in a tag's delivery.
- **Today's `targets`** are read as environments for a while, each with its roots in file order; the file's check names
  the new shape.

## Roots as a graph

An environment's roots run in any order, by what each depends on: an optional `dependsOn` on each root, of either kind
(agreed 2026-12-10, slice 4). The controller owns the order, and each root runs in a pod of its own. Slices 1 to 3 ran
them as one list, Terraform roots first, inside one pod.

**Roots form a graph; a root runs once the roots it depends on succeeded**

![Roots form a graph; a root runs once the roots it depends on succeeded](delivery-reconciliation/graph.svg)

The owner’s example. No order is written anywhere: it follows from what each root depends on.

```yaml
delivery:
  roots:
    terraform:
      infra-gke:    { path: terraform/gke }
      infra-github: { path: terraform/github }
    kustomize:
      crds: { path: deploy/crds, dependsOn: [infra-gke] }
      app:  { path: deploy/app,  dependsOn: [crds] }
  environments:
    production:
      branches: [main]
```

- **`dependsOn`** names roots of any kind. A root runs once every root it depends on succeeded; a root that depends on
  nothing runs at once.
- **Roots with nothing between them run at the same time,** each root in a pod of its own, so one root's command and
  environment never meet another's.
- **Claiming a delivery plans its roots,** each with the roots it depends on. The controller then steps the delivery
  every few seconds, under a lease, until every root has ended.
- **One controller steps a delivery at a time.** A step keeps its lease for as long as it works, renewing it every
  quarter of the lease, and stops once it can't, or another controller holds the delivery; it lets go of its own lease
  only. A root is marked running before its pod starts, once: a controller that finds it started leaves it, and a pod
  already there for a root is that root's, kept as it is
  ([root cause](../root-causes/2026-12-15-vanished-root-pods.md)).
- **A Terraform root's pod** runs that one root and ends; its outcome is the root's.
- **A Kubernetes root's pod** renders that one root for what the cluster serves at that moment, so it sees the kinds an
  earlier root installed, and uploads its render (`POST …/deliveries/{number}/manifests?root=<name>`). The controller
  applies it at once.
- **An environment has every root the commit's file declares,** but those that [name other environments](#a-root-for-some-environments). A `dependsOn` that names an unknown root fails the
  file's check, as does a root that depends on itself, directly or through others.
- **A failed root stops only the roots that depend on it.** The others finish; then the delivery fails, naming each root
  that failed with its reason, and those that didn't run. The environment is in error or backs off, as before.
- **When every root succeeded,** the roots' renders, joined in the order they ran, become the delivery's render, and the
  delivery applies as a whole: that is where objects the render dropped are pruned, and where the environment takes its
  revision and health.
- **A root the namespace's quota has no room for** stays waiting and is tried again on the next pass.
- **A look at Terraform roots follows the graph among them.**
- **A teardown runs the graph in reverse,** one root at a time: a root is taken apart once every root that depends on it
  is gone. A Kubernetes root's turn deletes the objects it applied, which the environment's inventory records by root,
  and lists those the cluster no longer holds ([What an apply did](delivery.md#what-an-apply-did)); a Terraform root's
  turn is a pod that destroys it. The namespace goes with the last Kubernetes root. Objects no root
  applied (an environment of today's `targets`, or one delivered before this) go first.
- **An environment's `roots` list is gone:** a file that still has one fails its check, saying so. Every environment
  then needs what the roots it delivers need: Terraform's image when one of them is a Terraform root, and a namespace
  when the file declares a Kubernetes root, [whichever environments deliver it](#a-root-for-some-environments).
- **Today's `targets` shape** keeps rendering its roots together, in file order, in one pod.

Rejected: one pod whose containers wait for each other through a board the controller keeps, which needs a second
protocol inside the pod; and rendering every Kubernetes root before applying any, since a root then can't see the kinds
or the cluster an earlier root made.

### A root for some environments

A root with `environments` is delivered only by the environments it names ([ENG-532](https://linear.app/arikkfir/issue/ENG-532)). A repository whose branches publish a dev image, and whose `main` also publishes files to a bucket, holds the bucket root to production, and dev needs no bucket:

```yaml
delivery:
  roots:
    image:
      site: { source: {artifact: image}, repository: site, tags: ["${commit.short}"] }
    bucket:
      pages:
        source: {artifact: pages}
        bucket: site
        prefix: pages/
        environments: [production]           # only these; every environment without the key
  environments:
    dev:
      branches: ["**", "!main"]
      image: { registry: dev.example.com }
    production:
      branches: [main]
      image: { registry: example.com }
      buckets:
        site: { url: gs://example-bucket, credentials: { idToken: { … } } }
```

- **The list** holds one or more distinct environment names, no patterns. A name the same file's `environments` doesn't declare is refused when the file is pushed, with its line, as is any name in a file that declares no environments. The root's file is the branch's and the environments are `main`'s, so a name `main` doesn't declare yet is no error at delivery: no environment of that name exists to deliver it.
- **An environment's delivery leaves the other roots out:** they aren't planned, rendered, looked at for drift or shown among its roots. A root it keeps doesn't wait for one it leaves out; a `dependsOn` that names a root the file doesn't declare is still refused.
- **An environment needs a kind's settings only for the roots it delivers:** no `buckets` without a bucket root of its own, and so for `image` and `terraform`. A bucket or image root that does reach an environment with no bucket or registry still fails its delivery, and the reason names the key.
- **`kubernetes` goes by the file, not the environment:** while the file declares a Kubernetes root, every environment keeps its cluster and namespace, its own or the default, whether or not it delivers one. An environment a root is held away from then prunes it where it delivered it, and never moves to another cluster for it.
- **An environment left with no root** delivers nothing and succeeds, as one whose file declares none.
- **Holding a root away from an environment that delivered it** is, there, removing the root from the file: the next delivery prunes a Kubernetes root's objects and uninstalls a Helm root's release. What a Terraform, image or bucket root made stays, and the environment forgets the root: no look returns to it, and its teardown doesn't destroy it. Destroy a Terraform root's resources before holding it away.

## The state machine

**Every environment is in one of four states**

![Every environment is in one of four states](delivery-reconciliation/states.svg)

Dashed arrows are a member’s controls. Pause works from every state, and Sync now from every state but Paused: it
observes at once, applies on a difference and resets the backoff. Health (Progressing, Degraded) stays beside the state
for Kubernetes, as today.

- **sync:** the last observation found every root of the environment matching its branch head.
- **drift:** some root differs, because a new commit arrived or someone changed the target. The controller is applying,
  or waiting to retry. Today's "Out of sync" folds in here.
- **error:** the controller gave up. It stays until a member presses **Sync now**, and says why: the root that failed
  and its reason.
- **paused:** a member paused it. Nothing is observed or applied, and pushes queue nothing; **Resume** observes at once.
- **Deleting the branch destroys the environment,** paused or not: its roots in the reverse of the order they deliver in
  ([Roots as a graph](#roots-as-a-graph)), a Kubernetes root by deleting what it applied and a Terraform root by
  `destroy`, then its workspace. `main`'s are never destroyed.
- **Health is not a state.** A Kubernetes root can be Progressing or Degraded while the environment is in sync, read by
  kstatus as today.
- **One at a time per environment,** as today: a push supersedes a queued or observing delivery, never an applying one.

## The reconcile loop

**The reconcile loop: observe, compare, apply, back off**

![The reconcile loop: observe, compare, apply, back off](delivery-reconciliation/loop.svg)

A Terraform apply that fails may have changed part of the target, so it never retries by itself: a person reads the
error and presses Sync now. A Kubernetes apply is idempotent, so it retries, and so does a Terraform root that fails
before its apply starts, which changed nothing.

- **Four triggers:** a push to the branch (or into `main`, for environments), each kind's `driftInterval`,
  `delivery.versionRangeInterval` for a Helm root that names a registry's chart by a range, and Sync now. An
  environment observes all its roots on a push or Sync now; on a timer, only the roots whose kind's interval has come,
  and every `delivery.versionRangeInterval` only such a root's range ([a version range](delivery.md#a-version-range)).
- **Backoff for Kubernetes roots:** 30 seconds, then 1, 2, 4 and 8 minutes, observing again before each try, so a fix
  pushed meanwhile ends it. Once the fifth retry fails too, error. The installation sets the schedule
  (`delivery.backoff.initial`, `delivery.backoff.retries`). A delivery that fails as it is queued, its commit's
  `/cobranch.yaml` not parsing or its roots not planning, puts the environment in error at once: no retry changes a
  commit.
- **No retry for a Terraform apply:** an apply or a destroy that fails may have changed part of the target, so a person
  reads the error first. The environment is in error at once. A root that fails earlier, at `init`, selecting its
  workspace or planning, changed nothing and backs off like a Kubernetes root.
- **A new commit resets the state to drift,** from error too, and triggers a reconcile with a fresh backoff.
- **Every apply is a delivery,** listed on the environment with its roots and reason, and what queued it (a push, a
  member, found drift or a retry); observations that find nothing are not listed, only their time.

## A commit's jobs come first

**A commit is delivered once its jobs succeeded**

![A commit is delivered once its jobs succeeded](delivery-reconciliation/jobs.svg)

The chain is commit, push, jobs, delivery, and a step that failed stops it. A commit the environment already holds is
not held again: a redelivery or found drift delivers what its jobs once let through.

- **Every job the commit ran gates its delivery,** whatever it does: a formatter, a scan, tests. The controller reads
  the newest run of each [job](jobs.md) at the commit before it plans anything, so a job that was run again counts by
  its last run.
- **While one has yet to end, the delivery stays queued,** with the reason `waits for job <names>`, and is looked at
  again every ten seconds. A run that waits for a member to start it holds the delivery the same way.
- **Once one failed or was cancelled, the delivery fails,**
  `job <name> failed: a commit is delivered once its jobs succeeded` (`was cancelled` for a cancelled run), with nothing
  rendered, planned or applied. It backs off like any delivery that failed before its apply, so a job run again with
  success delivers on the next try; after the last try the environment is in error until Sync now.
- **A commit that ran no jobs is delivered at once,** as before.
- **A commit whose push is yet to be processed waits for it,** with the reason
  `waits for its commit's push to be processed`. A branch's head moves when its push is recorded, and the push worker
  queues the commit's runs, before its deliveries, when it processes the push: a redelivery or Sync now in between
  would otherwise find no job to wait for, and deliver a commit nothing had checked.
- **A commit the environment already holds is not held again:** a redelivery and found drift deliver the commit its jobs
  let through the first time. A teardown and a look for drift deliver no commit, and wait for nothing.
- **A tag's delivery waits for its push's jobs,** those whose `on.tag` it triggered, beside the commit's others. A second
  tag of the commit the environment of tags already holds waits for none, by the rule above ([tags](delivery.md#tags)).
- **Any kind of root:** the gate sits before the roots, so it holds Kubernetes and Terraform alike.

## Dry mode

**Dry mode: every root is observed, nothing is applied**

![Dry mode: every root is observed, nothing is applied](delivery-reconciliation/dry.svg)

A dry delivery changes nothing: no apply, no prune, no destroy. Removing dryRun from the environment makes its next
delivery apply.

- **`dryRun: true` on an environment** makes each of its deliveries observe and nothing more. It is read from `main` as
  a delivery is claimed and holds for that delivery, so every instance of the environment, one per branch it serves, is
  dry or not together.
- **A Terraform root only plans,** at the delivery's commit, in its workspace. Its ID token says `action: plan`, so a
  cloud can give a dry environment an identity that can't change anything.
- **A Kubernetes root renders, and its render is compared with the cluster,** by the dry run of the apply that drift
  detection already uses. Nothing is applied or pruned, and no namespace is made.
- **The delivery succeeds saying what would change:**
  `dry run: Terraform root cloud would change; Deployment/web differs`. The environment is then in drift at that commit,
  or in sync when nothing would change. Nothing is queued to apply the difference.
- **The timers still look,** in sync and in drift alike. Drift a look finds queues one more dry delivery, which lists
  it, as the environment leaves sync; while it stays in drift, later looks queue nothing. Once a look at its Terraform
  roots plans no changes, a look at its images finds every tag in place and its cluster matches its render, the environment is in sync again.
- **A teardown destroys nothing,** since the environment applied nothing: deleting its branch removes the environment
  and leaves its target as it was.
- **The Console says a delivery was dry.** A dry environment reads Dry run beside its state, and a dry delivery reads
  "dry run", with what would change, where another reads "delivered". The delivery's page lists its roots and shows each
  root's log, which holds Terraform's plan, under the root's card, which lists what the plan, or the look at a bucket
  or a registry, found to change.
- **Removing `dryRun`** is a commit to `main`, whose delivery applies as any other does. Jobs gate a dry delivery like
  any other.

## Kubernetes roots

**Kubernetes drift: what a forced apply would change, asked of the cluster**

![Kubernetes drift: what a forced apply would change, asked of the cluster](delivery-reconciliation/k8sdiff.svg)

Fields another manager owns, such as an autoscaler’s replicas, are not differences: a forced apply would not touch
fields the render doesn’t set.

- **Kustomize and plain manifests,** rendered in the sandboxed pod as today
  ([render](delivery.md#roots-and-rendering)). A Helm root is a Helm release, which Helm installs and upgrades in its
  pod, and which the controller observes by its revision, status, the digests of its chart and values and a dry run of
  its manifest ([Helm releases](delivery.md#helm-releases)).
- **Observing renders again** at the environment's commit and dry-runs each object as a forced server-side apply, field
  manager `cobranch`. A difference in a field the render sets, an object missing, or an object the inventory holds that
  the render dropped, is drift.
- **Applying is today's** ([apply](delivery.md#applying)): checks first, SSA, inventory, prune, CRDs never deleted.
  Every Kubernetes root of an environment goes to its one namespace, on its one cluster.

## Terraform roots

**Terraform: a plan with changes is drift; drift applies**

![Terraform: a plan with changes is drift; drift applies](delivery-reconciliation/tf.svg)

The delivery’s log shows the plan, then the apply.

A Terraform root runs where [the graph](#roots-as-a-graph) places it, before or after roots of either kind.

**One delivery engine, a driver per kind of target; Terraform’s runs in a pod**

![One delivery engine, a driver per kind of target; Terraform’s runs in a pod](delivery-reconciliation/model.svg)

The controller never runs a provider: providers are plugins the repository downloads, so they are code, like a chart’s
templates. Cobranch ships neither Terraform nor OpenTofu, parses no HCL and stores no state.

- **Plan and apply run in a pod** in the organization's [job namespace](jobs.md#job-namespaces), the root's own: its
  container `terraform` runs `options.terraform.image`, an init container copies `cobranch` in (`cobranch install`), and
  `cobranch terraform` drives the command: `init`, `workspace select -or-create`, `plan -out`, `show -json`, `apply -json`
  of that plan, and `output -json` ([how an apply ended](#how-an-apply-ended)). The image must hold the command and a shell-less binary is enough. The installation bounds the container:
  an hour (`delivery.terraform.timeout`) and its memory (`delivery.terraform.resources`). Providers are code the
  repository downloads, so they never run in the controller. Cobranch ships neither Terraform nor OpenTofu, parses no
  HCL and keeps no state: the root's own backend does.
- **`vars`** become `-var` arguments, with variables expanded; **`env`** sets the root's environment, a literal or a
  secret the environment's principal reads. A root's process sees only its own.
- **The apply applies the saved plan,** the one shown: no second plan runs between.
- **The pod reports a summary, never the plan,** with the delivery's own token, as each root is planned, starts to apply
  and ends (`POST …/deliveries/{number}/terraform-roots`; `GET` lists them for whoever reads the delivery): each
  resource's address, its actions and the names of the attributes that change, at most 500 resources of 50 attributes,
  then how the apply ended for each, and the root's outputs. `terraform show -json` prints sensitive values in plain
  text, so the plan stays in the pod.
- **The delivery's log shows the plan and the apply,** per root: what the commit would change in its environment, then
  what it changed. Values of `env` that come from secrets are masked in it.
- **Observing is a delivery that only plans,** every `options.terraform.driftInterval`: a root whose plan holds changes
  puts the environment in drift, and the delivery the schedule queues next, listed as found drift, plans again and
  applies. A look applies nothing.
- **The same look holds an environment's published images to their digests,** every `options.image.driftInterval`, and
  copies again where a tag lacks its image ([image delivery](image-delivery.md#drift)): an image root's look repairs in
  the pod that looks, where a Terraform root's waits for the delivery that follows.
- **And the objects it published to their files,** every `options.bucket.driftInterval`, writing again what is missing
  or changed and deleting what has no file, where the root deletes, each root in the bucket its delivery recorded
  ([bucket delivery](bucket-delivery.md#drift)).
- **A delivery whose pod runs Terraform roots is never cancelled:** a newer push queues its own delivery, which waits
  until the running one ends, since stopping a pod could stop an apply midway.
- **An environment of a file that declares no Kubernetes root** needs no namespace and no cluster. While the file declares one, every environment has both, [whichever deliver it](#a-root-for-some-environments).
- **Destroying** runs in a pod too, one per root, at the last commit whose roots began to apply (a commit that failed
  before any did left nothing of its own to destroy), when the root's turn in the teardown comes: `destroy`, then
  `workspace delete`, never of `default`. A destroy that fails once a root began puts the environment in error, and
  nothing tears it down again until a member redelivers it.

**A push to an applying branch: plan, then apply exactly that plan**

![A push to an applying branch: plan, then apply exactly that plan](delivery-reconciliation/deliver.svg)

The plan applied is the plan uploaded and shown, never a second, fresher one. Each root runs in a pod of its own, once
the roots it depends on succeeded.

### How an apply ended

A Terraform root's card lists each resource its plan touches with how the apply ended for it, and the root's outputs,
so that a failed apply says what it changed before it stopped without anyone reading its log.

```mermaid
flowchart LR
  A["apply -json<br/>of the saved plan"] -->|each event's message| L[The pod's log]
  A -->|"apply_complete, apply_errored,<br/>an error's address"| R["Each resource: applied,<br/>failed with Terraform's error,<br/>or unreached"]
  O["output -json, after an apply that succeeded<br/>or a plan with no changes"] -->|"names, and values<br/>of those not sensitive"| P[The root's last report]
  R --> P
  P --> S["delivery_terraform_roots<br/>resources, outputs"] --> API["GET …/terraform-roots<br/>REST, MCP"]
```

| Result | When |
| --- | --- |
| `applied` | Every action the plan does to it completed; all did when the apply succeeded |
| `failed` | Terraform reported an error for it, kept with it (its summary and detail, at most 4096 bytes), or the apply stopped between its actions, a replacement deleted and not yet created again |
| `unreached` | The apply failed before it got to it |

- **The log stays one a person reads:** the pod writes each event's message to it, as a plain apply would print it.
- **A failed root's last report keeps its plan and those results;** before, it said only that the root failed.
- **Outputs are read once the root holds what its commit says,** after an apply that succeeded or a plan with no
  changes, into the report and never the log. At most 100, each value as text (a string as it is, anything else as
  JSON), cut at 4096 bytes. A read that fails reports none and says why in the log: the apply stands.
- **A sensitive output's value never leaves the pod:** the report names it alone, and the service refuses a report that
  carries one's value (`outputs.invalid`). Terraform refuses an output that holds a sensitive value without being
  marked so, so a value shown is one the root's author published. Visitors read no Terraform root's report.
- **REST and MCP answer both;** GraphQL has never answered Terraform roots' reports.

### ID tokens

A delivery's Terraform roots reach a cloud as a job's run does, with no stored key: they ask Cobranch for a short-lived
[ID token](run-id-tokens.md) that says what the delivery is, and the cloud, told to trust the organization's issuer,
trades it for its own credentials.

- **The same issuer, keys and shape** as a run's token: a `GET` with the delivery's own token, an audience, ten minutes,
  60 an hour, each an event, `delivery.id_token_issued`, by the environment's principal. The Terraform container has
  `COBRANCH_ID_TOKEN_URL` and `COBRANCH_TOKEN`, as a run's containers do, so a cloud's credential file that names the
  URL refreshes by itself through a long apply.
- **Only while the delivery runs Terraform roots, image roots or bucket roots:** any other caller, a delivery that ended, or one with
  none of them, is answered 404. An image root's pod asks for one to sign in to a registry that takes it in a password's
  place ([image delivery](image-delivery.md#id-tokens)), and a bucket root's to sign in to its bucket
  ([bucket delivery](bucket-delivery.md#id-tokens)).
- **The claims say the environment, not a job:**

| Claim | Holds | Example |
| --- | --- | --- |
| `sub` | The repository's ID, the ref and the environment | `repo:0193b7…:ref:refs/heads/main:environment:production` |
| `environment`, `environment_id` | The environment's name in `/cobranch.yaml` and its ID | `production`, `0193e2…` |
| `workspace` | The Terraform workspace the roots run in; empty in a delivery that runs no Terraform root, only [image roots](image-delivery.md#id-tokens) or [bucket roots](bucket-delivery.md#id-tokens) | `default` |
| `action` | `plan` for a look for drift and for a delivery in [dry mode](#dry-mode), `apply` for any other delivery of a commit, `destroy` for a teardown | `apply` |
| `ref`, `ref_type`, `sha` | The environment's branch, `branch`, or in a [tag's delivery](delivery.md#tags) its tag, `tag`, and the commit whose roots run | `refs/heads/main`, `branch`, `4f2a…` |
| `delivery_id`, `delivery_number` | The delivery | `0193d4…`, `42` |
| `iss`, `aud`, `iat`, `nbf`, `exp`, `jti`, `org_id`, `org`, `repo_id`, `repo` | As a run's token | |

- **Hold a cloud identity to what may use it:** one that may change production is granted where `ref` is
  `refs/heads/main`, and one that only reads where `action` is `plan`. Which identities exist and what each may do is
  the author's to arrange in the cloud.
- **The token is issued to the delivery, so every root of its pod can ask for it.** Roots that must not share an
  identity belong to different environments.

### Workspaces

**Each environment has its own Terraform workspace**

![Each environment has its own Terraform workspace](delivery-reconciliation/workspaces.svg)

An environment on main, and one of tags, uses workspace `default`; any other uses its branch’s slug.

- **Every environment has its own Terraform workspace.** Cobranch selects it before each plan: `default` for an
  environment on `main` and for an [environment of tags](delivery.md#tags), the branch's slug for any other.
- **A preview's roots build their own copies** of what they declare, in their own state, so a feature branch can't touch
  production. Which roots an environment lists, and how each root's resources stay apart between environments
  (`${environment}`, `${branch.slug}` and the workspace are there for it), is the author's to arrange: Cobranch knows
  nothing of what a root holds.
- **A backend without workspaces** fails the root with the command's own error.
- **Another branch whose slug is `default`** (`Default`, `default!`) would share `main`'s workspace, so the delivery of
  its Terraform roots fails, saying to rename the branch.

### Credentials

- **Clouds through an ID token** ([above](#id-tokens)): Cobranch stores no cloud key. Anything else a root needs reaches
  it through its `env`, a literal or a secret.

## Security and failure modes

| What could go wrong | What holds it |
| --- | --- |
| A branch changes production | Environments come from `main`; a branch's instance uses its own workspace; its tokens say its ref, which a cloud's conditions refuse for production's identity |
| Drift undoes a fix made by hand | Drift applies; what it changed is listed on the environment and in Activity, and Pause stops it |
| A failed Terraform apply is retried into worse | It never retries: error until a person presses Sync now |
| A Kubernetes root that never heals loops for ever | Five retries with backoff, then error |
| A branch's resources outlive it | Deleting the branch destroys its environment, Terraform roots included; a destroy that fails leaves the environment in error, naming what remains |
| Sensitive values leak through Cobranch | The full plan never leaves the pod; visitors read no reasons or summaries, as today |
| A provider runs in the controller | Never: the controller only starts pods and records what they upload |
| Two controllers step one delivery, each starting the same roots | A step keeps its lease while it works and stops once another controller holds the delivery; a root is marked running once, before its pod starts; a root's pod is never removed to start it again |
| Terraform's licence | Cobranch ships no Terraform. A hosted installation running tenants' Terraform may be a "competitive offering" under HashiCorp's BSL; OpenTofu (MPL) has no such term |

## Slices

A Linear project, one issue per slice, each shippable alone; Console changes go to Figma first.

| Slice | What it delivers |
| --- | --- |
| 1 · Environments and the state machine | The new file shape (`options`, named roots, `environments`) with today's `targets` still read; states sync, drift, error, paused; the reconcile loop with backoff and error; Sync now; Kubernetes observing by dry-run; `driftInterval`; the Console's states and controls |
| 2 · Terraform roots | The driver; the pod; workspaces; destroy on branch deletion; `vars`, `env`; plan summaries |
| 3 · ID tokens for deliveries | Tokens with `environment`, `workspace` and `action` for a delivery's Terraform roots ([above](#id-tokens)); its image roots ask for them too, since [image delivery](image-delivery.md#id-tokens) |
| 4 · Roots as a graph | `dependsOn` across kinds; roots in any order; independent roots in parallel, a pod per root; a failure stops only its dependents; destroy in reverse |
| 5 · A commit's jobs come first | A delivery of a commit waits for the commit's jobs and fails when one failed or was cancelled ([above](#a-commits-jobs-come-first)) |
| 6 · Dry mode | An environment with `dryRun: true` observes its roots and applies nothing ([above](#dry-mode)) |

## Decided

| Question | The owner's answer |
| --- | --- |
| Helm | Kept, as a fourth kind of root; since [ENG-428](https://linear.app/arikkfir/issue/ENG-428) a real Helm release, installed by Helm ([Helm releases](delivery.md#helm-releases)) |
| A new commit while in error | It resets the environment to drift and triggers a reconcile |
| Deleting a branch | Destroys its environment: its roots in the reverse of the order they deliver in, a Kubernetes root's objects deleted and a Terraform root destroyed with its workspace, the namespace with the last Kubernetes root. `main`'s environments are never destroyed; destroying one on a member's confirmation comes later |
| A workspace per environment | Yes: `default` on `main` and for an environment of tags, the branch's slug otherwise |
| Plan-only environments | Per environment: one with `dryRun: true` observes and applies nothing; any other applies, and its delivery's log shows the plan and the apply |
| Dry mode | A setting on the environment, `dryRun`, so each environment observes or applies by itself |
| A root for some environments | The root names them, `environments: [production]`; every environment without the key. Rejected: an environment that names no bucket or registry skipping the roots of that kind, where a forgotten bucket would succeed having published nothing; and an environment naming its roots, since roots are the branch's and environments `main`'s, so a root added on a branch would be delivered nowhere until `main` listed it |
| Jobs and delivery | Per commit, all jobs must run and succeed before any delivery is applied: commit, push, jobs, delivery, and a failed step stops the chain |

## Open questions

1. **Is a Helm root templated or installed?** Settled: installed, as a real Helm release
   ([ENG-428](https://linear.app/arikkfir/issue/ENG-428)). Helm runs in the root's sandboxed pod and reaches the cluster
   only through the controller's route; drift still catches a hand edit, by a dry run of the release's manifest against
   the live objects, beside its revision, status, chart and values ([Helm releases](delivery.md#helm-releases)).

Cobranch is a Kfirs project, created by Arik Kfir.

# Cobranch delivery reconciliation

> **Snapshot.** This design lives in its [delivery reconciliation
> page](https://claude.ai/artifact/GJCGxU3sktnyPQPzAiUGdA), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-12-08, and synced again once Cobranch's shape settles.

**Status**: Agreed 2026-12-08 · v4 · Reworks [delivery](delivery.md#applying) · Uses [run ID tokens](run-id-tokens.md) ·
Three slices

An environment names the branches it serves and an ordered list of roots of any kind: Terraform, Kustomize or plain
manifests. It is always in one of four states, sync, drift, error or paused: the controller keeps observing it, applies
a drift, retries with backoff and gives up in error, and a member can Sync now or Pause. Terraform runs in a sandboxed
pod through an optional adapter, in a workspace per environment.

## What changes

The rules for the delivery module, against what cobranch `main` (`9bdf47f`) did before them:

**Delivery today: a push applies; the timer re-applies without comparing**

![Delivery today: a push applies; the timer re-applies without comparing](delivery-reconciliation/today.svg)

The timer is there; the comparison is not. This design adds the comparison to both kinds of target, and a state machine
around it.

| | Before | This design |
| --- | --- | --- |
| Shape | Targets (a cluster and namespace per branch pattern) and roots | **Environments** (branch patterns and an ordered list of named roots of any kind), **roots** by kind, **options** per kind |
| States | Synced or Out of sync (was the branch head delivered), Paused beside it, health apart | **sync, drift, error, paused**; health stays beside them for Kubernetes |
| Reconciling | A push applies; every 10 minutes a resync re-applies the last render without comparing | **Observe, compare, apply** on every push, timer and Sync now |
| Drift | Never seen: hand edits are put back silently | **A difference is drift**, shown with what differs, then applied |
| Failures | A failed delivery fails; the next resync tries again, for ever | **Exponential backoff**, then **error**, which gives up until Sync now |
| Controls | Redeliver, Pause, Resume, Start | **Sync now** (Redeliver renamed, also leaves error), **Pause**, Resume, Start |
| Kubernetes | Helm, Kustomize, plain manifests | The same three, each observed by dry-run |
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
      github:
        path: infra/github
    kustomize:
      crds:
        path: deploy/manifests/crds
      app:
        path: deploy/overlays/${environment}
    manifests:                               # plain: every .yaml, .yml and .json under path
      extra:
        path: deploy/extra
  environments:                              # from main only
    production:
      branches: [main]
      roots: [github, cloud, crds, app]      # in this order
      kubernetes:
        namespace: acme-api
    preview:
      branches: ["feature/**"]
      roots: [github, cloud, crds, app, extra]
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
  gets each.
- **`roots: [...]`** is the environment's order, across kinds, and the only roots it runs.
- **`kubernetes.namespace`** is required for an environment that lists a Kubernetes root.
- **Variables** are today's, plus `${environment}`: `${branch}`, `${branch.slug}`, `${commit}`, `${namespace}`,
  `${repository}`, `${organization}`.
- **Today's `targets`** are read as environments for a while, each with its roots in file order; the file's check names
  the new shape.

**An environment runs one ordered list of roots, of any kind**

![An environment runs one ordered list of roots, of any kind](delivery-reconciliation/order.svg)

The order is the list’s, across kinds: the cloud exists before the cluster’s objects need it, and CRDs land before what
uses them.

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
- **Deleting the branch destroys the environment,** paused or not: Kubernetes roots as today's teardown, Terraform roots
  by `destroy` in reverse order, then their workspace. `main`'s are never destroyed.
- **Health is not a state.** A Kubernetes root can be Progressing or Degraded while the environment is in sync, read by
  kstatus as today.
- **One at a time per environment,** as today: a push supersedes a queued or observing delivery, never an applying one.

## The reconcile loop

**The reconcile loop: observe, compare, apply, back off**

![The reconcile loop: observe, compare, apply, back off](delivery-reconciliation/loop.svg)

A Terraform apply that fails may have changed part of the target, so it never retries by itself: a person reads the
error and presses Sync now. A Kubernetes apply is idempotent, so it retries, and so does a Terraform root that fails
before its apply starts, which changed nothing.

- **Three triggers:** a push to the branch (or into `main`, for environments), each kind's `driftInterval`, and Sync
  now. An environment observes all its roots on a push or Sync now; on a timer, only the roots whose kind's interval has
  come.
- **Backoff for Kubernetes roots:** 30 seconds, then 1, 2, 4 and 8 minutes, observing again before each try, so a fix
  pushed meanwhile ends it. Once the fifth retry fails too, error. The installation sets the schedule
  (`delivery.backoff.initial`, `delivery.backoff.retries`). A delivery that fails as it is queued, its commit's
  `/cobranch.yaml` not parsing or its roots not planning, puts the environment in error at once: no retry changes a
  commit.
- **No retry for a Terraform apply:** an apply or a destroy that fails may have changed part of the target, so a
  person reads the error first. The environment is in error at once. A root that fails earlier, at `init`, selecting
  its workspace or planning, changed nothing and backs off like a Kubernetes root.
- **A new commit resets the state to drift,** from error too, and triggers a reconcile with a fresh backoff.
- **Every apply is a delivery,** listed on the environment with its roots and reason, and what queued it (a push, a
  member, found drift or a retry); observations that find nothing are not listed, only their time.

## Kubernetes roots

**Kubernetes drift: what a forced apply would change, asked of the cluster**

![Kubernetes drift: what a forced apply would change, asked of the cluster](delivery-reconciliation/k8sdiff.svg)

Fields another manager owns, such as an autoscaler’s replicas, are not differences: a forced apply would not touch
fields the render doesn’t set.

- **Kustomize, Helm and plain manifests,** rendered in the sandboxed pod as today
  ([render](delivery.md#roots-and-rendering)).
- **Observing renders again** at the environment's commit and dry-runs each object as a forced server-side apply, field
  manager `cobranch`. A difference in a field the render sets, an object missing, or an object the inventory holds that
  the render dropped, is drift.
- **Applying is today's** ([apply](delivery.md#applying)): checks first, SSA, inventory, prune, CRDs never deleted.
  Every Kubernetes root of an environment goes to its one namespace, on its one cluster.

## Terraform roots

**Terraform: a plan with changes is drift; drift applies**

![Terraform: a plan with changes is drift; drift applies](delivery-reconciliation/tf.svg)

The delivery’s log shows the plan, then the apply.

As built, an environment lists its Terraform roots before its Kubernetes roots, and `/cobranch.yaml` with a Terraform root after a Kubernetes one fails its delivery, saying so. Roots of both kinds in any order, by what each depends on, come next ([ENG-359](https://linear.app/arikkfir/issue/ENG-359)).

### A pod per root

The controller owns the order, and each root runs in a pod of its own. Claiming a delivery plans its roots, each with the roots it depends on: today each depends on the one listed before it. The controller then steps the delivery every few seconds, under a lease, until every root has ended.

```mermaid
flowchart LR
  claim[Claim: plan the roots] --> step{Each pass}
  step -->|dependencies succeeded| start[Start the root's pod]
  step -->|Terraform pod ended| done[Root succeeded or failed]
  step -->|Kubernetes render uploaded| apply[Apply that root, add its objects to the inventory]
  step -->|a dependency failed| skip[Skip the root]
  start --> step
  done --> step
  apply --> step
  skip --> step
  step -->|every root succeeded| whole[Join the renders: prune, health, revision]
  step -->|a root failed| fail[Delivery fails, naming each failed and skipped root]
```

- **A Terraform root's pod** runs that one root and ends; its outcome is the root's.
- **A Kubernetes root's pod** renders that one root for what the cluster serves at that moment, so a root sees the kinds an earlier root installed, and uploads its render (`POST …/deliveries/{number}/manifests?root=<name>`). The controller applies it at once.
- **A root whose dependency failed is skipped,** and the delivery fails once every root has ended, naming the roots that failed, each with its reason, and those that didn't run.
- **When every root succeeded,** the roots' renders, joined in order, become the delivery's render, and the delivery applies as a whole as before: that is where objects the render dropped are pruned, and where the environment takes its revision and health.
- **A root the namespace's quota has no room for** stays waiting and is tried again on the next pass.
- **A target that lists no roots** (`delivery.targets`) has one root, which renders every root the commit declares, as before.
- **Each pod has a token of its own,** and its logs are kept under the root.

Rejected: one pod whose containers wait for each other through a board the controller keeps, which needs a second protocol inside the pod; and rendering every Kubernetes root before applying any, since a root then can't see the kinds or the cluster an earlier root made.

**One delivery engine, a driver per kind of target; Terraform’s runs in a pod**

![One delivery engine, a driver per kind of target; Terraform’s runs in a pod](delivery-reconciliation/model.svg)

The controller never runs a provider: providers are plugins the repository downloads, so they are code, like a chart’s
templates. Cobranch ships neither Terraform nor OpenTofu, parses no HCL and stores no state.

- **Plan and apply run in a pod** in the organization's [job namespace](jobs.md#job-namespaces), the root's own:
  its container `terraform` runs `options.terraform.image`, an init container copies `cobranch` in (`cobranch
  install`), and `cobranch terraform` drives the command: `init`, `workspace select -or-create`, `plan
  -out`, `show -json`, `apply` of that plan. The image must hold the command and a shell-less binary is enough. The
  installation bounds the container: an hour (`delivery.terraform.timeout`) and its memory
  (`delivery.terraform.resources`).
  Providers are code the repository downloads, so they never run in the controller. Cobranch ships neither Terraform nor
  OpenTofu, parses no HCL and keeps no state: the root's own backend does.
- **`vars`** become `-var` arguments, with variables expanded; **`env`** sets the root's environment, a literal or a
  secret the environment's principal reads. A root's process sees only its own.
- **The apply applies the saved plan,** the one shown: no second plan runs between.
- **The pod reports a summary, never the plan,** with the delivery's own token, as each root is planned, starts to
  apply and ends (`POST …/deliveries/{number}/terraform-roots`; `GET` lists them for whoever reads the delivery): each
  resource's address, its actions and the names of the attributes that change, at most 500 resources of 50 attributes. `terraform show -json` prints sensitive values in plain text, so the plan stays in the pod.
- **The delivery's log shows the plan and the apply,** per root: what the commit would change in its environment, then
  what it changed. Values of `env` that come from secrets are masked in it.
- **Observing is a delivery that only plans,** every `options.terraform.driftInterval`: a root whose plan holds
  changes puts the environment in drift, and the delivery the schedule queues next, listed as found drift, plans again
  and applies. A look applies nothing.
- **A delivery whose pod runs Terraform roots is never cancelled:** a newer push queues its own delivery, which waits
  until the running one ends, since stopping a pod could stop an apply midway.
- **An environment of Terraform roots alone** needs no namespace and no cluster.
- **Destroying** runs in a pod too, at the last commit whose roots began to apply (a commit that failed before any
  did left nothing of its own to destroy), after the environment's Kubernetes objects are
  gone: `destroy` for each root in reverse order, then `workspace delete`, never of `default`. A destroy that fails
  once a root began puts the environment in error, and nothing tears it down again until a member redelivers it.

**A push to an applying branch: plan, then apply exactly that plan**

![A push to an applying branch: plan, then apply exactly that plan](delivery-reconciliation/deliver.svg)

The plan applied is the plan shown, never a second, fresher one. Kubernetes roots in the same list run after the
Terraform ones.

### ID tokens

A delivery's Terraform roots reach a cloud as a job's run does, with no stored key: they ask Cobranch for a
short-lived [ID token](run-id-tokens.md) that says what the delivery is, and the cloud, told to trust the organization's
issuer, trades it for its own credentials.

- **The same issuer, keys and shape** as a run's token: a `GET` with the delivery's own token, an audience, ten
  minutes, 60 an hour, each an event, `delivery.id_token_issued`, by the environment's principal. The Terraform
  container has `COBRANCH_ID_TOKEN_URL` and `COBRANCH_TOKEN`, as a run's containers do, so a cloud's credential file
  that names the URL refreshes by itself through a long apply.
- **Only while the delivery runs Terraform roots:** any other caller, a delivery that ended, or one without Terraform
  roots, is answered 404.
- **The claims say the environment, not a job:**

| Claim | Holds | Example |
| --- | --- | --- |
| `sub` | The repository's ID, the ref and the environment | `repo:0193b7…:ref:refs/heads/main:environment:production` |
| `environment`, `environment_id` | The environment's name in `/cobranch.yaml` and its ID | `production`, `0193e2…` |
| `workspace` | The Terraform workspace the roots run in | `default` |
| `action` | `plan` for a look for drift, `apply` for a delivery of a commit, `destroy` for a teardown | `apply` |
| `ref`, `ref_type`, `sha` | The environment's branch, `branch`, and the commit whose roots run | `refs/heads/main`, `branch`, `4f2a…` |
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

An environment on main uses workspace `default`; any other uses its branch’s slug.

- **Every environment has its own Terraform workspace.** Cobranch selects it before each plan: `default` for an
  environment on `main`, the branch's slug for any other.
- **A preview's roots build their own copies** of what they declare, in their own state, so a feature branch can't touch
  production. Which roots an environment lists, and how each root's resources stay apart between environments
  (`${environment}`, `${branch.slug}` and the workspace are there for it), is the author's to arrange: Cobranch knows
  nothing of what a root holds.
- **A backend without workspaces** fails the root with the command's own error.
- **Another branch whose slug is `default`** (`Default`, `default!`) would share `main`'s workspace, so the delivery of
  its Terraform roots fails, saying to rename the branch.

### Credentials

- **Clouds through an ID token** ([above](#id-tokens)): Cobranch stores no cloud key. Anything else a root needs
  reaches it through its `env`, a literal or a secret.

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
| Terraform's licence | Cobranch ships no Terraform. A hosted installation running tenants' Terraform may be a "competitive offering" under HashiCorp's BSL; OpenTofu (MPL) has no such term |

## Slices

A Linear project, one issue per slice, each shippable alone; Console changes go to Figma first.

| Slice | What it delivers |
| --- | --- |
| 1 · Environments and the state machine | The new file shape (`options`, named roots, `environments` with ordered roots) with today's `targets` still read; states sync, drift, error, paused; the reconcile loop with backoff and error; Sync now; Kubernetes observing by dry-run; `driftInterval`; the Console's states and controls |
| 2 · Terraform roots | The driver; the pod; workspaces; destroy on branch deletion; `vars`, `env`; plan summaries; Terraform roots before Kubernetes roots |
| 3 · ID tokens for deliveries | Tokens with `environment`, `workspace` and `action` for a delivery's Terraform roots ([above](#id-tokens)) |

## Decided

| Question | The owner's answer |
| --- | --- |
| Helm | Kept, as a fourth kind of root |
| A new commit while in error | It resets the environment to drift and triggers a reconcile |
| Deleting a branch | Destroys its environment: its Kubernetes objects and namespace, and its Terraform roots (`destroy`, in reverse order, then the workspace). `main`'s environments are never destroyed; destroying one on a member's confirmation comes later |
| A workspace per environment | Yes: `default` on `main`, the branch's slug otherwise |
| Plan-only environments | None: every environment applies, and its delivery's log shows the plan and the apply |

## Open questions

1. **Is a Helm root templated or installed?** Recommended: templated, as today. The chart renders to YAML in the
   sandboxed pod and goes through the same dry-run and apply as Kustomize, so drift means a rendered object differs from
   the live one, which also catches a hand edit in the cluster. Installing would compare only values and chart version,
   miss hand edits, keep release state in the cluster, and run chart hooks (repository code) with the cluster's
   credentials.

Cobranch is a Kfirs project, created by Arik Kfir.

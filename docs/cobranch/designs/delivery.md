# Cobranch delivery

> **Snapshot.** This design lives in its [delivery page](https://claude.ai/artifact/Hhr4cGRUk6JtUDWRAUgWXd), linked with
> Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-02, and synced again once
> Cobranch's shape settles.

**Status**: Proposed 2026-11-02 · [ENG-218](https://linear.app/arikkfir/issue/ENG-218) · Builds the [product’s
delivery](product.md#delivery) on [jobs](jobs.md) · A task of the controller · Built by
[ENG-218](https://linear.app/arikkfir/issue/ENG-218), in five pull requests, the first
[cobranch#45](https://github.com/arikkfir-org/cobranch/pull/45)

Cobranch delivers what a repository declares, like Argo CD but built in: `main`’s `/cobranch.yaml` maps branch patterns
to targets, each a cluster and a namespace; every push to a matching branch renders the branch’s GitOps roots in a
sandboxed pod and applies them to its environment; the Console shows each environment’s revision and health; and
deleting the branch deletes what it created.

## Scope

How Cobranch delivers a repository's branches ([ENG-218](https://linear.app/arikkfir/issue/ENG-218)): the GitOps roots
and targets declared in `/cobranch.yaml`, an environment per target and branch, rendering, applying, pruning and tearing
down, the clusters Cobranch reaches, and each environment's revision and health. The [product
design](product.md#delivery) fixed an Argo CD-like controller built in, an environment per branch, and target clusters
by branch pattern; the [architecture](architecture.md#events-and-background-work) fixed that every reaction is queued
with its change and run by the controller. Delivery runs in the controller [jobs](jobs.md) introduce, from the same
branch events, in the same job namespaces, and with the same secrets.

**This slice delivers every matching branch end to end; promotion, waves and cloud identities come later**

![This slice delivers every matching branch end to end; promotion, waves and cloud identities come later](delivery/scope.svg)

Delivery runs in [ENG-214](https://linear.app/arikkfir/issue/ENG-214)’s controller and job namespaces, from the push
worker’s transaction, beside jobs.

Choices beyond the agreed designs are under [Decisions](#decisions), and four questions for the owner under [Open
questions](#open-questions).

## `/cobranch.yaml`

Delivery lives under `delivery`, beside `repository`, `branches` and `jobs`. Its two keys are read in different places:
`targets` only from `main`, `roots` from the branch being delivered.

```yaml
# /cobranch.yaml
delivery:
  targets:                                    # read from main only
    production:
      branches: [main]
      clusterSecretID: 0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90   # a secret holding a kubeconfig
      namespace: acme-api
    staging:
      branches: [main]
      clusterSecretID: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63
      namespace: acme-api-staging
      namespaceLabels:                        # on the namespace Cobranch makes there
        pod-security.kubernetes.io/enforce: restricted
    preview:
      branches: ["feature/**", "fix/**"]      # no clusterSecretID: this installation's own
      namespace: acme-api-${branch.slug}
      url: https://${branch.slug}.preview.example.com   # where its environments answer
  roots:                                      # read from the delivered branch's tip
    - path: deploy/chart
      helm:
        release: api                          # the directory's name by default
        valuesFiles: [values.yaml, values-${target}.yaml]
        values:
          image:
            tag: ${commit}
    - path: deploy/overlays/${target}
      kustomize: {}
    - path: deploy/extra                      # plain manifests: every .yaml, .yml and .json under it
      targets: [preview]                      # only these targets; every target by default
      substitute: true                        # ${…} in its files too
      adopt: true                             # takes objects that exist and are no environment's
```

**Where a branch may deliver comes from main; what it delivers comes from the branch**

![Where a branch may deliver comes from main; what it delivers comes from the branch](delivery/where-read.svg)

The Git server records each tip’s parsed file in the push’s transaction
([ENG-214](https://linear.app/arikkfir/issue/ENG-214)); delivery reads the recorded copy, never Git.

- **One target per name,** the map's key: 1 to 40 lowercase letters, digits and `-`, starting with a letter, since it
  becomes part of the target's principal, its annotation and often a namespace.
- **`branches`** takes the patterns jobs' `branches` take: `*` within a segment, `**` across them, and `!` in front of
  one to exclude what it matches, so `["**", "!main"]` takes every branch but `main` ([Triggers](jobs.md#triggers)). A
  branch may match several targets, and gets an environment in each.
- **`clusterSecretID`** is a secret's ID, the secret holding a kubeconfig with one context ([Other clusters](#other-clusters)).
  Without it, the target is this installation's own cluster, which takes only the repositories its operator listed
  ([This installation's cluster](#this-installations-cluster)).
- **`namespace`** is optional, and renders to a DNS label: the namespace an object takes when it names none, which
  Cobranch owns ([This installation's cluster](#this-installations-cluster), [Other clusters](#other-clusters)).
  Without it, an environment's namespace is `<organization>-<repository>-<target>-<branch slug>`, each lowercased with
  every run of characters other than letters and digits a `-`; a name past 63 characters is cut to end with `-` and 6
  characters of a hash of the whole name. A render may hold objects of other namespaces, and cluster-scoped ones,
  wherever the delivery's credentials may apply them.
- **`serviceAccount`** is optional, for this installation's own cluster alone: the ServiceAccount Cobranch makes in
  each of the target's environments' namespaces and delivers as, a DNS label without variables. Without it, the account
  is named after the repository, as `${branch.slug}` names a branch. A target with a `clusterSecretID` refuses it: it
  delivers as its kubeconfig's identity. It follows `main`'s file: a change binds each environment's new account.
- **`url`** is optional: where the target's environments answer, an `http` or `https` address, which the Console shows
  and opens. Cobranch routes nothing to it; the render's own ingress does. It takes the variables but the commit's, since
  an environment keeps one address, and follows `main`'s file: changing it there moves every environment's at once.
- **`namespaceLabels`** is optional: the labels Cobranch writes on a namespace it
  makes for one of the target's environments, beside its own, so the namespace meets that cluster's conventions (its Pod
  Security level, the labels its gateway or its policies select namespaces by). Keys and values are literal: they take no
  variables, and a `${…}` in one is refused. Keys under `cobranch.dev` and its subdomains, keys under exactly `kubernetes.io`
  or `k8s.io` (their subdomains, such as `pod-security.kubernetes.io`, are open), and `app.kubernetes.io/managed-by`, are
  refused: they say whose a namespace is. In this installation's cluster, the installation's Pod Security level wins
  over the target's. Cobranch writes them only on the namespaces it makes, so a change to the labels reaches only the
  namespaces made after it.
- **A root** is a directory of the commit: `helm` installs the chart there as a Helm release ([Helm
  releases](#helm-releases)), `kustomize` builds the kustomization there, and neither reads every manifest under it, in
  path order. `targets` limits a root to some targets.
- **Checked strictly,** as the rest of the file is: a push that brings a broken `delivery` into `main` is refused,
  naming the line; on any other branch the push is accepted, and its environments show the error and deliver nothing
  until it is fixed.

### Variables

Strings in `delivery` take `${…}`, except a target's `namespaceLabels`, whose keys and values are literal, and the keys
of a chart's inline `values`: only its values are expanded, so a key that holds `${…}`, or `$${…}`, is an error. A root that sets `substitute: true` takes them in its plain manifests, its
values files and its kustomization's output too, never in a chart's templates, which have Helm's own. `$${…}` writes a
literal `${…}`, and an unknown name, or one with no value, such as `${repository}` where `cobranch render` isn't told
it, is an error.

| Variable | Is | For `preview` of `feature/Login` at `3b7d0c4…` |
| --- | --- | --- |
| `${target}` | The target's name | `preview` |
| `${branch}` | The branch's name | `feature/Login` |
| `${branch.slug}` | The name lowercased, each run of other characters than letters and digits a `-`, trimmed, at most 40 characters; a longer one is cut to end, within the 40, with `-` and 6 characters of a hash of the name, so two long names that start alike stay apart | `feature-login` |
| `${commit}`, `${commit.short}` | The commit delivered, whole and its first 7 characters | `3b7d0c4…`, `3b7d0c4` |
| `${tag}` | The tag delivered, only in a delivery of an [environment of tags](#tags), which sets no `${branch}` or `${branch.slug}` | |
| `${namespace}` | The environment's namespace, rendered | `acme-api-feature-login` |
| `${repository}`, `${organization}` | Their slugs | `api`, `acme` |

## Targets and environments

**Agreed** (product): every branch becomes an environment, and `main` is one like any other. Here an **environment** is
a target and a live branch it matches.

**Every live branch a target matches gets an environment of its own**

![Every live branch a target matches gets an environment of its own](delivery/environments.svg)

`main` is one branch like any other: its environments are those its targets give it. A branch matching no target has
none.

- **Made with the push** that creates or moves a matching branch, or with the push into `main` that adds a target or
  widens its `branches`: the push worker's transaction makes the environment and queues its first delivery.
- **One namespace, one environment.** Two environments may not share a cluster and namespace: the second fails, naming
  the first. Two targets naming the same secret count as one cluster.
- **Its cluster and namespace are set when it is made,** and kept for its life, so `namespace` takes no `${commit}`,
  `${commit.short}` or `${namespace}`. A target whose `clusterSecretID` changes keeps delivering its environments where they
  are; to move them, rename the target, and `main`'s push tears the old environments down and makes new ones.
  One exception has nothing to move: an environment made while its target had Terraform roots alone took no
  namespace, and takes the cluster and namespace its target names with the first push after `main` adds a Kubernetes
  root, refused as a new environment's is when another holds that namespace.
  The other is an environment that leaves its kubeconfig for the installation's own cluster without moving: when
  `main` stops naming a `clusterSecretID` for its target and the operator listed its repository
  (`delivery.inCluster.repositories`), its next delivery of a commit forgets the secret, and it delivers as the account
  Cobranch makes for it from then on, in the namespace it has, which must be Cobranch's for it or be handed over
  ([This installation's cluster](#this-installations-cluster)). Dropping the secret says the kubeconfig reached this
  cluster: Cobranch can't check that, and moves no object. An environment whose namespace another holds in the installation's
  cluster fails that delivery, saying so, and stays; a repository the operator didn't list keeps its kubeconfig.
- **A merge queue's candidate gets the environments its branch would.** A target matches a candidate's hidden branch,
  such as `cobranch/queue/17`, by the queued branch's name. `${branch}` is the hidden branch's name, so the candidate's
  environment never takes its branch's namespace. It ends with the candidate ([merge queue](merge-queue.md#what-runs-on-a-candidate)).
- **`main` delivers a commit its candidate already delivered.** Every merge lands a candidate, once its jobs and its
  deliveries have ended, so the environments that match `main` deliver the commit the candidate's environment held
  ([landing or ejecting](merge-queue.md#landing-or-ejecting)).
- **Each target is a principal,** created on first use, kind `target`, owned by the repository, never signing in, as
  each job name is ([Who delivers](#who-delivers)).
- **Ends with its branch,** with its target, or when `main` stops matching the branch: its teardown deletes what it
  created, and the environment ends with it ([Teardown](#teardown)).

## Tags

**A pushed tag delivers its commit to the one environment of each target whose `tags` match it**
([ENG-556](https://linear.app/arikkfir/issue/ENG-556))

```mermaid
flowchart LR
  push([Push of tag v1.2.0]) --> match{"An environment of main's file<br/>whose tags match it?"}
  match -- no --> none([Nothing delivers])
  match -- yes --> reach{"reachableFrom main<br/>reaches its commit?"}
  reach -- no --> refused(["A failed delivery that says so;<br/>the environment keeps what it runs"])
  reach -- yes --> queued["release now runs v1.2.0:<br/>a delivery of its commit is queued"]
  queued --> jobs{"The commit's jobs,<br/>on.tag's among them, succeeded?"}
  jobs -- yes --> roots["Roots of the tagged commit's file,<br/>with ${tag} = v1.2.0"]
  jobs -- no --> failed([The delivery fails])
```

An environment of `/cobranch.yaml`'s `environments` ([reconciliation](delivery-reconciliation.md#cobranchyaml)) names
`tags` in the place of `branches`, so that a version is delivered by pushing its tag. Here `production` publishes each
commit of `main` as `${commit.short}`, and `release` publishes, under the tag's name, the image `production` published
for the tagged commit, without a rebuild ([image delivery](image-delivery.md#publishing-a-version)):

```yaml
# /cobranch.yaml
delivery:
  options:
    image:
      registry: registry.example.com/acme
  roots:
    image:
      api:
        source: ci.example.com/acme/api:${commit.short}
        repository: api
        tags: ["${commit.short}"]
        environments: [production]
      api-version:
        source: registry.example.com/acme/api:${commit.short}   # what production published
        repository: api
        tags: ["${tag}"]
        environments: [release]               # a root that uses ${tag} names its environments
  environments:
    production:
      branches: [main]
    release:
      tags: ["v*.*.*", "!v*-*"]               # a version without a suffix
      reachableFrom: main                     # only tags of commits on main
```

- **`tags`** takes the patterns a job's `on.tag.tags` takes: `*` within a segment, `**` across them, `?` for one
  character, and `!` in front of one to exclude what it matches. There are no character classes, so no pattern says
  "digits only": `v*.*.*` with `!v*-*` is the closest to a plain version. An environment names `branches` or `tags`,
  never both, and the file's check refuses one that names both, or neither, at its line.
- **`reachableFrom`** names one branch, beside `tags` only: a tag whose commit that branch doesn't reach gets a
  delivery that fails at once, saying `tag v1.2.0 names commit 3b7d0c4, which main doesn't reach: environment release
  delivers only tags of commits on main`, and nothing of it runs; the environment keeps what it runs, paused or not. Before a tag has
  reached the environment, none is made, and the target's annotation on the commit fails, saying the same. Without it,
  any tag that matches is delivered, wherever its commit is.
- **One environment, whatever tag.** A target that delivers tags has one environment, with no branch, as `production`
  is one for `main`; it is made with the first tag that reaches it, and its ID stays, so a grant by `environment_id`
  holds across versions. Each tag's delivery replaces what the one before delivered, as each push to a branch does,
  and the last push wins: `v1.0.1` pushed after `v2.0.0` is delivered, and no order of versions is guessed.
- **Queued with the push** that creates or moves a matching tag, in its transaction, as a branch's are, with the
  target's annotation on the commit; one by someone outside the organization waits for a member, as a branch's does.
  Tags that exist when `main` first names `tags` deliver nothing until they are pushed again.
- **What it reads:** the environment, its registries, buckets and credentials from `main`'s file, as for a branch; its
  roots from the file at the tagged commit. The environment keeps the tag, its commit and that file, so a Sync now, a
  retry and a look for drift deliver the tag it was last given.
- **A commit's jobs come first,** those the tag's push ran (`on.tag`) among them
  ([reconciliation](delivery-reconciliation.md#a-commits-jobs-come-first)). A second tag of a commit the environment
  already holds waits for none of them, as a redelivery doesn't.
- **`${tag}`** is the tag's name, set only in a tag's delivery, where `${branch}` and `${branch.slug}` are not. A root
  that uses `${tag}` lists, under its `environments`, only environments of tags, and one that uses `${branch}` lists
  none of them; the check refuses either otherwise, at its line. A namespace and a URL take no `${tag}`, since an
  environment keeps one of each, and those of an environment of tags take no `${branch}`. Without `namespace`, an
  environment of tags is `<organization>-<repository>-<target>`, and its Terraform roots run in workspace `default`, as
  `main`'s environments do.
- **A deleted tag changes nothing:** the environment keeps what it runs. Removing the environment from `main`'s file, or
  its `tags`, tears it down, as [a target `main` drops](#teardown) is.
- **The merge queue is untouched:** a tag moves no branch, and a candidate is no tag.
- **Its ID token says the tag:** `ref` is `refs/tags/v1.2.0` and `ref_type` `tag`, so a cloud can grant a version's
  delivery apart from `main`'s ([run ID tokens](../guides/run-id-tokens.md#from-a-delivery-of-a-tag)).
- **Events and APIs name it:** an environment of tags answers `tag` in `branch`'s place, on REST, GraphQL and MCP, and
  each of its deliveries names its tag; a delivery's event says `tag`, and its `environment` names no branch. The
  Console shows the tag where it shows a branch, and Claude Code's mod gives the session that pushed the tag a turn
  for its deliveries ([Claude Code](claude-code.md)).

## Roots and rendering

**A push queues a delivery; a sandboxed pod renders it; the controller applies it**

![A push queues a delivery; a sandboxed pod renders it; the controller applies it](delivery/render.svg)

A deleted branch, a target that no longer matches, a member’s Redeliver, a retry and found drift queue deliveries the
same way; a resync re-applies the last render without rendering again
([reconciliation](delivery-reconciliation.md)).

An environment runs every root the commit declares, but those that [name other environments](delivery-reconciliation.md#a-root-for-some-environments), each after the roots it depends on and in [a pod of its own](delivery-reconciliation.md#roots-as-a-graph), its [Terraform roots](delivery-reconciliation.md#terraform-roots) in a container of the image `/cobranch.yaml` names, its [image roots](image-delivery.md) and [bucket roots](bucket-delivery.md) in Cobranch's own, and the controller applies each Kubernetes root as its render comes in; an environment of a file that declares no Kubernetes root renders nothing and
needs no namespace.

- **Rendered in a pod, never in the controller.** A chart's templates and a kustomization are the repository's code:
  they can loop for ever, read files, or fetch remote bases. The controller holds the cluster's credentials, so a
  delivery renders in a pod in the organization's [job namespace](jobs.md#job-namespaces), which has no ingress and
  reaches only DNS, the internet, the installation's servers and the gateway `jobs.egress.gateway` names, under its
  LimitRange, as a run does.
- **The render pod** is Cobranch's own image running `cobranch render`, after the [checkout](jobs.md#pods-and-scripts)
  init container fetches the commit. Like every pod of a delivery, it says [what it runs for](jobs.md#what-a-pod-says-it-runs-for): the delivery, its environment and its root. It reads the roots from the commit's `/cobranch.yaml` and the target from the
  controller, its name and the environment's namespace, which `main`'s grants (`--target`, `--namespace`), since the
  commit's own targets count for nothing; it renders its root (`--root`), or each root in order for a target that isn't an environment, and uploads the manifests with
  `POST /v1/orgs/{org}/repos/{repo}/deliveries/{n}/manifests`, using a token scoped to that one delivery, `cbd_…`, valid
  for the pod's timeout: the render's, 10 minutes by default, or Terraform's for a pod that runs a Terraform root. The REST server keeps the render once, while the delivery renders, in
  the database beside the delivery, at most 16 MiB; it never prints it, since it may hold Secrets.
- **Helm** renders nothing: a Helm root is a Helm release, which its pod installs or upgrades with Helm's own library
  ([Helm releases](#helm-releases)).
- **Kustomize** builds the kustomization at `path`, with no plugins and no Helm inflation. Remote bases work, since the
  pod reaches the internet as a job does, and so do the installation's own public repositories once
  `jobs.egress.gateway` names its gateway ([jobs](jobs.md#public-urls-of-the-installation)).
- **Plain manifests** are every `.yaml`, `.yml` and `.json` under `path`, in path order, each file one or more
  documents.
- **Nothing outside the commit.** A root, a values file, or a link anywhere under a root that leads outside the checkout
  fails the render, and so does a render larger than 16 MiB.
- **`cobranch render`** also runs on a developer's checkout:
  `cobranch render --target preview --branch feature/login --commit "$(git rev-parse HEAD)"` prints, as one YAML stream,
  what Cobranch would apply, from the working tree, for a target the checkout declares, or for `main`'s with
  `--namespace`, leaving charts out: `cobranch release` installs them, in a Helm root's pod.

## Applying

**The controller applies only what the environment may own, in an order that lets CRDs land first**

![The controller applies only what the environment may own, in an order that lets CRDs land first](delivery/apply.svg)

Every check runs before the first apply, so a render with one refused object changes nothing. Pruning deletes only
objects that still carry the environment’s label, and never a CRD.

- **Every object is checked before any is applied.** A namespaced object without a namespace takes the environment's.
  An object of a kind the cluster doesn't serve, or one rendered twice, is refused, and a render with a refused object
  applies nothing.
- **The cluster's RBAC is the boundary, not Cobranch.** A render may hold any kind, a `Namespace` included, in any
  namespace, and cluster-scoped objects: what the delivery's credentials may apply, applies
  ([ENG-386](https://linear.app/arikkfir/issue/ENG-386)). Before the first apply the controller asks the cluster about
  each object, with a dry run of its apply, and refuses the render, naming the object and the cluster's reason, when
  the credentials may not apply one, so a render the cluster would stop halfway applies nothing. An object whose
  namespace or kind only the same render makes can't be asked about yet; the apply itself reports it.
- **Ownership.** Every object carries the label `cobranch.dev/environment` with the environment's ID. An object that
  already exists with another environment's is refused, always. One that exists without the label is refused too,
  unless its root adopts ([Adoption](#adoption)). So is one the delivery's credentials may not read, since Cobranch
  can't tell whose it is.
- **Order.** Objects apply in Helm's install order by kind, CRDs first, and kinds Helm doesn't order last, by kind; the
  controller waits up to a minute in all for the CRDs to be Established before applying the rest.
- **Server-side apply,** field manager `cobranch`, forcing conflicts: what the repository declares is what the
  environment gets, and fields others set and the repository doesn't stay theirs.
- **Inventory and pruning.** After a whole apply, the environment's inventory becomes the objects just applied, with
  their UIDs, in one transaction; then the objects of the previous inventory that this one lacks are deleted, in reverse
  order, if they still carry the label and the UID it recorded. An apply that fails partway adds what it applied to the
  previous inventory and prunes nothing, so nothing it applied is forgotten. CRDs are never pruned: deleting one deletes
  every object of its kind in the cluster.
- **Drift and resync.** Every `delivery.driftInterval` (10 minutes by default, or the environment's own) the
  controller compares each environment no delivery works on with its cluster, unless it is paused, in error or holds no
  revision: a dry run of the apply, of the render of the environment's last delivery of a commit to succeed, which the
  controller's sweep always keeps. When it would change nothing, nothing is queued. When it would, the environment is
  in drift and a resync is queued, saying what differs: it applies that render, prunes against the inventory, and reads
  its health again, so a change made by hand is put back. It renders nothing, reports no annotation, and a push
  supersedes it as it supersedes any queued delivery ([reconciliation](delivery-reconciliation.md)). A Helm release
  that drifted queues a delivery of the environment's commit instead, whose Helm roots put their releases back
  ([Helm releases](#helm-releases)). A look reads each object once. It reads an object again only when the dry run
  shows the object changed after that read. The controller's client makes up to 50 requests a second, in bursts of 100,
  unless its configuration sets a rate. So a look at 500 objects takes about 20 seconds
  ([why](../root-causes/2026-12-18-in-sync-after-deletions.md)).

### What an apply did

A delivery keeps, with each Kubernetes or Helm root, the objects its apply touched and what it did to each, so that its
page says so long after the environment moved on: the inventory holds only what the environment holds now, and nothing
of an object a delivery pruned.

```mermaid
flowchart LR
  A[A Kubernetes root's apply] -->|the API server's answer, per object| O[delivery_roots.objects]
  H[A Helm root's pod] -->|its report: each object of the revision,<br/>compared with the revision before| O
  P[The delivery's prune] -->|each object it deleted,<br/>under the root that applied it| O
  U[A Helm root's uninstall] -->|each object Helm deleted| O
  T[A teardown's Kubernetes root] -->|each object the cluster no longer holds| O
  O --> R["DeliveryRoot.objects<br/>REST, GraphQL, MCP, the roots stream"]
```

| Action | When |
|--------|------|
| `created` | The object wasn't in the cluster (Kubernetes), or in the release's revision before (Helm) |
| `configured` | The apply changed it: the API server answered another `resourceVersion`, or its manifest differs from the revision before |
| `unchanged` | The apply left it as it was |
| `pruned` | The delivery deleted it, or found it gone, as the commit holds it no more, or Helm's uninstall of its release deleted it, or the environment's teardown did |

- **A Kubernetes root's apply reads each object just before it applies it,** and compares that read's
  `resourceVersion` with the answer's. Another writer between the two, a controller's status update, still reads as
  `configured`; the window is one request.
- **A Kubernetes root's actions are those of its own apply.** The delivery applies the whole render once more before it
  prunes; that apply records nothing, as it changes nothing the roots' applies didn't.
- **A root applied again records its last apply only.** A Kubernetes root whose apply is taken again, as the
  controller stopped before recording it or its lease lapsed, finds what the first attempt created or configured
  already applied, and lists those objects `unchanged`.
- **A Helm root's actions compare manifests,** as Helm says nothing of what an upgrade changed: an object whose
  manifest is the same may still have been put back by Helm where someone changed it live.
- **A pruned object is listed under the root that applied it,** as the inventory names it, and one applied before roots
  applied apart under `*`. A root the delivery didn't run but pruned the objects of, as its commit dropped it, or a
  Kubernetes root of a resync, which runs none, gets a row of its own after the others: a Kubernetes root that
  succeeded without starting, which lists only what it pruned, and whose page says why it has no log.
- **A Helm root's uninstall lists the objects Helm deleted,** pruned: those of its release the cluster no longer holds
  once Helm is done, as Helm waits for what it deletes to be gone. What Helm leaves isn't listed: the CRDs of a chart's
  `crds/`, an object with a resource policy and one the release doesn't own. That covers the release of a root the
  commit dropped and a teardown's Helm roots.
- **A teardown's Kubernetes root lists the objects it deleted,** pruned: those of its inventory the cluster no longer
  holds. Each look adds those it finds gone to what the looks before found, so a teardown that fails still lists what
  it deleted, and an object stays listed once deleted, though a later look can't read it or someone recreates it. What
  it leaves isn't listed: CRDs, and an object someone relabelled or recreated before it could delete it. Nor is the
  namespace, which is the environment's, not a root's.
- **A look and a dry delivery record nothing:** neither applies.

`GET /deliveries/{n}/roots` and `Repository.deliveryRoots` answer them as each root's `objects`, and the Console's root
card shows the action beside each object's health, the pruned ones last.

### Adoption

**A root that sets `adopt: true` takes objects another tool applied, without recreating them**

```mermaid
flowchart LR
  O["A rendered object<br/>already exists"] --> W{"Whose is it?"}
  W -- "this environment's" --> A["Applied"]
  W -- "another environment's" --> R["Refused, always"]
  W -- "nobody's: no label" --> Q{"Does its root<br/>set adopt?"}
  Q -- no --> R2["Refused: a root that<br/>sets adopt takes it"]
  Q -- yes --> T["Applied in place: labelled,<br/>recorded, pruned later"]
```

Workloads that `kubectl`, Helm or another GitOps tool applied move to Cobranch as they run: the other tool lets go of
them without deleting them, and a root that renders the same objects adopts them
([ENG-385](https://linear.app/arikkfir/issue/ENG-385)).

- **Opt-in, per root:** `adopt: true` on a Kubernetes root, false by default. A Terraform root takes no `adopt`.
- **An adopted object is the environment's from then on:** the apply labels it, server-side applies the render over it
  as field manager `cobranch`, forcing conflicts, and records it in the inventory with its UID, which stays the same: it
  is never deleted and created again. A later delivery that no longer renders it prunes it, like any object the
  environment created.
- **Another environment's object is never adopted,** whatever the root says.
- **A dry delivery says what it would adopt,** and what of each object would change: `Deployment/web would be adopted,
  changing spec.replicas, spec.template`, or `unchanged otherwise` when only the label is new. Read it before turning
  dry mode off: it is the difference between what the other tool applied and what the repository declares.
- **How a render says so:** `cobranch render` sets the annotation `cobranch.dev/adopt: "true"` on each object of an
  adopting root, which the controller reads and removes before it applies. A manifest that sets the annotation by
  itself fails the render: only the root's setting says so.
- **Fields the other tool set and the repository doesn't declare stay,** owned by that tool's field manager, as with any
  server-side apply. Declare a field to take it; a field the repository later drops is removed only if `cobranch` owned
  it.
- **Stop the other tool first.** One that still reconciles the object takes its fields back, and the two fight until it
  lets go.

## Helm releases

**A Helm root is a Helm release: its pod runs Helm's own install or upgrade, through the controller, only when something
differs**

```mermaid
flowchart LR
  P["The Helm root's pod<br/>(job namespace)"] --> L["Loads its chart, the commit's<br/>or a repository's or registry's,<br/>and merges its values"]
  L --> C{"Does the release differ?<br/>missing, not deployed, another<br/>revision, chart or values,<br/>objects changed by hand"}
  C -- no --> N["Nothing: no new revision"]
  C -- yes --> U["Helm's upgrade --install,<br/>through the cluster route,<br/>as the environment's identity"]
  U --> R["Reports the revision, its chart<br/>and notes, the digests of its<br/>chart and values, its objects"]
  N --> R
  R --> K["The controller records the release<br/>and follows its objects' health"]
```

A person who knows Helm knows what a Helm root does: what `helm upgrade --install` would do with the same chart and
values, hooks, `NOTES.txt`, `lookup` and the cluster's real capabilities included. Cobranch adds when it runs (every
delivery, and on drift), where (each environment) and as whom (the environment's identity)
([ENG-428](https://linear.app/arikkfir/issue/ENG-428), [the design](https://claude.ai/artifact/FWSvshUJqSE9cPRwd7W3x9)).

```yaml
delivery:
  roots:
    helm:
      api:
        path: deploy/chart             # a chart directory of the commit
        release: api                   # the directory's name by default
        namespace: api-${branch.slug}  # the release's; the environment's by default
        createNamespace: true          # Helm's --create-namespace
        valuesFiles: [values.yaml, values-${environment}.yaml]
        values:
          image:
            tag: ${commit}             # a new value every commit: an upgrade every commit
        adopt: true                    # Helm's --take-ownership, on the first install only
        timeout: 10m                   # Helm's --timeout; 5m by default, at most 1h
        dependsOn: [crds]
      proxy:
        chart: proxy                   # a chart of a chart repository, at an exact version
        repository: https://charts.example.com
        version: 4.2.0
        valuesFiles: [deploy/proxy.yaml]  # relative to the repository
      metrics:
        chart: oci://registry.example.com/charts/metrics  # a chart of an OCI registry
        version: ^1.21                 # a range: the newest 1.x version, 1.21.0 or later
```

- **The keys** are Helm's own: `path`, a chart directory of the commit, whose dependencies are in its `charts/`
  directory or locked in its `Chart.lock`, or instead `chart`, `repository` and `version`, a chart of a chart
  repository or an OCI registry ([charts from repositories and registries](#charts-from-repositories-and-registries));
  `release`, the chart directory's name by default, or the root's for a chart that isn't the commit's; `namespace`,
  which takes the variables but the commit's, since a release stays in one namespace; `createNamespace`; `valuesFiles`,
  relative to `path`, or to the repository for a chart that isn't the commit's, then `values`, as `-f` then `--set`
  would be, both taking `${…}` as before, never a chart's templates; `adopt`; `timeout`; and `dependsOn`, as for every
  kind. Nothing else of Helm's is a key yet.
- **Helm runs in the root's pod,** `cobranch release`, with Helm's library inside: no `helm` command of the
  repository's choosing, no plugins, no post-renderers. The pod holds no credential of the cluster's: its Helm client
  talks to [the cluster route](#the-cluster-route), with the root's token, while the root runs. Helm applies
  server-side, field manager `helm`, forcing conflicts, waits for the release's objects with its status watcher up to
  `timeout`, and keeps ten revisions.
- **An upgrade only when something differs:** the release is missing or uninstalled, its last revision isn't
  `deployed`, it is at another revision than the environment's last delivery made, its chart or merged values differ
  from the commit's, or Helm applying its manifest again would change a live object. Otherwise the pod reports the
  release as it stands, and `helm history` lists real changes only. Values that hold `${commit}` differ on every
  commit, so each delivery of a new commit upgrades.
- **The commit wins, both ways.** A person's `helm upgrade` or `helm rollback` by hand is drift, and the next look puts
  the commit's release back; so does a commit with an older chart, within Helm's own limits.
- **Drift without rendering.** Each upgrade writes the digests of its chart and of its merged values on the release,
  as Helm labels `cobranch.dev/chart-digest` and `cobranch.dev/values-digest`, and Cobranch records them with the
  revision. Every `driftInterval` the controller compares each release the environment holds with the cluster: its
  revision, its status, its digests, and its manifest, by a server-side dry run of each object as Helm would apply it.
  A difference queues a delivery of the environment's commit, whose pod upgrades. Hook objects, which Helm keeps out
  of the manifest, aren't compared. For a root whose version is a range, the look also reads which version the range
  admits now, and a registry's chart is read more often, by a look of its own ([a version range](#a-version-range)).
- **A dry delivery** runs Helm's server dry run of the install or upgrade and reports what would change, `would be
  upgraded from revision 3, as its values differ`; hooks don't run and nothing is written. Helm's dry run renders the
  chart against the cluster, its `lookup` and capabilities, and checks that the objects are the release's to take, but
  sends the cluster no apply, so a change the API server would refuse, such as of an immutable field, fails only the
  delivery that runs it.
- **A release that is `pending`** since before every earlier Helm root of it lost the cluster route, or for longer
  than `timeout`, its Helm gone, is marked failed and upgraded; any other pending fails the root, as another Helm is at
  work on it. The route stops serving a root once it, or its delivery, ended, as when a newer delivery replaces it, and
  cuts its requests within 14 seconds: the controller passes the root's pod that time, past those seconds and a
  margin, and the pod waits for it before it takes the release on.
- **Its objects are Helm's.** The release's objects, those of its manifest and the CRDs of its chart's `crds/`, are in
  the environment's inventory, by root, for their health, but carry no `cobranch.dev/environment` label: Helm, not
  Cobranch, prunes them between revisions and deletes them.
- **Adoption** is `adopt: true`: Helm's `--take-ownership`, on the first install only, which takes objects that exist,
  whoever made them, and upgrades them to the chart. Without it, a first install that finds an object fails, as Helm
  does. An object whose immutable field differs fails the install, as it would by hand. Install hooks run on that
  first install.
- **Roots that rendered their charts before** become releases on their next delivery, taking what they applied: their
  first install takes ownership of those objects, which then lose the environment's label, and what the render applied
  that the release doesn't hold is pruned.
- **Removal is Helm's `uninstall`.** Dropping a Helm root from the file uninstalls its release, after every other root
  of the delivery, and so does deleting the branch, in the graph's reverse order. What Helm leaves, Cobranch leaves: CRDs
  of the chart's `crds/`, objects annotated `helm.sh/resource-policy`, whatever its value, and a namespace `createNamespace` made.
  The root lists what Helm deleted, pruned ([What an apply did](#what-an-apply-did)).
- **What stays Helm's own:** the release's state is Secrets in its namespace, so the environment's identity needs to
  read and write Secrets there; CRDs in `crds/` are installed once and never upgraded, unless the chart templates
  them; `helm test` isn't run.
- **A file that declares targets** keeps working: each of its Helm roots is a release of its own, the root named by its
  place in the list, one after another, and its other roots render together after them, as one root. Its Helm roots
  take a `path` only: a chart of a repository or a registry needs a file of environments.
- **The Console shows the release** ([ENG-430](https://linear.app/arikkfir/issue/ENG-430)): a Helm root on its
  delivery's page, and each release on its environment's card, with its name and namespace, revision, Helm's status,
  the chart and version it was made from, and the notes Helm rendered from the chart's `NOTES.txt`, or what a dry run
  would change. The pod reports them with the revision, the notes cut to 64 KiB, and the environment keeps them with
  the release. Notes are kept as Helm rendered them and read by whoever may read the environment's deliveries, members
  but never visitors, as `helm status` shows them to whoever may read the release: a chart whose notes print a secret
  its values hold shows it to them.

### Charts from repositories and registries

**A Helm root installs a public chart of a chart repository or an OCI registry, at an exact version or the newest in a
range, as `helm install` would fetch it** ([ENG-429](https://linear.app/arikkfir/issue/ENG-429),
[ENG-457](https://linear.app/arikkfir/issue/ENG-457))

```mermaid
flowchart LR
  F["The root names chart,<br/>repository, version"] --> S{"Where?"}
  S -- "repository: https://" --> I["index.yaml: the version,<br/>or the newest in its range,<br/>its archive and its digest"] --> A["Downloads the archive,<br/>checks its digest"]
  S -- "chart: oci://" --> O["Pulls the version's tag,<br/>or the newest in its range,<br/>anonymously"]
  A --> V["Checks it holds that chart<br/>at that version"]
  O --> V
  V --> L["Logs the address and digest,<br/>then installs as any Helm root"]
```

- **A chart repository's chart** is `chart`, its name in the repository's index, `repository`, the repository's address,
  and `version`: what `helm install <chart> --repo <repository> --version <version>` installs. The pod reads the
  repository's `index.yaml`, downloads the archive it lists for the version, checks the archive against the digest the
  index lists, when it lists one, and checks that the archive holds that chart at that version.
- **A registry's chart** is `chart`, its `oci://` address without a tag, and `version`: what `helm install
  oci://… --version <version>` installs, the version's tag (Helm's, with `+` written `_`), pulled with Helm's own
  registry client.
- **Public charts only, over TLS.** A repository's address, its archives' addresses, every redirect and every registry
  are `https://`, with no credentials: the file's check refuses a plain `http://` address, and so does the pod. A chart's
  templates run with the environment's identity, and over plain HTTP anyone on the way could change the chart Helm
  installs. The pod signs in to no registry and reads no Docker credentials, so a private chart can't be fetched.
- **An exact version or a range.** `version` takes what `helm install --version` takes. An exact version is SemVer,
  with the leading `v` some charts' versions have. A range is a constraint as Helm reads one, such as `^1.2`, `~1.2.3`,
  `1.2.x` or `>=1.2.0 <2.0.0`. For a range, the pod installs the newest version the range admits, and Helm's own code
  picks it. None of the three keys takes variables. So a commit names the same chart in every environment, though a
  range can admit a newer version tomorrow ([a version range](#a-version-range)). A chart of the commit (`path`) takes
  no version.
- **A range admits prereleases only when it names one.** This is Helm's rule. `>=0.0.0-0 <0.0.0` admits
  `0.0.0-main.1860.gee5666a`, because it names the prerelease `0.0.0-0`. `>=0.0.0` admits no prerelease, so it skips
  `0.0.0-main.1860.gee5666a`.
- **Within the job pods' egress.** The pod reaches the internet, but not the address ranges the chart's
  `jobs.egress.except` holds: a repository on the installation's own network is out of reach. An index may be 64 MiB
  and an archive 100 MiB at most, and each request ends after two minutes.
- **What was fetched is logged and recorded.** The pod's log names it, `Fetched chart proxy 4.2.0 from
  https://charts.example.com/proxy-4.2.0.tgz, sha256:…`, the archive's digest for a repository's chart and the
  manifest's for a registry's. For a range, the log first says which version the range gave, `Resolved chart metrics
  ^1.21 to 1.24.0.`, and the release records that version. The release's chart digest is of the chart's files, as for
  a chart of the commit, so a version whose content changed at its source is seen by the next delivery, which upgrades,
  `as its chart proxy 4.2.0 changed without a new version`. The controller's looks download no chart: they compare the
  cluster with the release the last delivery recorded, so such a change waits for the next delivery, of a new commit or
  Sync now.
- **A source that fails** fails the root, which retries as any root does; the deployed release stays as it is.
- **A chart of the commit with a `Chart.lock`** gets the dependencies its `charts/` directory lacks as `helm dependency
  build` would: each at the version the lock holds, never from Chart.yaml's ranges, from its `https://` repository or
  `oci://` registry under the rules above, or from its `file://` directory, which must be the commit's. The fetched
  archives and directories are among the chart's files as `charts/` would hold them, so its digest is the same as with
  them there. A lock to build from that doesn't lock what Chart.yaml lists fails, as `helm dependency build` does
  (`helm dependency update` fixes it), and so does a repository named by an alias (`@name` or `alias:name`), which
  only a person's `helm repo add` gives an address. A chart without a `Chart.lock` holds its dependencies in
  `charts/`, as Helm needs it to, and a chart whose `charts/` holds every dependency installs as it is, whatever its
  lock says, as `helm install` installs it.

### A version range

**A Helm root whose version is a range follows it: Cobranch installs the newest version the range admits, reads a registry's tags again every `delivery.versionRangeInterval`, and a chart repository's index every `driftInterval`** ([ENG-457](https://linear.app/arikkfir/issue/ENG-457), [ENG-583](https://linear.app/arikkfir/issue/ENG-583))

```mermaid
flowchart LR
  T["Every versionRangeInterval,<br/>30s by default"] --> E["Environments in sync whose<br/>roots name a registry's<br/>chart by a range"]
  E --> B{"Is the chart backing off<br/>after failed reads?"}
  B -- yes --> S["Not read this look"]
  B -- no --> R["Reads the registry's tags,<br/>once a look for each chart<br/>and range, however many<br/>name it. No chart."]
  R --> F{"Did the read fail, or<br/>outlast the interval?"}
  F -- yes --> W["Logs it. Backs off:<br/>2, 4, 8… intervals,<br/>at most driftInterval"]
  F -- no --> D{"Does the newest version in<br/>the range differ from the<br/>release's version?"}
  D -- no --> N["Nothing"]
  D -- yes --> Q["Queues a delivery of the<br/>environment's commit"]
  Q --> P["The root's pod resolves the<br/>range again and installs<br/>that version"]
```

```mermaid
sequenceDiagram
  participant CI as A publisher's pipeline
  participant Reg as Registry
  participant L as Controller: look at version ranges
  participant Q as Delivery queue
  CI->>Reg: pushes chart 0.0.0-main.1901.gabc1234
  Note over L: at most versionRangeInterval later
  L->>Reg: lists the chart's tags, anonymously
  Reg-->>L: …, 0.0.0-main.1901.gabc1234
  L->>Q: delivers production's commit again: the range's newest differs from the release's
```

- **Two looks.** A registry's chart is read by a look of its own, every `delivery.versionRangeInterval` (30 seconds by default), in a loop of the controller's apart from the drift look and from following deliveries: a registry lists a chart's tags in one small answer, so a version pushed into the range starts delivering within the interval, and the look's reads hold up no delivery. Each chart's read has one interval, and the look reads up to eight charts at once, so a slow chart holds up the look by about one interval and fails no other chart. A chart repository's index, which may hold tens of MiB, is read at the drift look alone, every `driftInterval` ([ENG-596](https://linear.app/arikkfir/issue/ENG-596)). The drift look still reads every range, a registry's too, as it did before, in the loop that dispatches and follows deliveries: a registry that hangs holds that loop up to two minutes, once each drift interval ([ENG-607](https://linear.app/arikkfir/issue/ENG-607)).
- **The look reads versions only.** For a registry it lists the chart's tags; for a chart repository it reads `index.yaml`. It downloads no chart. A root with an exact version, and a chart of the commit, are not read. Each chart is read once a look for each range that names it, however many environments and roots name it.
- **Environments in sync.** The look at version ranges reads for environments in sync, with no delivery working or waiting, neither paused nor being deleted. One a delivery works on is looked at again once it ends; one out of sync, waiting for a try or in error is left to the drift look and its retries.
- **A different version is a difference.** The newest version the range admits may differ from the version the release has. Then the release differs, as `release metrics: chart metrics 1.24.0 is the newest in its range, the release has 1.23.1`, and the controller queues a delivery of the environment's commit, found by drift. Its pod resolves the range again and installs that version. The rule is "differs", not "newer". When a source withdraws the newest version, the next look sees the version before it, and the delivery goes back to it.
- **The controller reads a source as the pod does.** Every request and every redirect is `https://`. It sends no credentials. The index's size limit and the two-minute limit are the same. The controller also refuses every address in the chart's `jobs.egress.except` ranges. It checks the address it actually connects to, after DNS. So a repository's file can never make the controller call an address on the installation's own network.
- **A source that fails at the look is no difference.** The controller logs the failure, never fails the environment and never queues a delivery for it. The drift look reads it again at its next look. The look at version ranges leaves a registry whose reads failed n times in a row for the interval doubled n times, at most `driftInterval`: 1, 2, 4 and 8 minutes, then 10, by default. A read that outlasts the interval fails too. A read that succeeds ends the backoff.
- **Every controller replica looks, and keeps its backoff in memory.** Two replicas read each chart twice an interval, at their own moments; the queue takes the environment's delivery in a transaction, so they never queue two.
- **What it costs a registry.** A look reads each chart once for each range: a tag list, which anonymously is three requests, the registry's token among them. At 30 seconds and two replicas, that is about twelve requests a minute for each chart and range, whatever the number of environments; Artifact Registry's default quota is 60,000 a minute for a project and region. A longer `delivery.versionRangeInterval` lowers it.
- **A dry delivery resolves the range the same way.** Its log names the version it would install, and its report says what would change, as `would be upgraded from revision 3, as its chart metrics changed from version 1.23.1 to 1.24.0`.
- **A commit stops it.** A commit that pins an exact version installs that version and stops following the range. To go back to an earlier version, pin that version.
- **What stays as it was.** A `Chart.lock` still locks the dependencies of a chart of the commit. A version whose content changed at its source is still seen only by the next delivery. A broken newest version fails the root, as a broken exact version does, and the deployed release stays as it is.

## A delivery's life

**A delivery waits, queues, renders, applies and ends; a teardown deletes instead; a newer one supersedes them on the
way**

![A delivery waits, queues, renders, applies and ends; a teardown deletes instead; a newer one supersedes them on the way](delivery/life.svg)

Applying and Deleting are never interrupted: a newer delivery waits for them. A resync and a teardown report no
annotation, since neither delivers a commit.

| Delivery | `delivery/<target>` | When |
| --- | --- | --- |
| Waiting | Pending: `waits for a member to start it` | The branch's tip was pushed from outside the organization and `main`'s `repository.outsidePushes` is `wait`, the default ([the gate](jobs.md#the-outside-push-gate)): a member with `delivery.run` starts it |
| Queued | Pending | Waiting for the controller, for the environment's running delivery to end, for its commit's push or jobs: `waits for its commit's push to be processed`, `waits for job <names>`, or for a start that failed to be tried again |
| Rendering | In progress: what its roots are doing, where that isn't rendering | Its roots' pods run. Its `reason` says what the running ones do, or the waiting ones while none runs: `publishing files`, `copying images`, `running Terraform`, `running Helm`, `applying`, or for a dry delivery `comparing files`, `comparing images`, `planning with Terraform`; several are joined with commas, and rendering alone says nothing. A look says so too, and leaves its commit's annotation as its delivery set it |
| Applying | In progress | The controller applies, prunes and records |
| Deleting | None | A teardown deletes what its environment holds, looking again until it is gone |
| Succeeded | In progress until Healthy, then Successful | Applied and pruned; the environment is Synced at the commit |
| Failed | Failed, with the reason | A job of its commit that failed or was cancelled, a render that failed or timed out, an object refused, an apply the cluster refused, a secret the target may not read |
| Superseded | Failed: `superseded by #n` | A newer delivery of the same environment was queued while it waited, queued or rendered |

- **One at a time per environment.** A controller replica claims a queued delivery `FOR UPDATE SKIP LOCKED` under a
  lease, as runs are claimed, and skips an environment whose delivery is applying. Superseding deletes a rendering
  delivery's pod; an applying one finishes first.
- **Redeliver, start, pause, resume.** `delivery.run` redelivers an environment's branch head, or the tag an environment of tags was last given, starts a waiting
  delivery, and pauses an environment, which then takes no delivery and is not compared with its cluster until resumed; resuming delivers the
  head, or that tag. A teardown still runs on a paused environment. A push to a paused environment's branch queues nothing: its
  target's annotation on the commit is Pending, `the environment is paused`, and the environment turns Out of sync.
- **A commit's jobs come first.** A delivery of a commit starts once every [job](jobs.md) the commit ran succeeded, by
  each job's newest run: it stays queued while one has yet to end, and fails, with nothing rendered or applied, once
  one failed or was cancelled. A commit that ran no jobs, and one the environment already holds, is delivered at once
  ([delivery reconciliation](delivery-reconciliation.md#a-commits-jobs-come-first)).
- **Dry mode.** An environment with `dryRun: true` is only observed: its deliveries plan its Terraform roots, compare
  its Kubernetes roots' render with the cluster, run their Helm roots' upgrades as Helm's server dry runs, and apply,
  prune, install and destroy nothing; they succeed saying what would change, and the environment is in drift until
  nothing would ([delivery
  reconciliation](delivery-reconciliation.md#dry-mode)).
- **What a tip holds decides what it delivers.** A tip whose `/cobranch.yaml` doesn't parse fails its deliveries with
  the file's error; a tip without the file, or without `roots`, renders nothing, so its environments hold nothing.
- **A start that fails is kept and tried again.** When the controller can't start a queued delivery, or the pod of one of its waiting roots, for the installation's reasons (the job namespace, the cluster, a secret it can't read), the delivery stays Queued and the root Waiting. It is tried again after 15 seconds, then twice as long each time, up to an hour, and after ten minutes of failures it shows as Can't start and says so in event `delivery.stalled` ([a start that fails](jobs.md#a-start-that-fails)). Nothing gives up: a delivery behind it in its environment waits, and a member with `delivery.run` can cancel it.
- **Each delivery has a number** in its repository, `#17`, for the Console and the reasons.
- **Three kinds.** A delivery of a commit renders and applies it, and reports on it; a resync applies the last render
  again, and a teardown deletes; neither of those reports an annotation, since neither delivers a commit. What queued
  each is its trigger: a push, a member's redeliver or resume, or the controller itself: drift it found, the retry of
  a failed delivery, or its schedule's teardown.

## Teardown

**Agreed** (product): deleting the branch deletes what it created.

**Deleting a branch deletes everything its environments created**

![Deleting a branch deletes everything its environments created](delivery/teardown.svg)

A target `main` drops, or a branch it no longer matches, tears down the same way, and the schedule tears down any
environment left without its branch. Teardown deletes only what still carries the environment’s label, and never a CRD;
one that times out fails, naming what remains.

- **Queued with the change.** The push that deletes a branch queues a teardown of each of its environments, superseding
  what they had queued; `main`'s push that drops a target, or stops matching a branch, queues those of the environments
  it no longer gives. The controller's schedule, every `delivery.driftInterval`, queues one for any environment left without
  its branch or its target, such as one made before teardowns, or one whose teardown failed.
- **What it deletes:** every object of the inventory still carrying the environment's label and the UID it recorded, in
  reverse install order, and then the namespace if Cobranch created it, which carries the environment's label. Each
  Kubernetes root lists the objects it deleted, pruned ([What an apply did](#what-an-apply-did)). It looks
  again every `delivery.healthInterval` until each is gone, so finalizers run, up to `delivery.teardownTimeout` (10
  minutes from when it began deleting them), then fails naming what remains; the environment then stays, Out of sync and holding what
  remains, for the schedule to tear down again. One whose cluster can no longer be opened fails at once, saying why.
- **An environment's roots go one at a time,** in the reverse of the order they deliver in, so that what depends on a
  root goes before it: a Kubernetes root's objects, which the inventory records by root, are deleted as above, a
  Terraform root is destroyed in a pod, a Helm root's release is uninstalled with Helm in its pod, and the namespace
  goes with the last Kubernetes root
  ([Roots as a graph](delivery-reconciliation.md#roots-as-a-graph)). Objects no root applied go first.
- **What it keeps:** CRDs, objects someone relabelled or recreated, and the environment's history: its deliveries,
  renders until the controller deletes them, and its last inventory.
- **A branch that comes back** while its environment deletes queues a delivery that waits for the teardown, as any
  delivery waits for its environment's apply. The environment then lives on, holding nothing, and the delivery makes its
  namespace anew.
- **Pausing** holds back what a branch delivers, not its teardown: a paused environment whose branch is gone is torn
  down all the same.
- **A deleted organization** ([ENG-261](https://linear.app/arikkfir/issue/ENG-261)) is torn down whole: within a minute,
  the schedule queues one teardown of each of its live environments, paused or not, and queues nothing else for it
  again; its rows go once those teardowns end ([deleting an organization](sign-in-and-organizations.md#deleting-one)).
- **A deleted repository** ([ENG-366](https://linear.app/arikkfir/issue/ENG-366)) is torn down the same way, its
  environments alone; its rows go once those teardowns end ([deleting a repository](git-hosting.md#deleting-one)). It
  isn't deleted while an environment of its holds Terraform roots, whose destroy clones it.
- **A merged branch** keeps its environment until it is deleted, as it keeps its other state.

## Health and revision

**Each object’s status gives the environment its health, and the commit its annotation**

![Each object’s status gives the environment its health, and the commit its annotation](delivery/health.svg)

Health is read after each apply, every 15 seconds while Progressing, and at each resync. A merge requirement may name
`delivery/preview`, so a branch merges only once its preview runs. Each read also keeps, for each object, how much of it
is ready as `kubectl` counts it (a Deployment's ready replicas of those it asks for, `2/2`; a DaemonSet's pods; a Job's
completions) and when its cluster created it, which the Console shows as its Ready and Age.

- **Revision** is the commit of the environment's last successful delivery; **sync** is Synced when the cluster holds
  the branch's head, or the commit of an environment of tags' tag, and Out of sync while a newer commit waits or a delivery failed, however often a resync re-applies
  an older revision; a paused environment shows Paused beside it. Its **state** says the same as one of sync, drift,
  error and paused ([reconciliation](delivery-reconciliation.md#the-state-machine)).
- **Health** follows the kstatus rules Kubernetes' own tools share, so Deployments, StatefulSets, DaemonSets, Jobs,
  PersistentVolumeClaims, Services and any object with a `Ready` condition read as they do everywhere else; an object
  without a status is Healthy once it exists. An object that is gone, or whose kind the cluster no longer serves, is
  Missing, and one the controller can't read is Unknown, with why.
- **The annotation** `delivery/<target>` on the delivered commit is the target's own, as a job's is its own: a merge
  requirement may name it, and a job may trigger on it, so tests run against a preview once it is up. Job names may not
  start with `delivery/`.

## Who delivers

- **A target is a principal,** one per name in a repository, so the audit log reads "target `production` of `acme/api`".
- **It holds no role**, only Secret reader on the secret its `clusterSecretID` names, granted by a principal with
  `org.grants.manage`. A delivery whose target may not read its secret fails before rendering, naming the secret by its name and where it lives (the organization, or which repository), for every reader of the repository: a failure is how whoever must grant the secret finds it. A secret that is gone is named by the ID `clusterSecretID` gives. A visitor reads no delivery's reason, nor its target's annotation's summary, since what the cluster answered may name the cluster and its secret ([public access](public-access.md#who-sees-what)).
- **Its token** `cbd_…` reads its repository, to check the commit out, uploads its delivery's manifests, once, and
  reports a Helm root's release; while
  the delivery runs [Terraform roots](delivery-reconciliation.md#terraform-roots) it also reports them and fetches the
  delivery's [ID tokens](delivery-reconciliation.md#id-tokens), which a delivery's image roots and bucket roots fetch too. Each of a delivery's pods holds a token of its own,
  which names its root, and a Helm root's opens [the cluster route](#the-cluster-route) while that root runs. The pod
  can't set annotations, read another repository or call any other API.

## Clusters

### This installation's cluster

**The installation's own cluster takes only the repositories its operator listed, each environment in a namespace Cobranch owns, as an account Cobranch makes there**

```mermaid
flowchart LR
  T["Target without a<br/>clusterSecretID"] --> L{"Is its repository in<br/>delivery.inCluster.repositories?"}
  L -- no --> X["The delivery fails: this installation<br/>requires a clusterSecretID on every target"]
  L -- yes --> N{"Its namespace"}
  N -- missing --> M["The controller makes it,<br/>labelled the environment's,<br/>enforcing podSecurity"]
  N -- "labelled the<br/>environment's" --> U["The controller uses it"]
  N -- "anyone else's" --> R["Refused: hand it over<br/>by labelling it"]
  M --> S["The controller makes the account,<br/>binds it to admin there, and<br/>itself to the impersonation role there"]
  U --> S
  S --> A["It applies, prunes, reads and tears<br/>down as the account; the operator<br/>may grant the account more"]
```

An operator who runs their own repositories on an installation that hosts other organizations too needs no second
cluster for them: `delivery.inCluster.repositories` lists those repositories, by ID
([ENG-384](https://linear.app/arikkfir/issue/ENG-384)). Every other repository brings a cluster of its own. Each
environment of a listed repository gets a namespace and a ServiceAccount that Cobranch owns, made and deleted with the
controller's own credentials ([ENG-445](https://linear.app/arikkfir/issue/ENG-445)): one for `main`, and one for each
branch's preview.

- **An entry is a repository's ID,** `{id}`, and nothing else. The ID, not the slug: a slug can be renamed, and taken by
  another repository afterwards. An entry that names an account, as earlier versions' did, fails the values' check.
- **The namespace** is the target's `namespace`, or, where it names none, one named after the organization, the
  repository, the target and the branch ([`/cobranch.yaml`](#cobranchyaml)). The controller makes it when it is missing,
  labelled as the installation's and the environment's, with the target's `namespaceLabels` beside, and enforcing
  `delivery.inCluster.podSecurity`, `restricted` by default, whatever the target's labels say: an account that is admin
  of its namespace could otherwise run a privileged pod there, and so reach its node. No environment's namespace may be
  named as the installation's job namespaces are.
- **A namespace Cobranch didn't make is refused,** naming the labels that hand it over: another environment's, another
  installation's, or one that is merely there, such as one an operator made before. To hand one over, the operator
  labels it `cobranch.dev/installation=<installation>` and `cobranch.dev/environment=<the environment's ID>`; the
  controller then takes it as its own, enforces the Pod Security level there, and deletes it, with all it holds, as
  the environment goes. Only the operator can hand a namespace over: the controller never labels one it didn't make.
- **The account** is the target's `serviceAccount`, or, where it names none, one named after the repository, as
  `${branch.slug}` names a branch. The controller makes it in the environment's namespace, mounting no token, or takes
  the one that is there as it is, and binds it there, as `<installation>-delivery`, to Kubernetes's `admin` role. A
  changed `serviceAccount` binds the new account from `main`'s push on; the old one stays, unbound, until the
  namespace goes.
- **The controller acts as the account,** binding itself, in the namespace alone, as `<installation>-impersonation`,
  to `<installation>-delivery-impersonation`, which lets it impersonate the namespace's accounts. It applies, prunes,
  reads health and drift, tears down, and serves a Helm root's [cluster route](#the-cluster-route), as the account;
  it makes and deletes the namespace, the account and the bindings as itself.
- **Beyond its namespace, the operator grants.** An environment that delivers cluster-scoped objects, or into other
  namespaces, such as a repository of the cluster's own infrastructure, gets those rights from a RoleBinding or a
  ClusterRoleBinding the operator writes for its account. The controller impersonating an account acts with all the
  account holds, the operator's grants included.
- **Teardown deletes the namespace,** and with it the account, the bindings and all the namespace holds, once it
  deleted what the environment applied elsewhere. A namespace that is gone already took what it held with it, and the
  binding that let the controller act as the account: what the environment applied elsewhere then remains, and the
  teardown says so.
- **The controller's own reach is held by policy.** It may make and delete namespaces, ServiceAccounts and RoleBindings
  anywhere, and bind `admin`; the chart's admission policy (`jobs.admissionPoliciesEnabled`) holds it to its job
  namespaces and its environments' namespaces, those labelled as this installation's environments', which it may
  neither take over nor give to another environment, and there to binding `admin` to the namespace's own accounts and
  the impersonation role to itself. A cluster that turns the chart's policies off holds the controller so with its
  own.
- **The list is the operator's alone.** No API, page or message shows it. A repository that isn't listed fails with
  `this installation requires a clusterSecretID on every target`: the message says what the target lacks, not that
  other repositories are let in.
- **Listing is trusting:** a listed repository's branches deliver whatever their accounts may apply: within their own
  namespaces, and wherever the operator granted those accounts more. List only repositories whose members the operator
  trusts with that.
- **A repository taken off the list** fails its next deliveries, and its teardowns of environments that still hold
  objects, with the same message: what it delivered stays in the cluster, the operator's to remove. Tear its
  environments down first, while it is still listed.

### Other clusters

**Another cluster is a kubeconfig in a secret, opened only for the target it is granted to**

![Another cluster is a kubeconfig in a secret, opened only for the target it is granted to](delivery/remote.svg)

A branch can’t point a target at another secret: targets come from `main`. A target whose principal may not read its
secret, or a kubeconfig the controller refuses, fails each delivery, saying why; `delivery.clusters.allowedCIDRs` admits
a private cluster’s range.

- **A kubeconfig of one context:** an `https` server with its CA given inline, and a token or a client certificate and
  key given inline. The controller refuses exec plugins and auth providers, which it would run; files
  (`certificate-authority`, `tokenFile`, `client-certificate`, `client-key`), which it would read from its own disk;
  `insecure-skip-tls-verify`; proxies; and basic authentication. A refused kubeconfig fails the delivery, saying why.
  The other cluster's RBAC is the boundary: give the kubeconfig's identity what the target's namespace needs, and
  nothing more.
- **Opened with the installation's secrets key,** as jobs' secrets are, for the target alone, and kept open for the next
  delivery to the same kubeconfig: a changed secret is a new cluster.
- **The namespace** is created when missing, if the kubeconfig may, and labelled as the installation's and the
  environment's, with the target's `namespaceLabels` beside. One that is there is used only when those labels say it
  is the environment's: one that is another's, or that Cobranch didn't make, is refused, naming the labels that hand
  it over, as in [this installation's cluster](#this-installations-cluster), and so is one the kubeconfig may not
  read. Teardown deletes it only when it is the environment's. A target with a `clusterSecretID` names no
  `serviceAccount`: it delivers as the kubeconfig's identity.
- **Reaching it** is the controller's, never a job pod's, and only outside `jobs.egress.except`, checked at each address
  the controller dials, through no proxy: a kubeconfig can't point the controller at the installation's own network or
  the cloud's metadata server. `delivery.clusters.allowedCIDRs` admits a private cluster's control plane, and the
  operator lets the controller's pods reach the clusters' API servers. A Helm root's pod reaches the cluster only
  through [the cluster route](#the-cluster-route), where the controller dials the same way.

### The cluster route

**A Helm root's pod reaches its environment's cluster only through the controller, with its own token, while its root
runs**

```mermaid
sequenceDiagram
  participant P as Helm root's pod<br/>(job namespace)
  participant R as Controller's cluster route<br/>(port 8090)
  participant D as Database
  participant K as Environment's cluster
  P->>R: a Kubernetes API request, with its root's token
  R->>D: which root holds this token, and does it run?
  D-->>R: a Helm root that runs, its environment, the token's expiry
  R->>K: the same request, as the environment's identity
  K-->>R: its answer, a watch's as it streams
  R-->>P: the answer
  Note over R,D: a request in flight looks again every 10 seconds,<br/>and is cut once its root ends, its token expires<br/>or a look fails or takes over 2 seconds
```

A Helm root is to install its release with Helm, in its pod, as a person who runs Helm would; Helm needs the cluster's
API, and the pod holds no credential of the cluster's. The controller, which holds them, serves that API to the pod for
as long as its root runs ([ENG-428](https://linear.app/arikkfir/issue/ENG-428), [Helm releases](#helm-releases)).

- **A port of its own,** 8090, behind Service `<fullname>-controller`, which exposes it alone. The job namespaces'
  egress admits the controller's pods on that port and no other, so nothing else the controller serves, its health
  endpoints included, is within a job's reach.
- **The root's token.** The route serves a token only while its root is a Helm root that hasn't ended and its delivery
  renders, or its teardown deletes, and the token hasn't expired. Any other delivery token, a Kubernetes or Terraform
  root's, or one whose root ended, is answered 403; a request without a delivery token, 401.
- **As the environment's identity.** The controller sends each request on as a delivery to the environment applies:
  through the kubeconfig in the target's `clusterSecretID`, dialled outside `jobs.egress.except`, or as the account the
  operator [listed](#this-installations-cluster), impersonated. It drops the request's own `Authorization` and
  `Impersonate-*` headers first: client-go adds credentials only to a request that carries none, and would pass a pod's
  own through. The target's RBAC bounds what the pod does, as it bounds what the controller applies.
- **API requests only.** A request that switches protocols, as exec, attach and port-forward do, is refused. Answers
  stream back as they come, so watches work.
- **A bounded share per root.** Request bodies of at most 4 MiB, above the API server's own limit; at most 32 requests
  and 32 watches of one root in flight on each controller replica, more answered 429 with `Retry-After: 1`, which
  Kubernetes clients try again; and the token's expiry, the pod's timeout and a margin, as every request's deadline.
  One organization's root can't take the controller from the others'.
- **Any replica serves.** The database says which roots run; a replica that restarts cuts its requests, which Helm's
  client tries again.
- **Cut when in doubt.** A look at a token's root that fails, or takes over 2 seconds, refuses the request, or cuts it
  in flight, as a root that ended does: no request of a root reaches the cluster more than 14 seconds (a look's 2, 10
  to the next look, and its 2) after the root ended, which the next root of its release counts on to take the
  release on.

## Nothing lost

**Agreed** ([architecture](architecture.md#why-no-broker)): every reaction is a row queued with its change, so nothing
is lost while the controller is down.

**Nothing is lost while the controller is down: deliveries wait as rows, and applying again is safe**

![Nothing is lost while the controller is down: deliveries wait as rows, and applying again is safe](delivery/crash-safety.svg)

The inventory is written only after a whole apply, and pruning reads the one before it, so an interrupted delivery never
deletes what it hadn’t replaced. A teardown is safe to repeat: an object already gone counts as deleted.

- **Queued with the change.** The push worker queues deliveries and teardowns in the transaction that processes the
  push, beside the runs it queues, and so does `main`'s push that changes the targets.
- **Leases.** A replica that dies leaves its delivery to the next once its lease expires; the render, once stored, is
  reused.
- **Idempotent.** Applying a render again changes nothing it already applied; pruning reads the last inventory a whole
  apply recorded; a teardown that finds an object gone counts it deleted.

## The Console and APIs

**Environments have pages of their own, and show beside the branches and commits they deliver**

![Environments have pages of their own, and show beside the branches and commits they deliver](delivery/console.svg)

A waiting delivery’s Start button names whose push it would deliver, as a waiting run’s does.

| REST, under `/v1/orgs/{org}/repos/{repo}` | GraphQL | Takes |
| --- | --- | --- |
| `GET /environments`, `GET /environments/{id}` | `Repository.environments`, `Branch.environments` | `repo.read` |
| `GET /environments/{id}/objects`, `/deliveries` | `Environment.objects`, `Environment.deliveries` | `repo.read` |
| `GET /environments/{id}/releases` | `Environment.releases` | `repo.read`; a visitor reads none |
| `GET /archived-branches/{id}/deliveries` | `Repository.archivedBranchDeliveries` | `repo.read` |
| `GET /targets` | `Repository.deliveryTargets` | `repo.read` |
| `GET /deliveries/{n}`, `/manifests` | `Repository.delivery`, `Delivery.manifests` | `repo.read` |
| `GET /deliveries/{n}/roots`, `/logs`, `/logs/{root}/{container}` | `Repository.deliveryRoots`, `Repository.deliveryLogs` | `repo.read`; a visitor reads none |
| `GET /deliveries/{n}/log-stream` | `Subscription.deliveryLog` | `repo.read`; a visitor gets the delivery's state and end alone ([live logs](live-logs.md#deliveries)) |
| `POST /environments/{id}/redeliver`, `/pause`, `/resume` | `redeliver`, `pauseEnvironment`, `resumeEnvironment` | `delivery.run` |
| `POST /deliveries/{n}/start` | `startDelivery` | `delivery.run` |
| `POST /deliveries/{n}/manifests` | None | The delivery's own `cbd_…` token, while it renders |
| `POST /deliveries/{n}/releases` | None | The delivery's own `cbd_…` token, while its [Helm root](#helm-releases) runs |
| `GET /deliveries/{n}/id-token` | None | The delivery's own `cbd_…` token, while it runs Terraform roots, image roots or bucket roots ([ID tokens](delivery-reconciliation.md#id-tokens)) |
| `GET /deliveries/{n}/terraform-roots` | None yet | `repo.read`, for members: closed to visitors |
| `POST /deliveries/{n}/terraform-roots` | None | The delivery's own `cbd_…` token, while it runs its [Terraform roots](delivery-reconciliation.md#terraform-roots) |
| `GET /deliveries/{n}/image-roots` | None yet | `repo.read`, for members: closed to visitors |
| `POST /deliveries/{n}/image-roots` | None | The delivery's own `cbd_…` token, while it copies its [image roots](image-delivery.md) |
| `GET /deliveries/{n}/bucket-roots` | None yet | `repo.read`, for members: closed to visitors |
| `POST /deliveries/{n}/bucket-roots` | None | The delivery's own `cbd_…` token, while it publishes its [bucket roots](bucket-delivery.md) |

- **`delivery.run`** is a new permission, held by the built-in roles that hold `jobs.run`.
- **An environment reads as the Console draws it:** its URL, the roots its branch's head, or its tag's commit, renders in the namespace it keeps (`helm deploy/chart`,
  `kustomize deploy/overlays/preview`, or a Helm root's `chart` with its name, repository and version where it isn't the commit's, the version as the file names it, a range included), and its cluster's secret by name for a viewer who holds `secrets.manage` where the
  secret lives, as the list of secrets shows it; others see its ID alone. `/targets` lists `main`'s targets as the file
  declares them, their variables unexpanded, and `/deliveries?kind=deliver&kind=teardown` leaves the resyncs out. A
  delivery carries its commit's subject, which the Console lists it by.
- **An environment's card** is the same on its page and on its branch's Environment tab: its health and how it stands,
  what its newest delivery says and its URL; its cluster, namespace, renders and when it is torn down; its Helm
  releases, each with its namespace, chart and the version it installed, revision and status, and Notes, which opens the chart's notes,
  for members; its objects with their health, readiness and age; its deliveries of commits and teardowns, each with its commit's subject, and
  Start on a waiting one; and Open, Sync now (a redelivery), or Resume while it is paused, with Pause in its menu. Its
  badge says its state, Synced, Drift, Error or Paused, and its line when a failed delivery is tried again. A render's
  manifests stay in the APIs. An environment in dry mode says Dry run beside its state and in its facts, and so does
  each of its deliveries that applied nothing, which reads "dry run", with what would change, where another reads
  "delivered".
- **A delivery's page** opens from its number: its target, number and state, Dry run when it applied nothing, its
  branch, commit and what queued it, and a banner that says why it failed, and when its environment tries again, or
  what a dry run found. While it is queued, the banner says what it waits for
  ([ENG-554](https://linear.app/arikkfir/issue/ENG-554)): each job of its commit that has yet to end, linked to its
  run and read again every five seconds, else the reason in the server's words, else the delivery of its environment
  that runs before it; its environment's card and its row in the
  environment's deliveries say the same reason, and a root that waits for the roots it depends on names them. Under it, its roots, each with its state, what runs it and for how long, beside the log of the
  one selected, numbered, with Raw to open it as text; the root that failed is the one shown. The roots stay in view
  beside the log, and a long list scrolls on its own, so the log never leaves the screen. The selected root shows a
  card made for its kind above its log, from what its pod reported: an image root its source, the digest and each
  destination with what happened there; a bucket root its source, its bucket, its objects counted by state and those it
  changed; a Terraform root its plan's counts and each resource the plan touches, with the names of the attributes it
  changes and how the apply ended for it, a failed one's error beneath, and its outputs, a sensitive one's value never
  ([how an apply ended](delivery-reconciliation.md#how-an-apply-ended)); a Kubernetes root the objects its environment holds of it, each with its health, which the objects' `root`
  tells apart. A Helm root shows its
  release: its status and revision, name, namespace and chart, the release's objects, and the chart's notes, or what a dry run
  would change, or, while Helm is at work and when it ended without a report, why there is nothing yet. A root that
  reported nothing shows its log alone. A root's log is read
  from its pod while it runs and from the object store once it ended, and drawn as a run's log is: its colours and
  emphasis as its escape sequences say, which Raw keeps as written.
  Until the delivery ends, the page holds its stream open ([live logs](live-logs.md#deliveries)).
  A root's state changes in place, and each new line of a root's log is added to its card within a second.
  A root that ended shows the lines kept of its logs. The page draws again whole once the delivery's state changes.
  Members read roots and logs; a visitor reads neither.
- **The Delivery tab** lists the repository's environments, each with its branch, URL and newest delivery, whose number opens
  its page, and the targets `main`'s file declares. A branch's header opens its environment's URL when exactly one of its environments
  has one.

## The chart

| Value | Default | What it sets |
| --- | --- | --- |
| `delivery.inCluster.repositories` | None | The repositories that deliver into this installation's cluster, each `{id}`: each environment in a namespace Cobranch owns, as a ServiceAccount Cobranch makes and binds to `admin` there ([This installation's cluster](#this-installations-cluster)); needs `jobs.podsEnabled` |
| `delivery.inCluster.podSecurity` | `restricted` | The Pod Security Standard level those namespaces enforce, whatever a target's `namespaceLabels` say |
| `delivery.render.timeout`, `resources` | 10m; requests 100m, 256Mi, memory limit 1Gi | Render pods, and Helm roots' pods, which run as long again as their release's `timeout` |
| `delivery.healthInterval` | 15s | How often a Progressing environment's health is read again |
| `delivery.driftInterval` | 10m | How often each environment no delivery works on is compared with its cluster, and re-applied when it drifted, or torn down once its branch or target is gone |
| `delivery.versionRangeInterval` | 30s | How often the tags of each registry's chart a Helm root names by a range are read, delivering each environment in sync whose release has another version than the newest the range admits ([a version range](#a-version-range)) |
| `delivery.backoff.initial` | 30s | How long after a delivery fails it is tried again; twice as long after each failure in a row |
| `delivery.backoff.retries` | 5 | How many such tries fail before the environment is in error |
| `delivery.terraform.timeout` | 1h | How long one Terraform root may run, in its pod, before it fails, and its delivery with it |
| `delivery.terraform.resources` | 100m and 512Mi requested, 2Gi at most | What the container that runs Terraform roots requests and may use |
| `delivery.image.timeout` | 30m | How long one [image root](image-delivery.md)'s copy, or one [bucket root](bucket-delivery.md)'s upload, may run, in its pod, before it fails, and its delivery with it |
| `delivery.teardownTimeout` | 10m | How long a teardown waits for objects to go |
| `delivery.clusters.allowedCIDRs` | None | Ranges of `jobs.egress.except` where other clusters' API servers may be all the same |
| `delivery.renders.maxKept` | 10 per environment | Renders kept; the controller deletes older ones, but those of deliveries still working and the environment's last to succeed |

## Data model

**This slice’s tables: targets, environments, deliveries and what each environment holds**

![This slice’s tables: targets, environments, deliveries and what each environment holds](delivery/er.svg)

None carries trigger `audit()`: targets and environments follow from `/cobranch.yaml` and branches, whose history is
Git’s, and deliveries are history themselves. Every row carries `org_id`.

Migration `00155` gives [tags](#tags) their place: `environments.branch` is null for a target's one environment of
tags, which keeps the tag it was last given, its commit and the `/cobranch.yaml` there (`tag`, `tag_commit`,
`tag_settings_blob`); `deliveries.tag` says the tag a delivery runs, and `pushes.tag_settings_blobs` the file at each
tag a push moved. Its Down drops the columns and the environments of tags.

## Rollout

**Five pull requests, each keeping main working; three wait for a part of jobs**

![Five pull requests, each keeping main working; three wait for a part of jobs](delivery/rollout.svg)

Delivery into this cluster started with the fourth, in namespaces Cobranch fenced for every repository; since
[ENG-386](https://linear.app/arikkfir/issue/ENG-386) it is for listed repositories only, first as their operator's
accounts and, since [ENG-445](https://linear.app/arikkfir/issue/ENG-445), as accounts Cobranch makes in namespaces it
owns.

- **The first two need nothing of jobs:** the schema, rendering and `cobranch render`, then applying, pruning and
  health, tested against a real API server. Nothing delivers until the fourth.
- **The third queues without applying:** a push to a branch makes its environments and queues their deliveries, which
  members list, redeliver, pause, resume and start through the APIs and the Console. A push into `main` that adds a
  target or widens its `branches` makes the other branches' environments from the fifth on; until then, from each
  branch's next push.
- **The fourth delivers into this installation's cluster, with the operator's consent:** the controller renders,
  applies, prunes and follows health. Targets with a `clusterSecretID` wait for the fifth.
- **The fifth delivers into other clusters, tears down and resyncs,** and closes
  [ENG-218](https://linear.app/arikkfir/issue/ENG-218): targets with a `clusterSecretID` deliver through their kubeconfigs;
  deleting a branch, or `main` dropping a target, tears its environments down; and the schedule re-applied every
  environment, which [reconciliation](delivery-reconciliation.md) since replaced with a comparison that re-applies only
  what drifted, and tears down those an earlier version left behind. Migration `00047` adds the Deleting state and the
  schedule's trigger.
- **A repository adopts delivery** by pushing a `delivery` key into `main`.

## Risks

- **A branch can deliver anything its target's credential allows,** since its roots are its own, until phase 2 pins job
  security for delivery too; `main`'s targets keep a feature branch off production, and the outside-push gate keeps
  strangers out.
- **A listed repository is as strong as the rights its accounts hold.** Each is admin of its own namespace alone,
  under the installation's Pod Security level; an account the operator granted more, such as cluster-wide rights,
  hands them to every branch a target of that repository matches. Quotas and network policies are the operator's to
  set.
- **The controller may bind `admin` and make namespaces anywhere RBAC alone is concerned.** The chart's admission
  policy holds it to its own namespaces; a cluster without it (`jobs.admissionPoliciesEnabled: false`) needs policies
  of its own that do the same, or a stolen controller token makes itself admin of any namespace.
- **An upgrade from a version whose entries name accounts fails its values' check,** naming the keys that are gone:
  leave each entry its `id`. Before it, label each namespace the listed repositories' environments use with the
  installation and the environment, as [this installation's cluster](#this-installations-cluster) says, or their
  deliveries are refused until it is labelled; the controller then enforces the Pod Security level there, whose
  pods that break it keep running but can't be made again. Each environment delivers, from the upgrade on, as the
  account named after its repository until `main` names another, so an account the operator had granted more needs
  that name in `serviceAccount`, or the grant for the new name, before the upgrade. The chart's per-account
  impersonation Roles go with the upgrade. An environment in another cluster whose namespace Cobranch didn't label is
  refused the same way, until it is labelled.
- **A namespace a render holds is the environment's to prune.** A delivery that stops rendering a `Namespace` it
  applied or adopted deletes it, and everything in it.
- **Forced server-side apply takes fields back** from controllers that set what the repository also declares, such as an
  autoscaler's `replicas`: leave such fields out of the manifests.
- **CRDs outlive their environments,** by design; they are deleted by hand.
- **A Helm root's delivery identity holds Secrets in the release's namespace,** where Helm keeps the release's state;
  a chart's own Secrets are there too, so grant it what those need and no more.
- **A chart's hooks run** as the environment's identity on every install and upgrade, as with `helm` by hand: whoever
  may push to a delivered branch may already apply objects.
- **A new version in a range delivers the whole environment.** The delivery it queues runs every root of the
  environment's commit, not only the Helm root whose range moved. A source that publishes often, such as a chart built
  on every push, then costs a full delivery each time.
- **A range reads its source often:** a registry's tags every `versionRangeInterval` and a chart repository's index every `driftInterval`, once a look for each chart and range, in each controller replica. A large index, read often, costs the controller time and the source requests; a registry is read whether or not anything was pushed.
- **A range installs what its source publishes.** A new version's templates run as the environment's identity without
  a commit to review. Name a range only for a source you trust as much as the commit.
- **Whoever may push may push a tag that delivers,** with `repo.push`, as a push to a branch an environment matches
  does. `reachableFrom` holds an environment of tags to commits that reached its branch, through that branch's
  requirements; without it, a tag of any commit delivers.
- **A webhook that watches some branches gets no event of a tag's delivery:** its environment names no branch.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| `delivery` in `/cobranch.yaml`: `targets` from `main` only, `roots` from the delivered branch | A branch tests its own charts in its own environment, but can't send itself to production | Proposed |
| Targets name a cluster and a namespace by branch pattern; an environment is a target and a live branch | The product's environment per branch and target clusters by branch pattern | Agreed |
| Rendering in a pod in the organization's job namespace, uploading through REST with a delivery-scoped token | Charts and kustomizations are repository code; the controller holds cluster credentials | Proposed |
| Server-side apply with field manager `cobranch`, forcing conflicts, in Helm's kind order | Git is the source of truth; no client-side three-way merge to keep | Proposed |
| Ownership by label; never take another environment's object, and one nobody of Cobranch's created only when its root sets `adopt` | Two environments are never overwritten, and an operator's objects only by a root that says so, so workloads another tool applied move to Cobranch without downtime; rejected: adopting by default (a typo'd name would take an operator's object), and an environment-wide switch (one root's migration would open every root) | Agreed ([ENG-385](https://linear.app/arikkfir/issue/ENG-385)) |
| An inventory per environment, written after a whole apply; pruning and teardown from it; CRDs never deleted | Deletes exactly what Cobranch made, and stays safe after a crash | Proposed |
| Health by kstatus' rules; the environment takes the worst | Rules Kubernetes' tools already share, for every kind | Proposed |
| Each delivery reports `delivery/<target>` on its commit, as the target's principal | Merge requirements and job triggers can follow delivery, with no new mechanism | Proposed |
| One principal per target, holding only Secret reader on its cluster's secret | The jobs model: least privilege, audit by name | Proposed |
| Other clusters through a kubeconfig secret: `https` with an inline CA, a token or a client certificate given inline; no exec plugins, auth providers, files, insecure TLS or proxies; dialled only outside `jobs.egress.except` | No new credential store; the other cluster's RBAC bounds it; the controller runs nothing, reads nothing of its own disk, and reaches nothing of the installation's network for a repository | Proposed |
| An environment's cluster, as its namespace, is fixed when it is made; one made of Terraform roots alone, which took neither, takes them once its target names them, and one whose target drops its `clusterSecretID`, in a repository the operator listed, delivers into the installation's cluster from then on | Moving objects between clusters takes a teardown in one and a delivery in the other; renaming the target does both | Proposed |
| The cluster's RBAC, of the delivery's credentials, bounds what a delivery applies; Cobranch refuses no kind or namespace and fences none, and asks the cluster about every object before it applies the first | One boundary, the one the cluster's operator already runs, in this installation's cluster as in any other; rejected: Cobranch's own fence for every repository (it grew a second permission model, and made a hosted installation choose between every tenant in its cluster and none) | Agreed ([ENG-386](https://linear.app/arikkfir/issue/ENG-386)) |
| Chosen repositories deliver into this installation's cluster, listed in the chart's values by repository ID | An operator's own repositories need no second cluster; rejected: a list of slugs (a slug can change hands), and saying the list exists to repositories outside it | Agreed ([ENG-384](https://linear.app/arikkfir/issue/ENG-384)) |
| Cobranch owns each environment's namespace, in every cluster, and in its own cluster the environment's ServiceAccount too: it makes them with its own credentials, binds the account to `admin` in its namespace alone, delivers as it, and deletes the namespace with the environment; a namespace it didn't make is refused until an operator labels it over; the installation's Pod Security level holds every such namespace in its own cluster; more rights are the operator's bindings to the account | Fencing comes for free: each `main` and each preview holds only its own namespace, and an operator's account named for a repository no longer reaches every branch's environments; rejected: accounts the operator names per repository or environment (each preview shared one account's rights, and the operator made every one by hand), an allow-list of namespace labels (more than the need), and admin without Pod Security (a privileged pod reaches its node) | Agreed ([ENG-445](https://linear.app/arikkfir/issue/ENG-445)) |
| Renders kept in the database, beside the delivery, rather than in the object store | The REST server, which takes the upload, holds no object store; a render is at most 16 MiB, and the controller's sweep deletes old ones | Proposed |
| The upload is a `POST` of a delivery's number, creating its render once | The API's routes name deliveries by number, and a `PUT` would need `If-Match` for a resource the token can't read | Proposed |
| The render pod's token also reads its repository | The checkout fetches the commit with it, as a run's token does; one token per pod | Proposed |
| A failed render's reason is the last line its failed container logged | `cobranch render` and the checkout end with their error, which then reads on the commit's annotation | Proposed |
| A failed root's reason is plain text that names the command's error | The last line that says something, without a terminal's colours; a Terraform command that failed is named with the first `Error:` it wrote, as `terraform plan exited 1: Invalid provider configuration` | Built |
| A delivery's logs are read by root, in the Console and both APIs | A root runs in a pod of its own, so its log says what that root did; the logs are kept as runs' are, and closed to visitors, since they say what a cluster or a cloud answered | Built |
| Resync re-applies the last render once the cluster drifted from it, looked for every 10 minutes | Self-healing, as GitOps promises, without rendering again, and without a delivery when nothing differs ([reconciliation](delivery-reconciliation.md)) | Built |
| Teardowns queued by the push that deletes a branch or drops a target, and by the schedule for any environment left without one | Queued with the change, as every reaction is; the schedule catches environments made before teardowns, and retries a failed teardown | Proposed |
| A teardown whose branch came back ends with its environment live and empty, and the new delivery waits for it | Nothing the new delivery applies is deleted, and its namespace is made anew | Proposed |
| Pausing holds back deliveries, never a teardown | A paused environment whose branch is gone still deletes what it created | Proposed |
| Deliveries are their own queue, claimed under a lease, one at a time per environment | The jobs model; an apply is never interleaved with another | Proposed |
| A Helm root is a Helm release, installed and upgraded by Helm's own library in the root's pod, which reaches the cluster only through the controller's route, as the environment's identity; render-only Helm roots are gone, and those that rendered become releases on their next delivery, taking what they applied | People who know Helm know what a Helm root does: hooks, `NOTES.txt`, `lookup`, `helm list` and `helm history` work; rejected: Helm in the controller (a chart's templates are repository code), a kubeconfig in the pod (the credential beside repository code), and a render-only kind beside releases | Agreed ([ENG-428](https://linear.app/arikkfir/issue/ENG-428)) |
| A Helm root's release is named after its chart's directory by default | Roots that rendered before keep their objects' release name when they become releases | Agreed ([ENG-428](https://linear.app/arikkfir/issue/ENG-428)) |
| A Helm root's `version` takes a range as Helm reads one, and Cobranch installs the newest version it admits, reading the source again every `driftInterval` and delivering when that version differs from the release's (2026-12-18, chosen by the owner; it reverses "the exact version, never a range" of [ENG-429](https://linear.app/arikkfir/issue/ENG-429)) | A chart published on every push reaches its environments without a commit for each version. Helm's own syntax and code, so a person who knows `helm install --version` knows what it installs. The cost, accepted: a delivery no longer follows from its commit alone | Agreed ([ENG-457](https://linear.app/arikkfir/issue/ENG-457)) |
| A registry's chart named by a range is read by a look of its own, every `delivery.versionRangeInterval` (30 seconds), once a look for each chart and range, in every controller replica, a failing registry backing off up to `driftInterval`; a chart repository's index stays on the drift look | A chart published on every push waited for the next drift look, 5 minutes on average and 10 at most, before it started delivering ([ENG-583](https://linear.app/arikkfir/issue/ENG-583)); a tag list is one small read, so a look every 30 seconds keeps that wait under a minute for any registry and installation, with nothing to set up outside Cobranch. Rejected: the publisher telling Cobranch of a new version, by an API call or a webhook from its pipeline (a credential in every publisher's CI, a step each must add, and nothing for a chart someone else publishes); a registry's own notifications (each registry has its own, or none); a shorter `driftInterval` (every environment compared with its cluster as often); the look's state in the database, so replicas share one read (a table and a claim to save a few requests a minute); a limit per registry (each chart and range is read once a look, for one interval at most, and a failing registry backs off, so a limit would only delay charts); chart repositories' indexes as often (an index may hold tens of MiB; conditional requests could make it cheap, [ENG-596](https://linear.app/arikkfir/issue/ENG-596)) | Built ([ENG-583](https://linear.app/arikkfir/issue/ENG-583)) |
| An environment names `tags` in `branches`' place, never both; a target of tags has one environment, with no branch, which each tag's delivery moves, the last pushed winning | A version is delivered as a branch's head is, to the place it runs, and an environment's ID, its namespace and a cloud's grant stay across versions; rejected: an environment per tag (a namespace and a grant for each version), and ordering versions (no rule fits every scheme) | Agreed ([ENG-556](https://linear.app/arikkfir/issue/ENG-556)) |
| `reachableFrom` names one branch; a tag it doesn't reach fails a delivery that says so | A version is what its branch's requirements let through, and the refusal shows where the tag's deliveries are listed; rejected: several branches, and ignoring the tag in silence | Agreed ([ENG-556](https://linear.app/arikkfir/issue/ENG-556)) |
| An environment of tags runs its Terraform roots in workspace `default`, as `main`'s do | It has no branch whose slug names one, and a target's name could be a branch's slug, sharing that branch's workspace; its roots keep apart from `main`'s environments by `${environment}`, as `main`'s own do | Built ([ENG-556](https://linear.app/arikkfir/issue/ENG-556)) |
| Waves, promotion, charts from repositories and registries, secrets in manifests, cloud identities, several namespaces and diffs come later | Keeps this slice to its issue; charts from repositories and registries are [ENG-429](https://linear.app/arikkfir/issue/ENG-429) | Proposed |

## Open questions

1. **Do targets come from `main` only, and roots from the branch?** Recommended: yes. Roots from `main` only would keep
   a branch from testing its own chart changes; targets from the branch would let it deliver anywhere.
2. **Do renders run in the organization's job namespace, rather than in the controller?** Recommended: yes. It costs a
   pod's start, seconds per delivery, and buys the jobs' sandbox for code the repository controls.
3. **Is delivery into this installation's cluster on by default?** Settled: it is for the repositories the operator
   lists, and no other ([ENG-384](https://linear.app/arikkfir/issue/ENG-384),
   [ENG-386](https://linear.app/arikkfir/issue/ENG-386)).
4. **Does every environment self-heal by default?** Recommended: yes, every 10 minutes. The alternative, reporting drift
   without fixing it, needs a diff view this slice defers.

Cobranch is a Kfirs project, created by Arik Kfir.

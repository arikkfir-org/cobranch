# The Cobranch repository

> **Snapshot.** This design lives in its [repository page](https://claude.ai/artifact/7G9yg4LyjYGGJWCkXEoDVu), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-02, and synced again
> once Cobranch's shape settles.

**Status**: Decided 2026-10-27 · [ENG-192](https://linear.app/arikkfir/issue/ENG-192) · Lays out the [architecture’s
stack](architecture.md#stack-and-layout) · Public, MIT

Cobranch lives in one repository, `arikkfir-org/cobranch`: one Go module, one binary, the web apps, the Helm chart, the
SDKs and the designs side by side, so a change to Cobranch is one pull request however many parts it touches.

## Context

Cobranch is a product of its own, not part of the Kfirs hub ([the product](product.md#purpose)). Its source still needs
a home where its work is reviewed, built and documented, and the hub gives one to every repository of the organization:
pull requests through a merge queue, CI through Octomaton, an AI review, Linear's check and a docs site. The goal of
[ENG-192](https://linear.app/arikkfir/issue/ENG-192) is a repository that gets all of that from its first pull request,
with a layout that later slices fill in rather than reshape.

**The organization’s repositories give cobranch everything a repository needs**

![The organization’s repositories give cobranch everything a repository needs](repository/context.svg)

## Layout

**One repository, one module, one binary; each part arrives with the slice that needs it**

![One repository, one module, one binary; each part arrives with the slice that needs it](repository/layout.svg)

One Go module at the root, `cobranch.dev`, a vanity path that the hub's `go-import` serves. SQL stays SQL: sqlc writes
the stores' queries from `db/queries/` and the seeds' from theirs, checked against the schema in `db/migrations/`, so no
Go file writes a query. The [architecture](architecture.md#stack-and-layout) agreed the planned paths; the README keeps
the full table as the layout grows.

## Continuous integration

Pipeline `ci` runs six tasks side by side, each in a pod of its own, and reports check `Continuous Integration`, which
fails when any does: the check takes as long as its longest task, `chart`, which took about seven and a half minutes on
a busy pool before the tasks restored `main`'s Go caches. Task `build` checks and builds the Go module. `generated`
fails when `go generate` changes the checkout, so the REST and GraphQL stubs match `api/` and the queries match `db/`;
`build` builds the binaries and `version` runs one. Task `lint` runs golangci-lint's standard linters, the house rules'
(errcheck, wrapcheck, contextcheck, sloglint, spancheck, depguard, funlen, gocognit, revive with `use-any`) and gofmt,
then `go vet`. Task `test` runs three times, as `test-database`, `test-servers` and `test-others`, each testing one
group of the packages (`.tekton/scripts/test.sh`) with the race detector against a PostgreSQL sidecar of its own: the
stores' package, whose tests are the longest; the packages that start whole servers (`cmd/cobranch`, the Git server, the
REST API); and every other package. In one task the tests took five minutes, waiting for each other's cores; in three,
on the run of 2026-12-06, the slowest group took two. The sidecar is thrown away with its pod, so it never flushes to
disk (`fsync`, `synchronous_commit` and `full_page_writes` off), and it keeps its data on a memory-backed volume: each
test copies a template database and drops the copy, which wrote 13 GiB of copies, WAL and checkpoints a run to the disk
that every pod of the node shares. The last group fetches kube-apiserver and etcd, checked
against the sums of their releases, for the cluster adapters' tests, which run against a throwaway API server of those
binaries, and with `CI` set a test fails rather than skip when it can't reach its database or that server. A test that
sets up a database
or a Git server of its own runs in parallel with the others: one at a time, the Git server's took four minutes. Go
Cloud's drivers bring the AWS, Azure and Google Cloud SDKs, which each task compiled on a cold cache: its steps kept
about two cores busy and peaked near 2.1Gi (`generated`), 4.3Gi (`lint`) or 2.6Gi (the tests), hence the tasks' limits;
on `main`'s caches the tests' groups peak near 0.6Gi and 1.5Gi, hence their requests, and `others` near 1.6Gi (1.9Gi
cold) but 0.6Gi on average, hence its 1Gi.

Every task starts from `main`'s Go caches, so a run downloads and compiles only what its commit changed. They are six
archives of bucket `arikkfir-cobranch-ci-cache`, `main/go/<cache>.tar.zst`: `mod`, the modules; Go's build caches of the
generators (`generate`), the static binaries (`build`), the tests with the race detector (`race`) and golangci-lint with
`go vet` (`lint`); and golangci-lint's own (`golangci`). No kind of compile reuses another's entries, so each keeps a
cache of its own, and `restore` streams only those its task's steps use, side by side, each unpacking on a core of its
own: `build` restores `mod`, `generate` and `build`, `test` `mod` and `race`, and `lint` `mod`, `lint` and `golangci`,
about 2.7GB each, where one archive of them all held 7.6GB. It dates their entries two hours back; without its archive,
a cache starts from the older `main/go/<cache>.tar.gz`, or cold without that too. zstd
compresses the archives, since gunzip was `restore`'s limit: on a CI node on 2026-12-23,
`race` downloaded in 3 seconds and took gunzip 36 on its one core, where zstd took 5. Unpacked, it took 46 seconds from
gzip and 22 from zstd, which the node's disk now limits. `go vet` runs in golangci-lint's image, whose Go compiled the packages golangci-lint loaded, so it
reuses those compiles. Pipeline `warm` saves the archives: on a push to `main`, task `warm` restores them all, compiles
what `ci` compiles as `ci` compiles it, each step in its task's cache (the generators, the static binaries, the tests
with the race detector, linked but never run, golangci-lint and `go vet`), and saves each again, trimmed to the entries
Go marked as used, which it does by their modification time, and to the modules `go.sum` names, unpacked, without their
zips or test data. A warm-up step that fails costs later runs time, never `main` its images. `ci` only
reads the archives, as a ServiceAccount that can't write them: no pull request changes what `main` and the other pull
requests reuse.

The image builds reuse archives `mod` and `build`. The Dockerfile's build stage keeps Go's module and build caches in
cache mounts, which a developer's Docker daemon keeps between builds. Before task `chart` and task `publish` build the
images, `.tekton/go-cache.Dockerfile` seeds those mounts in their fresh daemon: a build that runs `restore`'s script
with the pod's access token as a build secret, and extracts the two archives straight into them. Alpine's Go reuses the
entries Debian's Go compiled, since both build the static binary with `-trimpath`, which keeps the checkout's path out
of them: on a seeded daemon, image `cobranch`'s Go build compiles only what the commit changed, where it took about four
minutes cold.

**Pipeline ci runs six tasks side by side, each in a pod of its own**

![Pipeline ci runs six tasks side by side, each in a pod of its own](repository/ci.svg)

Every image is pinned to a version, and the steps set `GOMAXPROCS=4`, so their memory doesn’t grow with the node’s CPUs;
each task requests the cores and memory its steps were measured to use. The clone is anonymous: the repository is
public, so the run holds no token. The tasks run as `ci-cobranch-ci`, which may only read `main`’s Go caches.

Task `chart` installs the [chart](https://claude.ai/artifact/LyMHXgSoNQNgHtHNfEjvA8) as an operator would, on a
throwaway kind cluster. A privileged Docker daemon runs beside its steps and listens only on a socket they share. `lint`
lints the chart and validates what it renders, both with a host per workload and with paths on one host. `kind` fetches
kind's release binary, trying again a few times when GitHub fails to answer, and checks it against the checksum its
script pins. `cluster` builds `cobranch`,
`cobranch-console` and `cobranch-back-office` in the daemon, tagged with the commit, while it creates the cluster there,
which needs none of them, then loads them, with the bundled PostgreSQL's image, so its pods never pull. `install` waits
for the migrate Job and every pod, and `test` runs the chart's tests: every server answers with the build's version, the
Console and the Back-office serve their pages and the APIs' URLs, a seeded user clones a repository over HTTPS, pushes
to it and finds the push, and the Git server's SSH Service answers. `upgrade` rolls every pod, and fails if the
generated database password or the SSH host key changed or its migrate Job applied anything; `retest` tests again.
`maintenance` runs the maintenance CronJob once, which must compact the two packs the tests pushed, and `test-compacted`
tests on the compacted pack. Every task clones the commit with one StepAction.

**Task chart builds the images while it creates a throwaway kind cluster, and installs the chart there, in a Docker
daemon beside its steps**

![Task chart builds the images while it creates a throwaway kind cluster, and installs the chart there, in a Docker daemon beside its steps](repository/chart.svg)

Every image is pinned to a version. The cluster’s pods count against the daemon’s resources, not the steps’, and nothing
outlives the run: the clone is anonymous, and the task holds no token and no cloud role.

Pipeline `main` runs on every push to `main`, in a run of its own that waits for no other. Task `publish` builds the
images in a Docker daemon, as task `chart` does, and pushes them to Cobranch's public repository on Artifact Registry,
tagged with the commit's first seven characters, which the binary reports as its version too. Beside it, task
`publish-chart` pushes the commit's chart there at once, as `charts/cobranch` at version `0.0.0-main.<n>.g<short SHA>`,
where `n` counts `main`'s commits up to it, which it fetches without their trees and files, with the short SHA as its
app version, so that its images default to those `publish` pushes. An installation that follows `main` installs
`main`'s newest chart (`>=0.0.0-main.0, <0.0.0`, which only `main`'s charts match) within a minute of the merge; its new
pods wait for their images, which follow a few minutes later, while the old ones serve. Pipeline `warm` runs on the
same pushes, one at a time and only the newest waiting: one that a newer push overtakes while it waits saves nothing.

**Pipeline main publishes every commit’s chart at once and its images beside it; pipeline warm saves main’s Go caches**

![Pipeline main publishes every commit’s chart at once and its images beside it; pipeline warm saves main’s Go caches](repository/main.svg)

The cache bucket is `arikkfir-cobranch-ci-cache`. The repository, the bucket and their grants are `kfirs/infra`’s ([Artifact
Registry](https://cobranch.app/kfirs/infra/blob/main/docs/terraform/gcp.md#user-content-artifact-registry), [buckets](https://cobranch.app/kfirs/infra/blob/main/docs/terraform/gcp.md#user-content-buckets));
ServiceAccount `ci-cobranch-release` and the branches it may run from are `kfirs/infra`’s ([CI
tenants](https://cobranch.app/kfirs/infra/blob/main/docs/designs/ci-tenants.md)). A step of `warm` that fails costs later runs time, never `main` its
images.

A run of `ci`, `main` or `warm` whose pod the cluster took away (a Spot node reclaimed, an upgrade, an eviction) runs
again, up to twice, while its check stays pending, so a merge queue entry keeps its place ([Octomaton's disruption
reruns](https://github.com/arikkfir-org/octomaton#pipeline-settings)). No task retries: Tekton leaves a failed attempt's
sidecars running, and `publish`'s privileged Docker daemon would hold its 2 CPUs and 3Gi on a node until the run is
pruned.

## Releases

A version is a [GitHub release](https://github.com/arikkfir-org/cobranch/releases), as Octomaton's are: tag `v1.2.3` on
a commit of `main`, title `1.2.3`, GitHub's generated notes and a link to the chart's guide at the tag,
`https://github.com/arikkfir-org/cobranch/blob/v1.2.3/chart/cobranch/README.md`. Publishing the release creates the tag,
which runs pipeline `tag`; a draft has no tag and does nothing. `tag` refuses a tag that isn't `vX.Y.Z`, a commit that
isn't on `main` and one whose chart doesn't default to the images published here, waits up to 15 minutes for `main`'s
images of the commit, adds `1.2.3` to each, and only then packages the commit's chart at `1.2.3`, its app version the
same, and pushes it beside them as `charts/cobranch`. So one version names the chart and every image it runs, and an
operator installs it with nothing else: Git's packs live in the chart's database by default, and `blob.url` names a
bucket only for an installation that wants one ([Git object storage](git-object-storage.md#choosing-an-adapter)):

```bash
helm install cobranch oci://me-west1-docker.pkg.dev/arikkfir/cobranch/charts/cobranch --version 1.2.3 \
  --namespace cobranch --create-namespace
```

**A version retags main’s images of a commit and publishes the chart at that version**

![A version retags main’s images of a commit and publishes the chart at that version](repository/tag.svg)

The tag’s rights are `kfirs/infra`’s: `ci-cobranch-release` admits `main` and `v*` tags ([CI
tenants](https://cobranch.app/kfirs/infra/blob/main/docs/designs/ci-tenants.md)). The repository keeps every tagged version ([Artifact
Registry](https://cobranch.app/kfirs/infra/blob/main/docs/terraform/gcp.md#user-content-artifact-registry)).

The images are `main`'s, retagged, so the binary reports the commit's short SHA, and `helm test` checks that every
server answers with the same version rather than with the chart's. A tag runs `main`'s `.octomaton.yaml` and `.tekton/`,
and its steps run `main`'s scripts against the tagged commit's chart, so no tag can carry a pipeline without the check.

## Checks

`Docs` composes `docs/cobranch/` with the other repositories' layers and fails on a broken link (the [docs site
composition](../../hub/designs/docs-site-composition.md)). `Linear` and the AI review are tooling's: [check
Linear](../../tooling/designs/linear-check.md) and the [pull request reviewer](../../tooling/designs/pr-reviewer.md).
The ruleset is `kfirs/infra`'s [root github](https://cobranch.app/kfirs/infra/blob/main/docs/terraform/github.md).

**Three required checks admit a pull request to the merge queue**

![Three required checks admit a pull request to the merge queue](repository/checks.svg)

A missing check blocks the merge queue and never merges unchecked; the admin bypass remains the owner’s.

## Decisions

| Decision | Why | Rejected |
| --- | --- | --- |
| One repository for every part of Cobranch | A change across the API, the web apps, the chart and the docs is one reviewed pull request, tested and released at one version | A repository per component, whose versions must be matched |
| One Go module at the root, `cobranch.dev`, a vanity path that cobranch.dev serves | One `go.mod` and one version of each dependency; the path outlives the repository's host and name | A module per workload; the GitHub path, which a move or a rename breaks |
| One binary, a subcommand per workload | Every workload runs the same build at one version, and the chart picks the subcommand | A binary per workload |
| Created by hand, then imported by `infra` | The owner created it with its license and pushed the first designs to `main`; the import gives it the organization's settings and ruleset, and every later change comes through a pull request | Waiting for `infra` to create it |
| Public, under the MIT License | Cobranch is a product anyone may install, and its source is open with it | Internal until a license was chosen |
| An anonymous clone | A public repository needs no token, so the run holds none | Octomaton's installation token |
| golangci-lint from the first commit | The house rules' linters hold from the first line, instead of a cleanup later | Adding them later |
| Six tasks side by side, each sized as measured | The check takes as long as its longest task, about seven and a half minutes on cold caches, instead of the sum of seven steps (10 to 17 minutes); requests below what the steps used let runs pack onto one node, where the same step ran two to three times slower | One pod for every Go step, sharing one cold cache but adding up their times |
| The Git server's and the stores' tests in parallel | Each sets up a database, and the Git server's a server and clones, which in order took four and two minutes; each test's state is its own, and subtests that share their parent's still run in order | Running them in order |
| The tests in three groups, each in a pod of its own | In one pod the packages' tests waited for each other's four cores and took five minutes, the stores' package alone three; side by side, the slowest group takes two. The groups are named in one script, and a new package joins `others` by itself | One pod with more cores, which would take a whole node; a group per package, whose pods would each restore the caches |
| kind's release binary, checked against its pinned checksum | The same assurance as its module's checksum, without compiling kind in every run | `go install` from its module |
| A disrupted run runs again; no task retries | Octomaton reruns a run the cluster disrupted, keeping a merge queue entry's place; a Tekton retry leaves the failed attempt's sidecars running | Tekton's `retries` |
| The chart installed on kind in every run | Each pull request proves the install and the upgrade end to end, on a cluster nobody else uses, and a failure shows the pods' events and logs | A namespace on a shared cluster, which would need its credentials and outlive a failed run |
| A version retags `main`'s images of the commit | A version is the very image `main` published, with no second build to diverge, in seconds | Rebuilding at the tag, so the binary reports the version |
| The chart beside the images, in repository `cobranch`, as OCI | One public repository, one grant and one cleanup for all of Cobranch's releases; Helm installs OCI charts directly | GitHub's container registry; a chart repository's `index.yaml` in a bucket |
| One version, `1.2.3`, for the chart, its app version and the image tags; `v1.2.3` for the Git tag | A chart's version is SemVer without the `v`, and the chart's images default to its app version, so the images carry the same string | Octomaton's `v1.2.3` image tags, a second spelling beside the chart's |
| `tag` runs `main`'s scripts on the tagged commit's chart | A tag can name any commit; only `main`'s files are reviewed | Running the tagged commit's checkout |
| `main`'s chart of every commit, published at once, beside its images' build, at `0.0.0-main.<n>.g<short SHA>` | An installation that followed `main`'s head in Git rolled out each merge before its images were there, and a commit whose build a newer push overtook never got them, holding the rollout until its migrate Job's deadline. Every commit now builds its images, so a new chart's pods wait only the few minutes until they are pushed, and the chart is in the registry within a minute of the merge, where after the images it took 3.5 to 7 minutes. The version grows with `main`'s history, so the newest chart is the newest commit; as a prerelease of `0.0.0` it sorts below every version, and Helm installs it only when asked | A Git ref that the pipeline moves, which takes write access to the repository; a chart tag that moves, which a build that finished late could move back; the commit's time as the version, which two merge queue groups can share; the chart once its images are pushed, which spared a rollout the wait for them but delayed every one by the build |
| Every push to `main` runs `main` at once, and the Go caches' warm-up is pipeline `warm`, one push at a time | Every commit's chart names its images, so every commit builds them; a run that waited for the one before it, warm-up included (5 to 13 minutes), held a merge's chart up to 14 minutes. Only the newest commit's caches matter, and two saves at once would race | One pipeline, one push at a time, whose warm-up held the next merge's chart; the chart in a pipeline of its own, whose pushes that a newer one overtook would publish charts whose images were never built |
| `main`'s commits counted from a fetch without their trees and files | `git rev-list --count` reads commits alone, which come in a second or two; a full fetch of `main`'s history, files and all, grows with the repository and took tens of seconds | The commit's time, or a counter kept elsewhere, as the version: a change of the version scheme |
| `main`'s Go caches in a bucket, which `main` alone writes | Every task downloaded its modules and compiled everything, image `cobranch`'s build in task `chart` longest of all; with many pull requests at once, those runs filled the CI pool. Only `main`'s warm-up writes the archives, so no pull request can change what the others reuse, and a commit compiles only what it changed since `main` | Each pull request's caches too, as Octomaton keeps, worth it if a pull request's own pushes come to dominate; no cache, which left the check at seven and a half minutes |
| The image builds' caches seeded by a download inside a build | The archive streams straight into the daemon's cache mounts, with the token as a build secret, and the Dockerfile stays as a developer builds it; alpine's Go reuses what Debian's compiled, so archive `build` serves task `build` and both image builds | Sending the extracted caches as a build context, which took four minutes for 6GB; building the binary outside Docker and copying it in, which would leave the Dockerfile untested |
| An archive per kind of compile, each task restoring its own | One archive of every cache took each task 70 to 150 seconds to unpack, 7.6GB through one core, longer than its compiles; each kind of compile reuses only its own entries, so a task needs about a third of them, and unpacks them side by side | One archive, sharded for parallel unpacking, which still writes all 7.6GB to every task's node; uncompressed archives, which trade unpacking for downloading the same 7.6GB |

## Security and failure modes

- Any branch's pull request runs its own `.octomaton.yaml` and `.tekton/`, its `ci` as ServiceAccount `ci-cobranch-ci`,
  whose one Google Cloud role reads bucket `arikkfir-cobranch-ci-cache`, and with no GitHub token. Octomaton ignores
  forks, so a stranger's pull request runs nothing.
- Only `ci-cobranch-release`, which runs from `main` and `v*` tags alone, writes `main`'s Go caches, which every run and
  every image build trusts; `ci-cobranch-ci` can only read them. The caches hold nothing
  secret, and the image builds get the access token as a build secret, which no layer keeps.
- A missing, unreadable or corrupt archive leaves its cache cold, never the run failed; a save that fails keeps the last
  one, and without a push to `main` it expires after 14 days.
- Task `chart`'s Docker daemon runs privileged, which `ci-cobranch` admits; it listens only on a socket its steps share,
  and its run holds no token either.
- Without CI tenant `ci-cobranch`, Octomaton refuses every pipeline on the repository, and its pull requests can't pass
  the required checks; without the docs grants of `kfirs/infra`'s root `gcp`, check `Docs` and `docs-publish` fail for want of their roles.
- A missing check blocks the merge queue and never merges unchecked; the admin bypass remains the owner's.
- Anyone with write access can push a `v*` tag, which releases, but only a commit of `main`: `tag` refuses any other,
  and `ci-cobranch-release` refuses any ref but `main` and `v*`.
- A tag on a commit whose build failed finds no images and fails after 15 minutes; re-run `main`, then `tag`.
- A commit whose build fails still has its chart, published beside the build: an installation that follows `main`
  rolls it out, and its new pods wait for images that never come, so its migrate Job fails at its deadline (10
  minutes), while the old pods serve. Re-run `main`, or merge the fix, whose chart supersedes it.
- A commit from before releases is refused at once: its chart's images default to Docker Hub's names, so its version
  would install images nobody tagged.
- A tag moved to another commit moves the version's image tags and overwrites its chart. Don't; cut the next version.

## Rollout

**Rolled out in three steps, each repository doing its part**

![Rolled out in three steps, each repository doing its part](repository/rollout.svg)

Both are merged: before `ci-cobranch` existed, Octomaton refused every pipeline on the repository, and before infra’s
grants applied, check Docs failed for want of its roles.

[arikkfir-org/infra#90](https://github.com/arikkfir-org/infra/pull/90) and
[arikkfir-org/delivery#86](https://github.com/arikkfir-org/delivery/pull/86) carry steps 2 and 3. The next push to
`main` after them publishes `docs/cobranch/`.

## Open questions

| Question | Status | Where it stands |
| --- | --- | --- |
| Module path | Decided | `cobranch.dev`, decided on 2026-10-30 with the rename from DevHub ([ENG-221](https://linear.app/arikkfir/issue/ENG-221)); the hub's `go-import` serves it, as it serves Octomaton's `octomaton.dev`. The GitHub path held until then, so 0.0.1 keeps it |
| CI for the rest | Decided | The web apps, the chart and the SDKs add steps to `ci`'s tasks or join their steps, decided on 2026-10-27: `lint` runs golangci-lint and the web linters, `test` both suites. Installing the [chart](https://claude.ai/artifact/LyMHXgSoNQNgHtHNfEjvA8) on a throwaway cluster is task `chart`, of its own since its daemon runs privileged |

Cobranch is a Kfirs project, created by Arik Kfir.

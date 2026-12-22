# Cobranch run artifacts

**Status**: Agreed 2026-12-21 · [ENG-499](https://linear.app/arikkfir/issue/ENG-499) · Adds to [jobs](jobs.md) · Three pull requests: the store and the API ([397](https://github.com/arikkfir-org/cobranch/pull/397), built), the `artifacts` key and the sidecar that uploads (built), a job that takes (built) · [ENG-500](https://linear.app/arikkfir/issue/ENG-500): a delivery takes ([400](https://github.com/arikkfir-org/cobranch/pull/400), built) · [ENG-514](https://linear.app/arikkfir/issue/ENG-514): a job names an artifact's retention ([408](https://github.com/arikkfir-org/cobranch/pull/408)) · [ENG-506](https://linear.app/arikkfir/issue/ENG-506): [limits](#limits) on what an organization and the installation keep

A job names directories to keep. When its run ends, Cobranch keeps each as a **run artifact**, and another job of the same commit takes it by name: its run waits for the run that keeps it. A run artifact carries files from one job to the next: it is kept for a day, or for the [retention its job names](#retention), and a job copies what must last to lasting storage. A delivery's [image root](image-delivery.md#an-image-a-job-kept) takes one too, and holds it for as long as an environment publishes from it.

"Artifact" alone already names [agents' documents](artifacts.md), so only the YAML key is `artifacts`; everything else says run artifact.

```mermaid
flowchart LR
  subgraph keeper[Run of job build]
    main[Job's containers<br/>write /app/node_modules] --> sidecar[Cobranch's sidecar<br/>tars the directory]
  end
  sidecar -- 1 register name and size --> api[REST server]
  api -- 2 signed URL, or none --> sidecar
  sidecar -- 3 PUT the archive --> store[(Object store<br/>blob.url)]
  sidecar -. 3 or through the API .-> api
  ctrl[Controller] -- 4 run ended: archive whole? --> store
  ctrl -- keeps or deletes --> rows[(run_artifacts)]
  taker[Run of job e2e<br/>same commit] -- 5 takes node_modules --> api
  person[Person, agent, Console] -- downloads --> api
  maint[Maintenance] -- 6 deletes what was kept a day ago --> store
```

| Step | Part | State |
| --- | --- | --- |
| 1 to 3 | Register and upload routes, signed or streamed | Built |
| 1 to 3 | The `artifacts` key, the sized volume, the check and the sidecar that tars and uploads | Built |
| 4 | The controller keeps or deletes as the run ends | Built |
| 5 | A job takes an artifact, and its run waits for the run that keeps it | Built |
| 5 | A delivery's image root takes an artifact, and holds it while an environment publishes from it | Built |
| 6 | Maintenance's expiry | Built |
| | List and download: REST, GraphQL, MCP | Built |
| | The Console's Artifacts card on the run page, each artifact a link to its archive (Figma screens `Run · Artifacts` and `Run · Artifacts · Dark`) | Built |

## In `cobranch.yaml`

The [guide](../guides/run-artifacts.md) shows two whole jobs.

```yaml
jobs:
  build:
    artifacts:
      - source: /app/node_modules   # a directory; Cobranch mounts an empty volume there, unless it is in the workspace
        size: 2Gi                   # optional: the volume's size
        name: node_modules          # optional: the last part of source
        saveOnFailures: false       # optional: keep it when the run fails too
        retention: 72h              # optional: how long it is kept
        required: true              # optional: fail the run when it can't be kept
  e2e:
    artifacts:
      - artifactName: node_modules  # an artifact another job of this file keeps; this run waits for its run
        target: /app/node_modules   # a directory; Cobranch mounts a volume there that holds its files
        required: true              # optional: fail the run when no run kept it
```

| Key | Default | Checked as the file is pushed |
| --- | --- | --- |
| `source` | Required | An absolute, clean path; not `/`, `/workspace` itself or a path that starts `/cobranch`; not in another item's `source` |
| `name` | The last part of `source` | An artifact's name; one keeper per name among the file's jobs |
| `size` | `jobs.artifacts.defaultSize` | A size such as `2Gi`; more than `jobs.artifacts.maxSize` fails the run as it starts, since the installation's settings aren't the file's |
| `saveOnFailures` | `false` | `true` or `false` |
| `retention` | `jobs.artifacts.retention` | A duration such as `72h`, of `1h` at least; more than `jobs.artifacts.maxRetention` refuses the file, naming the longest |
| `required` | `true` | `true` or `false` |
| `artifactName` | Required, to take | An artifact that another job of the file keeps: not one no job keeps, and not the job's own |
| `target` | Required with `artifactName` | As `source`; not in another item's `source` or `target` of the job, nor around one |
| `required` (taking) | `true` | `true` or `false` |

Only a pod's or a script's job has artifacts. A job keeps some and takes others. A job takes an artifact once. Two more checks cover the file's jobs together, each naming the line of a take: a job that takes needs permission `repo.read`, which its run's token downloads with, and no job may wait for itself through what jobs take (`a` takes from `b`, `b` from `a`).

## Retention

```mermaid
flowchart LR
  file["/cobranch.yaml<br/>retention: 72h"] -- "pushed: 1h to the longest,<br/>or the file is refused" --> def[(The run's job,<br/>as its commit declared it)]
  def -- "registered: the server reads it,<br/>never the caller" --> row[("run_artifacts<br/>retention_seconds")]
  row --> sweep{Maintenance}
  sweep -- "a delivery holds it" --> kept[Kept]
  sweep -- "its retention, or the<br/>installation's, has passed" --> gone[Deleted]
```

- **Each artifact has its own.** `retention` under a kept artifact says how long it is kept, counted from when its run registered its archive, as its job's containers ended: the check's registration before they start doesn't count, so a job that runs for longer than its artifact's retention still keeps it that long. Without one it is the installation's, `jobs.artifacts.retention`, a day.
- **Within the installation's bounds.** At least `1h`, so that the jobs and deliveries of the same commit that take it have started before it goes. At most `jobs.artifacts.maxRetention`, which is `jobs.artifacts.retention` itself until the operator sets a longer one: a job shortens freely, and keeps for longer only where the installation says it may. A file that asks for more is refused as it is pushed, at the artifact's line, with the longest: the Git server has the setting, unlike a volume's size, which only the controller knows.
- **The file decides, not the caller.** The server reads an artifact's `retention` and `saveOnFailures` from the run's job as its commit declared it, when the run registers the artifact, and refuses a name the job doesn't keep. A script that calls the API with its run's token gets what its file says. A longest that was shortened since the file was pushed applies then.
- **The installation's stays the installation's.** An artifact whose job names none records none, and expires by `jobs.artifacts.retention` as it stands at each sweep, so a changed setting reaches the artifacts already kept. With `0s` those are kept for ever, and only the artifacts that name a retention expire.
- **A delivery's hold comes on top.** An artifact [a delivery uses](#taking-a-delivery) is kept while it does, whatever its retention, and expires by it once the environment lets go.
- **Shown.** REST's and GraphQL's artifact answers `expiresAt`, absent or null while a delivery holds it and where nothing expires it, and `held`. The MCP tools answer the same, and the run's Artifacts card says "expires in 23 h" or "kept while delivered" on each row.

## Limits

Two optional limits bound the bytes of run artifacts, both among the installation's [quotas](quotas.md): what one organization keeps, and what all of them keep together. Neither is set by default, so an upgrade caps nothing.

```mermaid
sequenceDiagram
  participant R as Run (its own token)
  participant A as REST server
  participant D as PostgreSQL
  R->>A: POST …/runs/7/artifacts {name, sizeBytes}
  A->>D: the limits that apply to the organization
  A->>D: begin
  A->>D: lock the organization's limit, then the installation's
  A->>D: sum run_artifacts, but this run's artifact of that name
  alt the sum and sizeBytes fit both limits
    A->>D: insert or replace the row, commit
    A-->>R: 201 {uploadURL}
  else over one
    A->>D: roll back
    A-->>R: 409 limit.run_artifacts, or limit.run_artifacts_total
  end
```

| Limit | Chart value | Back-office | One organization's own | Default |
| --- | --- | --- | --- | --- |
| An organization's run artifacts | `limits.runArtifactsPerOrganization`, such as `20Gi` | Settings, "Run artifacts per organization" | Yes: Organizations, Limits, or `PATCH /v1/orgs/{org}/limits` `{"runArtifacts": …}` | None |
| The installation's run artifacts | `limits.runArtifactsTotal`, such as `200Gi` | Settings, "Run artifacts in all" | No | None |

- **Resolved as every quota is.** An organization's own limit, else the chart's value, which locks the Back-office's setting, else the Back-office's, else none. `0` caps nothing. Each registration reads the limits, so a change applies to the next one.
- **Checked where the size is declared,** as the run registers the artifact, in the transaction that records it. The transaction takes the organization's lock for the limit, then the installation's, both transaction-scoped advisory locks as the other quotas take, and sums under them, so two registrations at once can't both fit on one sum. It runs in the organization's scope, and in every organization's when the installation has a limit, since that sum spans them.
- **What counts** is every row of `run_artifacts`: the archives kept, those a delivery holds, and those a running run registered and hasn't settled, each at its registered size. A registration replaces its own row, so the sidecar's real size takes the place of the check's one byte, and a smaller archive registered again is weighed for what it is.
- **The size is the registered one,** which is the stored one for whatever is kept: the controller deletes an archive that isn't the size its run registered, and its row with it.
- **Room comes back when a row goes:** when the controller forgets a failed run's artifact, and when maintenance deletes an expired one, each hour. An artifact past its retention counts until that sweep; one a delivery holds counts for as long as it is held.
- **What exists stays.** A limit lowered below what an organization keeps deletes nothing: it refuses the next registration until enough has expired.
- **The refusal** is 409 `application/problem+json` with code `limit.run_artifacts` or `limit.run_artifacts_total`, the organization's first when both are crossed, and a detail that says what is kept, what the archive adds and the limit: `This organization keeps 9 GiB of run artifacts, and this one adds 2 GiB: over its limit of 10 GiB. It wasn't kept; artifacts make room as they expire, and an administrator can raise the limit.`
- **What the job sees.** The sidecar says the detail in its log and, for a `required` artifact, as its termination message, so the run fails with `keeping its artifacts failed: artifact image wasn't kept: registering it: 409 Conflict: This organization keeps …`. The other artifacts of the run are still tried. For `required: false` it is a line in the log.
- **Before the job runs.** The check's registration of one byte is weighed too, so a run whose organization, or installation, is already at its limit fails in its first half minute, with the same detail as the run's reason: `this run can't keep its artifacts: registering it: 409 Conflict: …`. The check asks with one byte, not with the artifact's `size`: that is its volume's size, or its archive's bound in the workspace, the most it could hold, and a run that would have fitted would be refused.
- **Shown.** `GET /v1/orgs/{org}/usage`, GraphQL's `Organization.usage` and MCP's `get_organization_usage` answer `runArtifacts`, the bytes against the limit that applies, to anyone with `org.read`, and the Console's Settings, Usage shows it as a third meter. The Admin API's organizations each carry `runArtifacts` the same way, `GET /v1/orgs/{org}/limits` the organization's own, the installation's and the one that applies, and `GET /v1/settings` both of the installation's limits. No route answers the bytes all organizations keep together: the refusal says them.
- **Live.** Trigger `notify_changes` on `run_artifacts` names the run's organization on every registration, settlement and expiry, so an open Usage page redraws its meter as artifacts come and go. The table has no `org_id`, so function `notify_run_artifact_changes` reads it from the run.

The Console's Run artifacts meter is the Meter that Figma's `Settings · Usage` draws in its limits card, between Git data and Artifact storage. Each pair below is Figma's card, then the Console's stylesheets drawing the page's own markup, at the card's width in a 1440 wide page. Figma's card also draws meters the Console has no limit for yet, and writes sizes as GB where the Console writes GiB, as it did before this meter.

[![Settings, Usage's limits card, light: Figma, then the Console](run-artifacts/usage-limits-light.png)](run-artifacts/usage-limits-light.png)

[![Settings, Usage's limits card, dark: Figma, then the Console](run-artifacts/usage-limits-dark.png)](run-artifacts/usage-limits-dark.png)

The Back-office, whose Organizations and Settings pages Figma has no screens of, shows the organizations' column and an organization's own limit, then the installation's two settings, the total locked by the chart's value:

[![The Back-office's organizations, with Acme's limits open](run-artifacts/back-office-organizations.png)](run-artifacts/back-office-organizations.png)

[![The Back-office's settings, with both run artifacts limits](run-artifacts/back-office-settings.png)](run-artifacts/back-office-settings.png)

## Keeping: the pod

```mermaid
sequenceDiagram
  participant K as Check (init container)
  participant J as Job's containers
  participant S as Sidecar cobranch-artifacts
  participant A as REST server
  participant O as Object store
  K->>A: register the first required artifact, 1 byte
  K->>O: connect, where the store signs
  Note over K: fails the pod here, before the job runs
  J->>J: write into the volume at source
  Note over J,S: the job's containers end, Kubernetes sends the sidecar TERM
  loop each artifact
    S->>S: tar the directory once, to count its bytes
    S->>A: register name and size
    S->>O: tar it again, into the PUT
  end
  Note over S: tries them all, then exits 1 when a required one wasn't kept
```

- **A volume per artifact.** A generic ephemeral volume of the artifact's size, of StorageClass `jobs.artifacts.storageClass`, mounted at `source` in every container of the job, and read-only at `/cobranch-artifacts/<name>` in the sidecar. Kubernetes makes its claim with the pod and deletes it with the pod. The pod's `fsGroup` lets the job's user write there.
- **None for a `source` in the workspace** ([ENG-551](https://linear.app/arikkfir/issue/ENG-551)). A volume at `/workspace/docs` would hide the checkout's `docs`, and a job that only keeps files of its commit would need a container to copy them. The sidecar holds the workspace, as every container does, and archives the directory there once the job's containers end: what the commit held and what the job left. It opens the workspace as a root and the directory inside it, so a link of the checkout that leads out of the workspace is refused, never followed into the sidecar's own files. No volume holds such an artifact to its size, so the sidecar does: an archive larger than `size` isn't kept.
- **The check** is init container `cobranch-artifacts-check`, after the checkout, in the pod of every job that keeps an artifact; it does nothing when none is required. It registers the first required artifact with a size of one byte, which the sidecar registers again with the real one, and connects to the host of the upload URL it is answered. It tries for 30 seconds, since a pod can start a moment before its run is `running`, and uploads nothing: it proves the network path from a job pod, not the store's permissions.
- **The sidecar** is `cobranch-artifacts`, a native sidecar (an init container that restarts) of Cobranch's own image, and so a step of the run with its own log. It waits for TERM, which Kubernetes sends once the job's containers end, whether they succeeded or failed.
- **Two passes.** Registration takes the archive's exact size, so the sidecar tars each directory into a counter, then again into the upload: no archive is held in memory or on disk. It follows no symlink: a link is archived as a link. Each entry carries its owner and mode, and the directory itself comes first, for its own.
- **The sidecar runs as root,** with every capability dropped but `DAC_OVERRIDE`, so it reads what any container of the job wrote, as any user and with any mode: a build as root writes files only root reads ([ENG-516](https://linear.app/arikkfir/issue/ENG-516)). Its mounts of the artifacts are read-only. Where the job namespaces enforce Pod Security level `restricted`, which refuses root, it runs as the pod's user, and a file that user can't read fails the artifact, saying the level is why.
- **The grace period** is the run's timeout: Kubernetes kills a sidecar that outlives it, and nothing shorter is known to be enough for an upload. Cobranch deletes a pod with the usual 30 seconds, so a cancelled run's pod doesn't linger.
- **A failed sidecar fails the run.** Kubernetes counts a sidecar's exit for nothing, so the controller reads it: a pod that succeeded whose sidecar exited non-zero is a failed run, "keeping its artifacts failed: artifact image wasn't kept: its directory is empty": the sidecar leaves which artifact and why as its termination message, and the run's reason carries it. A job's own failure is still the reason when both fail.
- **`required: false`** makes nothing about that artifact fail the run: an empty directory or a failed upload is a line in the sidecar's log.

## Taking: the run waits

```mermaid
sequenceDiagram
  participant B as Run of build (keeps image)
  participant C as Controller
  participant E as Run of e2e (takes image)
  participant R as Restore (init container)
  participant A as REST server
  Note over B,E: one push queues both runs, for the same commit
  C->>E: claim
  C->>C: latest run of build at this commit? running
  C->>E: stays queued 5 seconds more: "waits for run #4 of job build, which keeps artifact image"
  B->>A: upload image
  Note over B: ends succeeded
  C->>B: keep image, then succeeded
  C->>E: claim
  C->>C: build's run #4 succeeded and kept image, 180 MB
  C->>E: start its pod, with a volume of 180 MB, a tenth more and 64 MiB at target
  R->>A: GET …/runs/4/artifacts/image/content, the run's own token
  A-->>R: the tar, or a 302 to the store's signed URL
  R->>R: unpack into the volume
  Note over E: the job's containers start, with the files at target
```

**No new state and no new table.** A taker is an ordinary queued run. Each time the controller claims it, it looks up, for each artifact it takes, **the latest run of the keeping job at the taker's own repository and commit**, and that run alone decides:

| The keeper's latest run at the commit | `required: true` | `required: false` |
| --- | --- | --- |
| Waiting, queued or running | The taker stays queued and looks again in 5 seconds; its reason, and its annotation's summary, say "waits for run #4 of job build, which keeps artifact image" | The same: it waits |
| Succeeded, and kept the artifact | The taker starts, and takes it from that run | The same |
| Succeeded, and kept none of that name (its directory was empty, its upload failed, or it expired) | The taker fails without a pod: "it takes artifact image, and run #4 of job build kept none" | The taker starts, its directory empty |
| Failed or cancelled, superseded included | Fails without a pod: "it takes artifact image, and run #4 of job build failed" | Starts, its directory empty |
| None: the job didn't run for this commit (its trigger didn't match the event) | Fails without a pod: "it takes artifact image, and job build has no run of this commit" | Starts, its directory empty |

- **The same commit's run** is found by repository, commit and job name, not by the event: a push and a manual run of the same commit share artifacts.
- **`main` finds its candidate's artifacts.** `main`'s tip is a commit the [merge queue](merge-queue.md) tested as a candidate, and landed only once every run on it had ended. A job or a delivery on `main` takes what the candidate's runs kept for that commit, while it hasn't expired.
- **A rerun** of the taker takes from the keeper's latest run at that moment. A rerun of the keeper is the latest run from the moment it is queued, so takers still queued wait for it, and a taker that already started keeps what it took.
- **A failed keeper never feeds a taker,** even where `saveOnFailures` kept the artifact: that is for people to read, and a job that takes it would build on a failed job's output.
- **The restore** is init container `cobranch-artifacts-restore` of Cobranch's own image, after the checkout and the keeping check, and so a step of the run with its own log. It gets the list of what to take (each with the keeper's run number) in a variable of its own, downloads each archive from the read route with the run's token, and unpacks the stream straight into the volume: no archive is held in memory or on disk. A run that takes none has no such container.
- **A volume per taken artifact,** as for a kept one: ephemeral, of `jobs.artifacts.storageClass`, sized as the archive, a tenth more and 64 MiB for the file system's own, mounted at `target` in every container of the job. The job may write there; nothing uploads it again, since the uploading sidecar mounts only what the run keeps.
- **Unpacking stays inside `target`.** Every entry is written through an `os.Root` of the directory, which refuses an absolute name, a name that climbs out with `..`, and a name that passes through a link that leaves the directory. A link is restored as a link, pointing wherever it pointed. An entry that is no file, directory or symlink (a hard link, a device) is refused. 
- **Owners and modes are restored.** The restoring container runs as root, with every capability dropped but `CHOWN`, `DAC_OVERRIDE` and `FOWNER`, and gives each entry, and `target` itself, the owner and mode its keeper wrote: a taker finds what the keeper left. Under `restricted` it runs as the pod's user, and the files are that user's, with their modes. A delivery's pod, which is never root, unpacks the same way.
- **A failed restore fails the run before its containers start,** when the artifact is required, with the reason as the step's last log line. For `required: false` the step says so and goes on.
- **A job's definition names what it takes:** `takes` in REST and GraphQL, each with the job that keeps it, and the Console's Definition card shows it as the file writes it.
- **Reading needs no new rule.** The read route answers whoever holds `repo.read` on the repository, and a job's token holds it by default. The file check refuses a taker whose `permissions` leave it out, so the token reads the keeper's run with the permission the job declared and nothing wider.

## The Console

A run's page shows an Artifacts card under its Steps card when the run kept any: a row per artifact, a link that downloads its archive, its size in the link's title, with [when it expires](#retention) at its end: "expires in 23 h", or "kept while delivered" while a delivery holds it, and nothing where the installation keeps it. The card is a Card of Step rows in their Definition variant with the archive icon (`.step-row.step-row-quiet`), the expiry in the row's Duration (`.step-row-time`): no new component. Figma's screens are `Run · Artifacts` and `Run · Artifacts · Dark`; each pair below is Figma, then the Console's stylesheets drawing the card's markup, at 1440 wide.

[![The run page's Artifacts card, light: Figma, then the Console](run-artifacts/run-artifacts-light.png)](run-artifacts/run-artifacts-light.png)

[![The run page's Artifacts card, dark: Figma, then the Console](run-artifacts/run-artifacts-dark.png)](run-artifacts/run-artifacts-dark.png)

## Taking: a delivery

An [image root](image-delivery.md#an-image-a-job-kept) whose `source` is `{artifact: <name>}` takes the artifact as a taker job does: from the latest run of the keeping job at the delivery's commit, by the same rule (`runner.Keeper.Standing`), waiting while that run runs and failing with its reason when it gives none. A [bucket root](bucket-delivery.md#the-artifact) takes its files' artifact the same way. Terraform, Kubernetes and Helm roots take none yet.

```mermaid
flowchart LR
  run[Run #4 of ci/image<br/>keeps image] --> rows[(run_artifacts)]
  ctrl[Controller] -- latest run at the commit --> rows
  ctrl -- records run #4 --> plan[(deliveries.images)]
  pod[Root's pod] -- downloads with the delivery's token --> api[REST server]
  env[(environments.images_delivery_id)] --> plan
  maint[Maintenance] -- skips what a running delivery,<br/>or an environment's last, recorded --> plan
```

- **The pod restores it itself.** `cobranch image` downloads and unpacks the archive, with the restore's code, into a volume sized as a taker's, the first time it reads the image: a look at tags that are in place downloads nothing.
- **The hold.** The expiry query leaves out an artifact that a delivery's plan records (by repository, run number and name) while that delivery hasn't ended, or is the one a living environment's images or files were last published by. It is computed at each sweep from those rows; the artifact's row carries nothing. An environment that publishes from another delivery, or is torn down, lets go, and the artifact expires by [its retention](#retention), as any other. Function `run_artifact_held` is the hold, for the sweep and for the APIs' `held` alike.

## The store and the API

An artifact is one tar archive in the installation's object store (`blob.url`), at `run-artifacts/<repository>/<run>/<name>.tar`, and one row of `run_artifacts` (run, name, size, `save_on_failures`, `kept`). The tar is Cobranch's own: a developer names a directory and gets a directory.

```mermaid
sequenceDiagram
  participant R as Run (its own token)
  participant A as REST server
  participant S as Object store
  participant C as Controller
  R->>A: POST …/runs/7/artifacts {name, sizeBytes}
  alt the store signs URLs (S3, GCS, Azure)
    A-->>R: 201 {uploadURL}
    R->>S: PUT uploadURL
  else it signs none (PostgreSQL)
    A-->>R: 201, no uploadURL
    R->>A: PUT …/artifacts/node_modules/content
    A->>S: write, a chunk at a time
  end
  Note over R,C: the run ends
  C->>S: size of the archive?
  alt whole, and the run succeeded or saveOnFailures
    C->>C: kept = true
  else
    C->>S: delete
    C->>C: delete the row
  end
```

| Route under `/v1/orgs/{org}/repos/{repo}/runs/{number}` | What | Who |
| --- | --- | --- |
| `POST /artifacts` | Registers an artifact the run's job keeps, with the job's `saveOnFailures` and `retention`, or again with another size; answers `uploadURL` where the store signs, or 409 when [a limit](#limits) leaves it no room | The run's own token, while it runs |
| `PUT /artifacts/{name}/content` | Takes the archive where the store signs none | The same |
| `GET /artifacts` | The artifacts the run kept | `repo.read`, visitors of a public repository included |
| `GET /artifacts/{name}` | One, with `downloadURL` where the store signs | The same |
| `GET /artifacts/{name}/content` | The archive: 302 to a signed URL, or the bytes | The same |

GraphQL's `Run.artifacts` lists them, and the MCP server's `list_run_artifacts` and `get_run_artifact` are the two reads. A name is a file name of up to 100 letters, digits, dots, dashes and underscores.

| Setting | Chart value | Default |
| --- | --- | --- |
| `COBRANCH_JOBS_ARTIFACTS_MAX_SIZE` (REST and GraphQL servers) | `jobs.artifacts.maxSize` | `10Gi`; a store may take less in one PUT, as S3 takes 5 GiB |
| `COBRANCH_JOBS_ARTIFACTS_DEFAULT_SIZE`, `COBRANCH_JOBS_ARTIFACTS_MAX_SIZE` (controller) | `jobs.artifacts.defaultSize`, `maxSize` | `1Gi`, `10Gi`: a volume's size, or the bound of an archive from the workspace, when its job names none, and the most a job may ask for |
| `COBRANCH_JOBS_ARTIFACTS_STORAGE_CLASS` (controller) | `jobs.artifacts.storageClass` | The cluster's default StorageClass |
| `COBRANCH_JOBS_ARTIFACTS_RETENTION` (maintenance, the REST, GraphQL and Git servers) | `jobs.artifacts.retention` | `24h`; `0s` keeps them |
| `COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION` (the same) | `jobs.artifacts.maxRetention` | Empty: `jobs.artifacts.retention`. Never shorter than it, and not with `0s` |
| `COBRANCH_LIMITS_RUN_ARTIFACTS_PER_ORGANIZATION` (the API servers) | `limits.runArtifactsPerOrganization` | Unset: the Back-office's, else none. `0` caps nothing |
| `COBRANCH_LIMITS_RUN_ARTIFACTS_TOTAL` (the same) | `limits.runArtifactsTotal` | Unset: the Back-office's, else none. `0` caps nothing |

## Decisions

| Decision | Why | Rejected |
| --- | --- | --- |
| The existing `blob.url` holds the archives | One store to run and back up; Go Cloud signs URLs for S3, GCS and Azure | A new S3 setting: a second store to configure for the same bytes |
| A store that signs none streams through the REST server | The default installation, with its objects in PostgreSQL, keeps artifacts too | Refusing artifacts without a bucket |
| One archive per artifact, tar now and gzip later | One object is simpler to write, check and expire than thousands of files, such as `node_modules` | One archive per run: a taker would download what it doesn't take |
| A job names each directory (`source`) | It keeps what its tools already write, where they write it | A single `/artifacts` mount: every job would copy into it |
| One PUT per archive, up to 5 GiB on S3 | The size of what a job passes on; one request to sign and check | Multipart: many URLs, and a store's own completion call |
| The artifacts' containers run as root, with one to three capabilities | A build writes as root, for root only; reading and restoring someone else's files takes root's capabilities, which Kubernetes gives no other user (the owner, 2026-12-21) | A `chmod` step in every job that builds: the job working around Cobranch. An `fsGroup`: no help for a file without group bits |
| Kept for a day (`jobs.artifacts.retention`) | An artifact carries files between the jobs and deliveries of one commit; a job copies what must last to lasting storage (the owner, 2026-12-21) | The logs' 30 days: gigabytes kept for nobody |
| A job names an artifact's retention, within the installation's longest | A cache for the next job and a bundle someone downloads next week don't share a lifetime, and the file that builds them knows which is which (the owner, 2026-12-21) | Installation-wide only: every artifact kept as long as the longest-lived one needs, or none kept long enough |
| The longest is the default until the operator sets one | An upgrade changes nothing, and nobody's storage grows before they said it may | A fixed longest such as 30 days: an installation that keeps longer by default would fail its upgrade |
| The server reads `retention` and `saveOnFailures` from the run's job | A run's token can't ask for more than its file said | Taking them from the registration's body, as `saveOnFailures` was: a script could keep what its file doesn't |
| The row keeps the retention, not an expiry time | Empty means the installation's, as it stands; the sweep and the APIs add it to the time it was registered | An expiry time: fixed when registered, so a changed setting reaches nothing already kept |
| The controller decides at the run's end | A signed PUT can't hold a body to a size, so the archive is measured once the run is over: whole and wanted, or deleted | Trusting the upload's own answer |
| A volume per artifact, not the pod's ephemeral storage | A size the job names and the cluster enforces; a node's disk isn't filled by one job | An `emptyDir`: its limit evicts the pod, and counts against the node |
| A `source` in the workspace is archived in place | A directory of the commit is an artifact without a job that copies it, and a build may remove and remake its output there | A volume there, which hides the checkout's files and kept nothing; refusing the path, which leaves the copy job; a volume the checkout's files are copied into, a second mechanism |
| The sidecar uploads everything, the controller decides | A sidecar can't tell how the job ended; the controller can | Asking the API for the run's state mid-termination: a race |
| The check registers a real artifact with one byte | It asks the API where an upload goes without a new route or a probe object; the row is replaced or deleted | A probe upload: it tests the store's permissions, not the path |
| `saveOnFailures` is per artifact, false by default | A failed build's output is usually wrong; a test report is the exception | Always keeping |
| Taking is the dependency: a taker waits for its keeper, with no `needs` key | The file already says what the job needs; a second key could disagree with it (the owner, 2026-12-21) | `needs: [build]`: an order without the reason for it |
| A taker stays `queued`, deferred 5 seconds at a time, with its reason | The state, the reason and the claim loop exist; the keeper's row is the only truth to read | A new `blocked` state, or a table of dependencies: both must be kept in step with runs that are rerun, cancelled and superseded |
| The keeper is the latest run of that job at the commit | One rule covers the same push, a manual run and a rerun | The run of the same event: a rerun of either side would find nothing |
| A taker of a failed keeper fails at once, without a pod | Nothing to run on; the reason names the job and the artifact | Waiting for someone to rerun the keeper: a run queued for ever |
| An artifact lives for one commit | A taker gets exactly what its commit's keeper built | A cache across commits (`node_modules` of the last build): another feature, with keys, staleness and eviction of its own |
| An artifact a delivery publishes from is held, by the expiry query | A repair of a tag needs the image for as long as the environment lives; computed, so nothing is left to reset (the owner, 2026-12-21) | Copying the archive aside for the environment: twice the bytes, and a second thing to expire |
| Limits per organization and for the installation, among the quotas | The organization is who an operator bills, overrides and talks to, and the store is the installation's; the quotas already resolve, lock, override and show a limit ([ENG-506](https://linear.app/arikkfir/issue/ENG-506), the owner, 2026-12-22) | Per repository: one busy repository is its organization's to manage, and a limit per repository bounds nothing while an organization makes more of them |
| No limit by default | An upgrade changes nothing, and artifacts expire by themselves, unlike Git data | A built-in default such as 10 GiB: runs that kept their artifacts yesterday would fail after the upgrade |
| Checked at registration, in the row's transaction, under advisory locks | The size is declared there, before a byte is uploaded, and the quotas' locks already serialise such a count | Checking as the run ends: the bytes are stored by then. A counter row per organization: every writer, the controller and maintenance included, would have to keep it right |
| Every registered row counts, the unsettled too | Parallel runs each reserve their room as they register, so their archives can't together overshoot | Counting only what is kept: ten runs ending together would each fit, and their sum wouldn't |
| An expired artifact counts until maintenance deletes it | The count is what the store holds, read from the rows alone | Leaving out rows past their retention: the query would need the installation's retention, and the store would hold more than the count says |
| The check asks with one byte | It refuses a run that could keep nothing, and never one that would have fitted | Asking with `size`, the volume's: a 2 GiB volume holding 10 MiB would be refused |
| A taker must hold `repo.read` | The route's existing rule; no token reads more than its job declared | A rule letting any run token read its commit's artifacts: a second way in, for one saved line of YAML |

## Security and failure modes

- **Who writes.** Only a run's own token, while that run runs, registers and uploads, and only under its own run. Anyone else is answered 404. A signed URL names one key and works for 15 minutes.
- **Who reads.** Whoever reads the run: `repo.read`, and so a public repository's visitors. The [publication check](publication-check.md) doesn't scan archives: an artifact of a public repository is as public as its logs.
- **A failed or short upload.** The archive is missing or of another size at the run's end, so the controller deletes it and its row. Nothing lists it and no job takes it.
- **A sidecar that fails.** Tested on cobranch.app at `c1c6e3a` (runs 6 and 7 of a test job): a pod with a native sidecar is held, and its run waits, while the sidecar works for 90 seconds after the job's containers end, with its whole log kept, and a sidecar that exits 3 left the run succeeded. The controller now fails such a run.
- **A store out of reach.** The check fails the pod before the job's containers start, with the reason as its log's last line.
- **A failed run's uploads.** The sidecar uploads a failed run's artifacts too, and the controller then deletes those without `saveOnFailures`: bytes sent for nothing, for the price of one rule in one place.
- **Cobranch's containers as root in a job's pod.** The sidecar and the restoring container are Cobranch's image and run only `cobranch artifacts` and `cobranch artifacts-restore`. Each keeps only the capabilities named above, all of which the `baseline` level allows, and can't escalate. The sidecar holds the run's token, as before. A job's own containers gain nothing: they run as the job says.
- **A `source` in the workspace.** The sidecar reads the checkout there, which the commit's author wrote, as root. It opens the directory through the workspace's root, so a `docs` that is a link to `/` or to `..` fails the artifact instead of archiving the sidecar's files or the run's token. Links inside the directory are archived as links, as in a volume. A job's containers could always copy the checkout into a volume, so the archive holds nothing new. The workspace is the pod's ephemeral storage, as before: `size` bounds the archive, not what a job writes there.
- **Files the sidecar can't read.** Only under `restricted`, where it isn't root: a container that writes files the pod's user can't read fails the artifact, and so the run when it is required.
- **A volume the cluster can't make.** With no StorageClass that provisions on demand, or a quota or policy that refuses the claim, the pod never starts, and the run waits as any run whose pod can't be scheduled does.
- **What the installation's policies must allow** in job namespaces: pods with `ephemeral` volumes and the PersistentVolumeClaims Kubernetes makes for them, an init container with `restartPolicy: Always`, and, under `jobs.quota`, room for the claims' storage and the three containers' 10m of CPU and 32Mi of memory each.
- **A run that ends otherwise** (cancelled, superseded, its pod gone): the controller's sweep finds the ended runs with artifacts neither kept nor deleted, and settles them the same way, with or without a pod.
- **A keeper that never ends.** A taker waits as long as its keeper is waiting, queued or running: a keeper that waits for a member to start it (a push from outside the organization) holds its takers until someone starts or cancels it.
- **A cancelled or superseded taker** is no longer queued, so nothing claims it again.
- **An artifact that expired.** A taker rerun more than the artifact's retention after its keeper finds the keeper kept none: rerun the keeper first.
- **An archive deleted between the lookup and the download** (expiry in that window): the restore's download fails, and so the run when the artifact is required.
- **A hostile archive.** An archive is written by a job of the same repository, and still unpacked as untrusted: nothing lands outside `target`.
- **A volume too small.** An archive of many tiny files can need more than its size, a tenth and 64 MiB: the restore fails with "no space left on device". Sizes aren't measured yet.
- **Held artifacts.** One a living environment publishes from never expires, whatever the retention: an environment holds one archive per image root or bucket root that takes an artifact, in the object store, or in the database where the objects are there.
- **Expiry.** Maintenance deletes only artifacts that were kept, by their rows, the archive first: what a running run registered stays until the controller settles it, however short the retention.
- **Size.** Registration refuses more than `jobs.artifacts.maxSize`. The streaming route reads no more than the size registered and writes nothing unless the body is exactly that size.
- **The PostgreSQL store.** An upload is one large object written a chunk at a time in one transaction, and a download reads it a chunk at a time: neither holds the archive in memory, but an upload holds a connection and a transaction for as long as it takes, and the bytes fill the database's volume until they expire.
- **Space.** Nothing bounds what is kept until an operator sets [a limit](#limits). With one, a run that registers into a full organization fails, its job's work done: the check catches only an organization already full when the run starts. An upload to a signed URL isn't held to its registered size as it is written, so a run can store more than it registered until its end, when the controller deletes it.
- **A lock held across registrations.** With the installation's limit set, every registration takes one lock, for the moment its transaction sums and inserts: registrations queue behind each other, never behind an upload.
- **Deleted repositories.** The rows go with the run. Maintenance deletes the archives of repositories that are gone.

## Rollout

Migration `00142` adds `run_artifacts`. The chart's new values have defaults, so an upgrade needs nothing. A job keeps artifacts once its `/cobranch.yaml` names them, where the cluster has a StorageClass that provisions on demand. Taking adds no migration and no setting: a file that names `artifactName` was refused before, so no existing file changes its meaning.

Migration `00147` adds `installation_settings.run_artifacts_per_organization` and `run_artifacts_total`, and `organization_limits.max_run_artifacts_bytes`, all empty, and trigger `notify_changes` on `run_artifacts`, and the chart's two values are null: an upgrade caps nothing until an operator sets one, in the values or the Back-office. A sidecar of the version before shows a refusal as the problem's JSON, not its detail.

Migration `00146` adds `run_artifacts.retention_seconds` and function `run_artifact_held`. No file named `retention` before, and `jobs.artifacts.maxRetention` is empty by default, so an upgrade changes nothing: an operator sets it to let jobs keep artifacts for longer than the default. A sidecar of the version before still sends `saveOnFailures`, which the server ignores.

## Open questions

- Gzip, once sizes are measured.
- Terraform, Kubernetes and Helm roots that take artifacts.

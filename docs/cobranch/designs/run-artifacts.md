# Cobranch run artifacts

**Status**: Agreed 2026-12-21 · [ENG-499](https://linear.app/arikkfir/issue/ENG-499) · Adds to [jobs](jobs.md) · Three pull requests: the store and the API ([397](https://github.com/arikkfir-org/cobranch/pull/397), built), the `artifacts` key and the sidecar that uploads (built), taking (planned)

A job names directories to keep. When its run ends, Cobranch keeps each as a **run artifact**, and a later job or delivery of the same commit takes it by name. A run artifact carries files from one job to the next: it is kept for a day, and a job copies what must last to lasting storage.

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
| 5 | A job or delivery takes an artifact, and waits for the run that keeps it | Planned, pull request 3 |
| 6 | Maintenance's expiry | Built |
| | List and download: REST, GraphQL, MCP | Built |
| | The Console's Artifacts card on the run page, each artifact a link to its archive (Figma screens `Run · Artifacts` and `Run · Artifacts · Dark`) | Built |

## In `cobranch.yaml`

Keeping is built; taking is planned, pull request 3. The [guide](../guides/run-artifacts.md) shows a whole job.

```yaml
jobs:
  build:
    artifacts:
      - source: /app/node_modules   # a directory; Cobranch mounts an empty volume there
        size: 2Gi                   # optional: the volume's size
        name: node_modules          # optional: the last part of source
        saveOnFailures: false       # optional: keep it when the run fails too
        required: true              # optional: fail the run when it can't be kept
  e2e:
    artifacts:
      - artifactName: node_modules  # planned: this run waits for the run of the same commit that keeps it
        target: /app/node_modules
        required: true
```

| Key | Default | Checked as the file is pushed |
| --- | --- | --- |
| `source` | Required | An absolute, clean path; not `/`, `/workspace` itself or in `/cobranch`; not in another item's `source` |
| `name` | The last part of `source` | An artifact's name; one keeper per name among the file's jobs |
| `size` | `jobs.artifacts.defaultSize` | A size such as `2Gi`; more than `jobs.artifacts.maxSize` fails the run as it starts, since the installation's settings aren't the file's |
| `saveOnFailures` | `false` | `true` or `false` |
| `required` | `true` | `true` or `false` |

Only a pod's or a script's job keeps artifacts. An item with `artifactName` is refused until pull request 3: "taking an artifact is not available yet".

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
- **The check** is init container `cobranch-artifacts-check`, first in the pod, when an artifact is required. It registers that artifact with a size of one byte, which the sidecar registers again with the real one, and connects to the host of the upload URL it is answered. It tries for 30 seconds, since a pod can start a moment before its run is `running`, and uploads nothing: it proves the network path from a job pod, not the store's permissions.
- **The sidecar** is `cobranch-artifacts`, a native sidecar (an init container that restarts) of Cobranch's own image, and so a step of the run with its own log. It waits for TERM, which Kubernetes sends once the job's containers end, whether they succeeded or failed.
- **Two passes.** Registration takes the archive's exact size, so the sidecar tars each directory into a counter, then again into the upload: no archive is held in memory or on disk. It follows no symlink: a link is archived as a link.
- **The grace period** is the run's timeout: Kubernetes kills a sidecar that outlives it, and nothing shorter is known to be enough for an upload. Cobranch deletes a pod with the usual 30 seconds, so a cancelled run's pod doesn't linger.
- **A failed sidecar fails the run.** Kubernetes counts a sidecar's exit for nothing, so the controller reads it: a pod that succeeded whose sidecar exited non-zero is a failed run, "keeping its artifacts failed". A job's own failure is still the reason when both fail.
- **`required: false`** makes nothing about that artifact fail the run: an empty directory or a failed upload is a line in the sidecar's log.

## The Console

A run's page shows an Artifacts card under its Steps card when the run kept any: a row per artifact, a link that downloads its archive, its size in the link's title. The card is a Card of Step rows in their Definition variant with the archive icon (`.step-row.step-row-quiet`): no new component. Figma's screens are `Run · Artifacts` and `Run · Artifacts · Dark`; each pair below is Figma, then the Console's stylesheets drawing the card's markup, at 1440 wide.

[![The run page's Artifacts card, light: Figma, then the Console](run-artifacts/run-artifacts-light.png)](run-artifacts/run-artifacts-light.png)

[![The run page's Artifacts card, dark: Figma, then the Console](run-artifacts/run-artifacts-dark.png)](run-artifacts/run-artifacts-dark.png)

## The store and the API

An artifact is one tar archive in the installation's object store (`blob.url`), at `run-artifacts/<repository>/<run>/<name>.tar`, and one row of `run_artifacts` (run, name, size, `save_on_failures`, `kept`). The tar is Cobranch's own: a developer names a directory and gets a directory.

```mermaid
sequenceDiagram
  participant R as Run (its own token)
  participant A as REST server
  participant S as Object store
  participant C as Controller
  R->>A: POST …/runs/7/artifacts {name, sizeBytes, saveOnFailures}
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
| `POST /artifacts` | Registers an artifact, or again with another size; answers `uploadURL` where the store signs | The run's own token, while it runs |
| `PUT /artifacts/{name}/content` | Takes the archive where the store signs none | The same |
| `GET /artifacts` | The artifacts the run kept | `repo.read`, visitors of a public repository included |
| `GET /artifacts/{name}` | One, with `downloadURL` where the store signs | The same |
| `GET /artifacts/{name}/content` | The archive: 302 to a signed URL, or the bytes | The same |

GraphQL's `Run.artifacts` lists them, and the MCP server's `list_run_artifacts` and `get_run_artifact` are the two reads. A name is a file name of up to 100 letters, digits, dots, dashes and underscores.

| Setting | Chart value | Default |
| --- | --- | --- |
| `COBRANCH_JOBS_ARTIFACTS_MAX_SIZE` (REST and GraphQL servers) | `jobs.artifacts.maxSize` | `10Gi`; a store may take less in one PUT, as S3 takes 5 GiB |
| `COBRANCH_JOBS_ARTIFACTS_DEFAULT_SIZE`, `COBRANCH_JOBS_ARTIFACTS_MAX_SIZE` (controller) | `jobs.artifacts.defaultSize`, `maxSize` | `1Gi`, `10Gi`: a volume's size when its job names none, and the most a job may ask for |
| `COBRANCH_JOBS_ARTIFACTS_STORAGE_CLASS` (controller) | `jobs.artifacts.storageClass` | The cluster's default StorageClass |
| `COBRANCH_JOBS_ARTIFACTS_RETENTION` (maintenance) | `jobs.artifacts.retention` | `24h`; `0s` keeps them |

## Decisions

| Decision | Why | Rejected |
| --- | --- | --- |
| The existing `blob.url` holds the archives | One store to run and back up; Go Cloud signs URLs for S3, GCS and Azure | A new S3 setting: a second store to configure for the same bytes |
| A store that signs none streams through the REST server | The default installation, with its objects in PostgreSQL, keeps artifacts too | Refusing artifacts without a bucket |
| One archive per artifact, tar now and gzip later | One object is simpler to write, check and expire than thousands of files, such as `node_modules` | One archive per run: a taker would download what it doesn't take |
| A job names each directory (`source`) | It keeps what its tools already write, where they write it | A single `/artifacts` mount: every job would copy into it |
| One PUT per archive, up to 5 GiB on S3 | The size of what a job passes on; one request to sign and check | Multipart: many URLs, and a store's own completion call |
| Kept for a day (`jobs.artifacts.retention`) | An artifact carries files between the jobs and deliveries of one commit; a job copies what must last to lasting storage (the owner, 2026-12-21) | The logs' 30 days: gigabytes kept for nobody |
| The controller decides at the run's end | A signed PUT can't hold a body to a size, so the archive is measured once the run is over: whole and wanted, or deleted | Trusting the upload's own answer |
| A volume per artifact, not the pod's ephemeral storage | A size the job names and the cluster enforces; a node's disk isn't filled by one job | An `emptyDir`: its limit evicts the pod, and counts against the node |
| The sidecar uploads everything, the controller decides | A sidecar can't tell how the job ended; the controller can | Asking the API for the run's state mid-termination: a race |
| The check registers a real artifact with one byte | It asks the API where an upload goes without a new route or a probe object; the row is replaced or deleted | A probe upload: it tests the store's permissions, not the path |
| `saveOnFailures` is per artifact, false by default | A failed build's output is usually wrong; a test report is the exception | Always keeping |

## Security and failure modes

- **Who writes.** Only a run's own token, while that run runs, registers and uploads, and only under its own run. Anyone else is answered 404. A signed URL names one key and works for 15 minutes.
- **Who reads.** Whoever reads the run: `repo.read`, and so a public repository's visitors. The [publication check](publication-check.md) doesn't scan archives: an artifact of a public repository is as public as its logs.
- **A failed or short upload.** The archive is missing or of another size at the run's end, so the controller deletes it and its row. Nothing lists it and no job takes it.
- **A sidecar that fails.** Tested on cobranch.app at `c1c6e3a` (runs 6 and 7 of a test job): a pod with a native sidecar is held, and its run waits, while the sidecar works for 90 seconds after the job's containers end, with its whole log kept, and a sidecar that exits 3 left the run succeeded. The controller now fails such a run.
- **A store out of reach.** The check fails the pod before the job's containers start, with the reason as its log's last line.
- **A failed run's uploads.** The sidecar uploads a failed run's artifacts too, and the controller then deletes those without `saveOnFailures`: bytes sent for nothing, for the price of one rule in one place.
- **Files the sidecar can't read.** It runs as the pod's user. A container that sets a user of its own and writes files only that user reads makes the upload fail, and so the run when the artifact is required.
- **A volume the cluster can't make.** With no StorageClass that provisions on demand, or a quota or policy that refuses the claim, the pod never starts, and the run waits as any run whose pod can't be scheduled does.
- **What the installation's policies must allow** in job namespaces: pods with `ephemeral` volumes and the PersistentVolumeClaims Kubernetes makes for them, an init container with `restartPolicy: Always`, and, under `jobs.quota`, room for the claims' storage and the two containers' 10m of CPU and 32Mi of memory each.
- **A run that ends otherwise** (cancelled, superseded, its pod gone): the controller's sweep finds the ended runs with artifacts neither kept nor deleted, and settles them the same way, with or without a pod.
- **Expiry.** Maintenance deletes only artifacts that were kept, by their rows, the archive first: what a running run registered stays until the controller settles it, however short the retention.
- **Size.** Registration refuses more than `jobs.artifacts.maxSize`. The streaming route reads no more than the size registered and writes nothing unless the body is exactly that size.
- **The PostgreSQL store.** An upload is one large object written a chunk at a time in one transaction, and a download reads it a chunk at a time: neither holds the archive in memory, but an upload holds a connection and a transaction for as long as it takes, and the bytes fill the database's volume until they expire.
- **Space.** Nothing bounds an organization's total yet: [ENG-506](https://linear.app/arikkfir/issue/ENG-506).
- **Deleted repositories.** The rows go with the run. Maintenance deletes the archives of repositories that are gone.

## Rollout

Migration `00142` adds `run_artifacts`. The chart's new values have defaults, so an upgrade needs nothing. A job keeps artifacts once its `/cobranch.yaml` names them, where the cluster has a StorageClass that provisions on demand.

## Open questions

- Whether a taker reads with its run token alone when its job declares no `repo.read` (pull request 3).
- Gzip, once sizes are measured.
- [ENG-500](https://linear.app/arikkfir/issue/ENG-500): deliveries take artifacts for images.

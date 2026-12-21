# Cobranch run artifacts

**Status**: Agreed 2026-12-21 · [ENG-499](https://linear.app/arikkfir/issue/ENG-499) · Adds to [jobs](jobs.md) · Three pull requests: the store and the API ([397](https://github.com/arikkfir-org/cobranch/pull/397), built), the `artifacts` key and the sidecar that uploads (planned), taking (planned)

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
| 1 to 3 | The `artifacts` key, the sized volume and the sidecar that tars and uploads | Planned, pull request 2 |
| 4 | The controller keeps or deletes as the run ends | Built |
| 5 | A job or delivery takes an artifact, and waits for the run that keeps it | Planned, pull request 3 |
| 6 | Maintenance's expiry | Built |
| | List and download: REST, GraphQL, MCP | Built |
| | The Console's download link on the run page | Planned, pull request 2 |

## In `cobranch.yaml`

Planned, pull requests 2 and 3:

```yaml
jobs:
  build:
    artifacts:
      - source: /app/node_modules   # a directory; Cobranch mounts an empty volume there
        size: 2Gi                   # optional: the volume's size
        name: node_modules          # optional: the last part of source
        saveOnFailures: false       # optional: keep it when the run fails too
        required: true              # optional: an upload that fails fails the run
  e2e:
    artifacts:
      - artifactName: node_modules  # this run waits for the run of the same commit that keeps it
        target: /app/node_modules
        required: true
```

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
| `saveOnFailures` is per artifact, false by default | A failed build's output is usually wrong; a test report is the exception | Always keeping |

## Security and failure modes

- **Who writes.** Only a run's own token, while that run runs, registers and uploads, and only under its own run. Anyone else is answered 404. A signed URL names one key and works for 15 minutes.
- **Who reads.** Whoever reads the run: `repo.read`, and so a public repository's visitors. The [publication check](publication-check.md) doesn't scan archives: an artifact of a public repository is as public as its logs.
- **A failed or short upload.** The archive is missing or of another size at the run's end, so the controller deletes it and its row. Nothing lists it and no job takes it.
- **A sidecar that fails.** Tested on cobranch.app at `c1c6e3a` (runs 6 and 7 of a test job): a pod with a native sidecar is held, and its run waits, while the sidecar works for 90 seconds after the job's containers end, with its whole log kept. But a sidecar that exits 3 leaves the run succeeded today. Pull request 2 makes a `required` artifact's failed upload fail the run.
- **A run that ends otherwise** (cancelled, superseded, its pod gone): the controller's sweep finds the ended runs with artifacts neither kept nor deleted, and settles them the same way, with or without a pod.
- **Expiry.** Maintenance deletes only artifacts that were kept, by their rows, the archive first: what a running run registered stays until the controller settles it, however short the retention.
- **Size.** Registration refuses more than `jobs.artifacts.maxSize`. The streaming route reads no more than the size registered and writes nothing unless the body is exactly that size.
- **The PostgreSQL store.** An upload is one large object written a chunk at a time in one transaction, and a download reads it a chunk at a time: neither holds the archive in memory, but an upload holds a connection and a transaction for as long as it takes, and the bytes fill the database's volume until they expire.
- **Space.** Nothing bounds an organization's total yet: [ENG-506](https://linear.app/arikkfir/issue/ENG-506).
- **Deleted repositories.** The rows go with the run. Maintenance deletes the archives of repositories that are gone.

## Rollout

Migration `00142` adds `run_artifacts`. The chart's new values have defaults, so an upgrade needs nothing. Until pull request 2, no job registers an artifact, and the routes answer empty lists.

## Open questions

- Whether a taker reads with its run token alone when its job declares no `repo.read` (pull request 3).
- Gzip, once sizes are measured.
- [ENG-500](https://linear.app/arikkfir/issue/ENG-500): deliveries take artifacts for images.

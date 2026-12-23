# Keeping a run's files as artifacts

A job names the directories its run keeps. Cobranch keeps each as a run artifact for a day, or for as long as the job says, for [another job of the same commit to take](#taking-another-jobs-artifact), and to download from the run's page or the API. The [run artifacts design](../designs/run-artifacts.mdx) says how.

```yaml
# /cobranch.yaml
jobs:
  ci/build:
    on:
      push: {}
    script: |
      make build            # writes ./dist, which is /workspace/dist
      make test > /reports/test.txt
    artifacts:
      - source: /workspace/dist
      - source: /workspace/docs   # a directory of the commit, kept as it is: no step copies it
      - source: /reports
        name: test-report
        size: 100Mi
        saveOnFailures: true
        retention: 72h
        required: false
```

```mermaid
flowchart LR
  C["Step cobranch-artifacts-check<br/>the API and the store are within reach"] --> V["An empty volume at each source<br/>outside the workspace"]
  V --> J["The job's containers<br/>write their files"]
  J --> S["Step cobranch-artifacts<br/>archives and uploads"]
  S --> K{"The run"}
  K -- "succeeded, or saveOnFailures" --> A["Kept for its retention"]
  K -- "failed" --> D["Deleted"]
```

| Key | Default | What |
| --- | --- | --- |
| `source` | Required | The directory to keep, as an absolute path. Not `/`, `/workspace` itself or a path that starts `/cobranch`, and not inside another artifact's `source` |
| `name` | The last part of `source` | The artifact's name: up to 100 letters, digits, dots, dashes and underscores. One name per `/cobranch.yaml`, whichever job keeps it |
| `size` | The installation's (`1Gi`) | The volume's size, such as `2Gi`, or the most the archive of a `source` in the workspace may be; at most the installation's (`10Gi`) |
| `saveOnFailures` | `false` | Keep it when the run fails too: a test report, not a broken build |
| `retention` | The installation's (`24h`) | How long it is kept, such as `72h`: `1h` at least, and at most the installation's longest, which is its default unless the operator set one. A push whose file asks for more is refused, with the longest |
| `required` | `true` | Fail the run when the artifact can't be kept: its directory ends empty, or its upload fails. `false` only says so in the step's log |

- **A `source` in the workspace is kept as it ends.** A directory under `/workspace` gets no volume: the checkout's files are there, the job's containers add, change or remove what they like, and Cobranch archives what the directory holds once they end. So a directory of the commit, such as `/workspace/docs`, is an artifact without a step that copies it. A directory that isn't there, or is empty, fails the run when the artifact is required, and so does an archive larger than `size`.
- **Any other directory starts empty.** Cobranch mounts a new volume at `source` in every container of the job, over whatever the image holds there. Write into it; a file moved in from elsewhere is copied.
- **A volume fills at `size`.** A write past it fails with "no space left on device".
- **Step `cobranch-artifacts-check`** runs after the checkout and before the job's containers, and checks when an artifact is required: a run that can't reach Cobranch's API or its object store fails there, in seconds, with the reason in the step's log.
- **Step `cobranch-artifacts`** archives and uploads once the job's containers end. Its log names each artifact kept or skipped, and why a run failed there. It reads as root, so it keeps what any container of the job wrote, as any user and with any mode. Where the job namespaces enforce Pod Security level `restricted`, it reads as the pod's user, and keeps only what that user may read.
- **An organization may have a limit.** An installation can cap the bytes of artifacts an organization keeps at once, and those all its organizations keep together. A run whose archive would cross one fails in step `cobranch-artifacts`, and its reason says which limit, what is kept and what the archive adds: `keeping its artifacts failed: artifact image wasn't kept: registering it: 409 Conflict: This organization keeps 9 GiB of run artifacts, and this one adds 2 GiB: over its limit of 10 GiB. It wasn't kept; artifacts make room as they expire, and an administrator can raise the limit.` A run that starts when its organization is already full fails in step `cobranch-artifacts-check`, before its containers run. Keep less, or for a shorter `retention`, or ask an administrator; the organization's Settings, Usage shows what it keeps against its limit.
- **Only pods and scripts** have artifacts; a webhook's or an agent's job doesn't.
- **A day, unless `retention` says otherwise.** The run's page says when each artifact expires. A job copies what must last longer than the installation allows to lasting storage.

## Taking another job's artifact

A job takes an artifact that another job of the same `/cobranch.yaml` keeps, by its name. Its run waits for that job's run of the same commit, then starts with the artifact's files at `target`.

```yaml
# /cobranch.yaml
jobs:
  build:
    on:
      push: {}
    script: |
      npm ci
      cp -a node_modules/. /deps/
    artifacts:
      - source: /deps
        name: node_modules
        size: 2Gi
  e2e:
    on:
      push: {}
    script: |
      ln -s /deps node_modules
      npm run e2e
    artifacts:
      - artifactName: node_modules
        target: /deps
```

```mermaid
flowchart LR
  P["A push"] --> B["Run of build"]
  P --> E["Run of e2e<br/>queued: waits for run #4 of job build"]
  B -- "succeeded, kept node_modules" --> R["Step cobranch-artifacts-restore<br/>unpacks it at /deps"]
  E --> R
  R --> J["e2e's containers start"]
  B -- "failed, cancelled or kept none" --> F{"required?"}
  F -- "true" --> X["e2e fails, without a pod"]
  F -- "false" --> J
```

| Key | Default | What |
| --- | --- | --- |
| `artifactName` | Required | The name of an artifact another job of this file keeps |
| `target` | Required | The directory to put its files in, as an absolute path, with the rules of `source`; not inside or around another artifact of the job |
| `required` | `true` | Fail the run when no run kept the artifact. `false` starts the job with an empty directory |

- **It waits for the latest run** of the keeping job at its own commit, whatever started that run. While it waits, the run is queued and says which run it waits for.
- **It fails without starting** when that run failed, was cancelled, kept nothing of that name, or never was, because the keeping job's trigger didn't match. The reason names the job and the artifact. Rerun the keeper, then the taker.
- **`target` is a volume of its own,** just larger than the archive. The job may write there until it fills; nothing is uploaded from it.
- **A job may keep and take.** It may not take its own artifact, and jobs may not take from each other in a circle.
- **Files arrive as they were kept,** each with its owner and mode, whichever user the keeping job ran as. Where the job namespaces enforce Pod Security level `restricted`, they belong to the pod's user instead, and a job can only keep files that user can read.
- **It needs `repo.read`,** which a job has unless its `permissions` leave it out.
- **Until it expires.** A taker rerun after the artifact expired finds none: rerun the keeper first.

## Delivering an image from an artifact

A delivery's image root takes an artifact too, when it holds an OCI image layout: `source: {artifact: image}` publishes it to the environment's registry ([building images](building-images.md#delivering-the-image-from-the-artifact)). The root waits for the keeping job's run of the delivered commit, as a taker job does, and the artifact isn't expired while an environment publishes from it.

## Publishing an artifact's files to a bucket

A delivery's bucket root takes an artifact too, and syncs its files to a prefix of the environment's bucket: `source: {artifact: dist}` ([publishing files to a bucket](publishing-files.md)). It waits for the keeping job's run of the delivered commit, and the artifact isn't expired while the environment's files are that delivery's.

## Downloading

The run's page lists its artifacts in an Artifacts card under its steps, each a link that downloads its archive, a tar of the directory, with when it expires. The API answers the same as `expiresAt`, and `held` while a delivery uses it. From a shell:

```sh
curl -fsSL -H "Authorization: Bearer $TOKEN" \
  https://cobranch.example.com/api/v1/orgs/acme/repos/api/runs/7/artifacts/dist/content | tar -x -C dist
```

GraphQL's `Run.artifacts` and the MCP server's `list_run_artifacts` list them too.

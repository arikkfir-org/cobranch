# Keeping a run's files as artifacts

A job names the directories its run keeps. Cobranch keeps each as a run artifact for a day, to download from the run's page or the API. The [run artifacts design](../designs/run-artifacts.md) says how.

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
      - source: /reports
        name: test-report
        size: 100Mi
        saveOnFailures: true
        required: false
```

```mermaid
flowchart LR
  C["Step cobranch-artifacts-check<br/>the API and the store are within reach"] --> V["An empty volume<br/>at each source"]
  V --> J["The job's containers<br/>write into it"]
  J --> S["Step cobranch-artifacts<br/>archives and uploads"]
  S --> K{"The run"}
  K -- "succeeded, or saveOnFailures" --> A["Kept for a day"]
  K -- "failed" --> D["Deleted"]
```

| Key | Default | What |
| --- | --- | --- |
| `source` | Required | The directory to keep, as an absolute path. Not `/`, `/workspace` itself or anything in `/cobranch`, and not inside another artifact's `source` |
| `name` | The last part of `source` | The artifact's name: up to 100 letters, digits, dots, dashes and underscores. One name per `/cobranch.yaml`, whichever job keeps it |
| `size` | The installation's (`1Gi`) | The volume's size, such as `2Gi`; at most the installation's (`10Gi`) |
| `saveOnFailures` | `false` | Keep it when the run fails too: a test report, not a broken build |
| `required` | `true` | Fail the run when the artifact can't be kept: its directory ends empty, or its upload fails. `false` only says so in the step's log |

- **The directory starts empty.** Cobranch mounts a new volume at `source` in every container of the job, over whatever the image or the checkout holds there. Write into it; a file moved in from elsewhere is copied.
- **It fills at `size`.** A write past it fails with "no space left on device".
- **Step `cobranch-artifacts-check`** runs before the job's containers, when an artifact is required: a run that can't reach Cobranch's API or its object store fails there, in seconds, with the reason in the step's log.
- **Step `cobranch-artifacts`** archives and uploads once the job's containers end. Its log names each artifact kept or skipped, and why a run failed there. It reads as the job's user, so it keeps what that user's group may read, as files written the usual way are.
- **Only pods and scripts** keep artifacts; a webhook's or an agent's job doesn't.
- **A day.** A job copies what must last to lasting storage.

## Downloading

The run's page lists its artifacts in an Artifacts card under its steps, each a link that downloads its archive, a tar of the directory. From a shell:

```sh
curl -fsSL -H "Authorization: Bearer $TOKEN" \
  https://cobranch.example.com/api/v1/orgs/acme/repos/api/runs/7/artifacts/dist/content | tar -x -C dist
```

GraphQL's `Run.artifacts` and the MCP server's `list_run_artifacts` list them too.

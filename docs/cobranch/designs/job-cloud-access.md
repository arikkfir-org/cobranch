# Cobranch cloud access for jobs

**Status**: Agreed 2026-12-21 · [ENG-525](https://linear.app/arikkfir/issue/ENG-525) · Adds to [jobs](jobs.md) and [ID tokens for runs](run-id-tokens.md) · Google Cloud is built; AWS and Azure come later, under the same key

A job names the cloud identity it wants, and its run's containers find themselves signed in: no script asks for a token, writes a credential file or exports a variable. Cobranch holds no key of the cloud's. It gives the pod one of the run's [ID tokens](run-id-tokens.md) and keeps it fresh, with the cloud's own credential file beside it, and the cloud's tools do the rest. The cloud may be anyone's: whichever project's owner told it to trust the organization's issuer. The installation's own cloud takes no part.

```mermaid
sequenceDiagram
  participant Job as Job's containers<br/>(a stock image)
  participant Files as /cobranch-cloud<br/>(memory, read-only to the job)
  participant Side as Cobranch's containers<br/>sign-in, then sidecar
  participant API as Cobranch REST API
  participant STS as Google's token service
  participant Project as The project's resources
  Side->>API: ID token for the provider's audience (run token)
  API-->>Side: token, valid ten minutes
  Side->>Files: google/token, google/credentials.json
  Note over Job: starts only now
  Job->>Files: gcloud or a client library reads the credential file, then the token
  Job->>STS: exchange the token (audience: the provider)
  STS-->>Job: Google access token
  Job->>Project: call, as the federated identity or a service account
  loop at half of each token's life, until the job's containers end
    Side->>API: another ID token
    Side->>Files: replace google/token
  end
```

The [guide](../guides/cloud-access.md) shows a whole job, and what a project's owner sets up.

## In `cobranch.yaml`

```yaml
jobs:
  docs/links:
    on:
      push: {}
    image: gcr.io/google.com/cloudsdktool/google-cloud-cli:slim
    script: gcloud storage ls gs://my-bucket
    cloud:
      google:
        provider: projects/123456/locations/global/workloadIdentityPools/my-pool/providers/cobranch
        serviceAccount: reader@my-project.iam.gserviceaccount.com
```

| Key | Holds | Checked when the file is pushed |
| --- | --- | --- |
| `cloud` | The clouds the run signs in to, one key each. Optional, on a pod or a script | A mapping with at least one cloud; `google` is the only one, and any other is refused by name: `cloud aws isn't supported: only google is supported` |
| `cloud.google.provider` | The workload identity pool provider whose trust the run uses, by its resource name, with the project's number | `projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>` |
| `cloud.google.serviceAccount` | Optional: the service account the run acts as. Without it, the run acts as the federated identity itself | A service account's email |

Every refusal names its line, as the file's other keys do. A webhook or an agent's job has no pod of Cobranch's to sign in, so `cloud` on one is refused.

The key is the cloud's name, so `aws` and `azure` take their place beside `google` when they are built, each with the fields its own federation needs. A job may then name more than one.

## What the pod gets

A job that names no cloud gets nothing of this: no volume, no container, no variable.

| Part | What it is |
| --- | --- |
| Volume `cobranch-cloud` | An `emptyDir` in memory, mounted at `/cobranch-cloud`: read-only in the job's containers, writable in Cobranch's two |
| Init container `cobranch-cloud-sign-in` | Cobranch's image, `cobranch cloud-sign-in`: writes the credential file and the first token, then ends. It runs before the job's own init containers, which are signed in as its containers are. It tries for 30 seconds, since a pod starts a moment before its run's token does, and fails the run past that, with the reason in its log |
| Sidecar `cobranch-cloud` | The same image, `cobranch cloud`, an init container that restarts always: replaces the token before it expires, until the job's containers end |
| `/cobranch-cloud/google/credentials.json` | Google's credential configuration, an `external_account` ([AIP-4117](https://google.aip.dev/auth/4117)). It holds no secret |
| `/cobranch-cloud/google/token` | The run's ID token, whose audience is `//iam.googleapis.com/<provider>` |
| `GOOGLE_APPLICATION_CREDENTIALS`, `CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE` | The credential file's path, in the job's containers: the first is what Google's client libraries and Terraform read, the second what `gcloud` reads |
| Volume `cobranch-cloud-state` and `CLOUDSDK_CONFIG` | An `emptyDir` at `/cobranch-cloud-state`, writable by any user, and `gcloud`'s configuration directory in it. `gcloud` runs no command without a directory it can write, and a stock image's home is rarely the pod's user's |

A variable the job sets itself wins, in its pod's `env` or through `secrets`: Cobranch's come first in the container's list, and the last of a name is the one Kubernetes keeps.

The credential file, for the job above:

```json
{
  "audience": "//iam.googleapis.com/projects/123456/locations/global/workloadIdentityPools/my-pool/providers/cobranch",
  "credential_source": {
    "file": "/cobranch-cloud/google/token",
    "format": {
      "type": "text"
    }
  },
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/reader@my-project.iam.gserviceaccount.com:generateAccessToken",
  "subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
  "token_url": "https://sts.googleapis.com/v1/token",
  "type": "external_account"
}
```

Both of Cobranch's containers are steps of the run, each with its log, as the artifacts' containers are: the sidecar's log has a line for each token, with the time it expires.

## Keeping the token fresh

- **A token lasts ten minutes; the sidecar replaces it at half its life.** It reads `expiresAt` from Cobranch's answer, so the cadence follows the lifetime if that changes. `gcloud` reads the file on every command, and a client library when its access token nears its end, so a run of any length stays signed in.
- **In one step.** The token is written beside the file and renamed over it: whoever reads finds a whole token, the old or the new.
- **A failure keeps the token that is there** and is tried again every 15 seconds, with a line in the sidecar's log each time. The job's containers aren't stopped: the token there has five minutes left when the first refresh fails.
- **Within the run's limit.** A run is issued at most 60 ID tokens an hour. The sidecar takes 12 of them, and two as the pod starts, which leaves the job's own requests 46 in its first hour. The limit stays as it is.
- **A sidecar that restarts** signs in at once, so a crash costs no more than the time to restart.
- **It ends with the job's containers.** Kubernetes stops a sidecar once they have ended; it exits 0, and its exit is never why a run failed.

## Who the run is to the cloud

The token is the run's, as [any ID token](run-id-tokens.md#what-a-token-says): issued by the organization's issuer, with the same subject and claims (`repo_id`, `job`, `ref` and the rest). Only its audience is chosen here. So a project's owner decides, once, which runs it trusts:

1. A workload identity pool provider whose issuer is the organization's (`<REST API URL>/v1/oidc/orgs/<organization ID>`), with an attribute mapping of the claims to grant on, and a condition that refuses every other repository.
2. A grant: a role for the principals a mapped attribute selects, such as runs of the repository on `main`, either on the resources themselves or as `roles/iam.workloadIdentityUser` on a service account the job then names.

The [guide](../guides/cloud-access.md#what-the-projects-owner-sets-up-once) has the `gcloud` commands. Nothing is set up in Cobranch: no secret, no setting, no grant.

## Security and failure modes

- **No key anywhere.** The credential file names files and URLs. The token is valid for ten minutes, for one audience, and says what the run is.
- **The job's containers could already ask.** Each holds the run's token and `COBRANCH_ID_TOKEN_URL`, so a token in a file they read gives them nothing they couldn't get. The volume is in memory and dies with the pod.
- **A branch may redefine the job,** name any provider and get a token for it. The token still says the branch's ref, so a provider that is held to `refs/heads/main` refuses it: the grant, never the YAML, is what protects a project ([hold a cloud identity to a ref](../guides/run-id-tokens.md#what-a-token-says)).
- **Pod Security.** Cobranch's two containers run as the pod's user, never root, drop every capability and don't escalate, at `baseline` and at `restricted` alike. The files are readable by every user, since a job's containers run as any.
- **An installation that issues no tokens** (no public REST URL, no secrets key) fails the run at step `cobranch-cloud-sign-in`, whose log has the API's answer. One with no REST URL at all fails it before its pod is made.
- **A cloud that refuses the token** is the job's own failure, in its own log, in the cloud's words: the provider doesn't exist, its condition refused the claims, or the identity lacks a role.
- **A job that names a volume `cobranch-cloud` or `cobranch-cloud-state`,** or mounts one of them or anything at their paths itself, is refused when its run starts: the token's volume stays read-only to it.

## Decisions

| Decision | Why | Rejected |
| --- | --- | --- |
| The job declares the identity, and Cobranch signs the pod in | Signing in was a script every such job repeated: ask for a token, write a credential file, export variables. A key says it once and can be checked when pushed | **A script in the job**, as before: long, copied between jobs, and it needs `curl` and `jq` in the image. **A helper image** the job runs as a step: one more image to pin, and still a step in every job |
| An ID token, exchanged by the cloud's own tools | Cobranch stores nothing, and any project whose owner trusts the issuer is reached, with no part for the installation's cloud | **A stored key** of a service account, as a secret: long-lived, copied, and rotated by hand |
| The token in a file, kept fresh by a sidecar | Google's tools read the file as often as they like at no cost, and a run of any length stays signed in | **`credential_source.url`** pointing at `COBRANCH_ID_TOKEN_URL`: no sidecar, but the credential file would hold the run's token in its headers, and `gcloud` would ask for a token on every command, which 60 an hour doesn't cover |
| A container that signs in before the job's start, beside the sidecar | Kubernetes starts the next container once a sidecar has started, not once it has written its file | **The sidecar alone**: the job's first command could run before the token is there |
| The cloud's own credential file, at a fixed path, with the cloud's own variables | A stock image then needs nothing of Cobranch's | **A `cobranch` command the job runs** to print credentials: the job's image would need Cobranch's binary |
| `provider` by its full resource name | It is the audience, less a prefix, and what Google's console and `gcloud` print | **Separate project, pool and provider keys**: three keys for one name |
| The refresh counts toward the run's 60 tokens an hour | 12 an hour leaves the job most of it, and one rule stays one rule | **Tokens of Cobranch's own containers outside the limit**: a second rule, for a limit nobody is near |
| A writable directory for `gcloud`, set through `CLOUDSDK_CONFIG` | Without it a stock `gcloud` image fails before it reads any credential, as the pod's user can't write the image's home | **Leaving it to the job**: one more line in every job, found only by failing |

## Rollout

- No migration and no setting. A job that names no cloud runs as before.
- The installation needs what ID tokens need: a public REST URL the cloud can reach, and a secrets key.
- Not checked against a live project before the merge: the credential file was read by `gcloud` 596 in a stock image as a user that isn't root, which exchanged the token at Google's token service and was refused only for the provider, which didn't exist. The first real job is the check.

## Open questions

1. **AWS and Azure.** Both read a token file too (`AWS_WEB_IDENTITY_TOKEN_FILE` with `AWS_ROLE_ARN`; `AZURE_FEDERATED_TOKEN_FILE` with a client and a tenant), so the sidecar serves them as it is, with each one's audience. Their keys are designed when they are built.
2. **A delivery's Terraform roots** still write their own credential file from `COBRANCH_ID_TOKEN_URL`. An environment could declare its cloud the same way.

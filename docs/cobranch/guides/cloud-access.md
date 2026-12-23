# Signing a job in to Google Cloud

A job names a Google Cloud workload identity provider, and its run is signed in before its first command: `gcloud`, Terraform and Google's client libraries work in a stock image, with no sign-in script and no stored key. The [design](../designs/job-cloud-access.mdx) says how it works and why.

```mermaid
flowchart LR
  yaml["cobranch.yaml<br/>cloud.google.provider"] --> pod[The run's pod]
  subgraph pod[The run's pod]
    side[Cobranch's sidecar<br/>keeps an ID token fresh] --> file[/cobranch-cloud/google/]
    file --> job[Your containers<br/>gcloud, Terraform, a library]
  end
  job -- exchanges the token --> google[Google Cloud<br/>your provider]
  google -- access token --> job
  job --> bucket[(Your project)]
```

## The job

```yaml
jobs:
  docs/links:
    on:
      push: {}
    image: gcr.io/google.com/cloudsdktool/google-cloud-cli:slim
    script: gcloud storage ls gs://my-bucket
    cloud:
      google:
        provider: projects/123456/locations/global/workloadIdentityPools/cobranch/providers/cobranch
```

That is the whole job. A pod's job takes the same key, beside `pod`, and every container of the pod is signed in, its init containers too.

| Key | Holds |
| --- | --- |
| `provider` | The provider's resource name, with the project's **number**: `gcloud iam workload-identity-pools providers describe` prints it as `name` |
| `serviceAccount` | Optional. The email of a service account to act as. Without it the run acts as the federated identity, which roles are granted to directly |

`gcloud` asks for a project where a command needs one: pass `--project`, or set `CLOUDSDK_CORE_PROJECT` in the pod.

## What the project's owner sets up once

The organization's issuer is `<REST API URL>/v1/oidc/orgs/<organization ID>`: the ID, never the slug, read from `GET /v1/orgs/<slug>`. Google Cloud must be able to reach it.

1. A pool and a provider that trusts the issuer. Map the [claims](run-id-tokens.md#what-a-token-says) you grant on, and refuse every other repository:

   ```sh
   gcloud iam workload-identity-pools create cobranch --location=global
   gcloud iam workload-identity-pools providers create-oidc cobranch \
     --location=global --workload-identity-pool=cobranch \
     --issuer-uri="<issuer>" \
     --attribute-mapping="google.subject=assertion.run_id,attribute.repo_id=assertion.repo_id,attribute.ref=assertion.ref,attribute.job=assertion.job" \
     --attribute-condition="assertion.repo_id == '<repository ID>'"
   ```

   The provider needs no allowed audience: without one Google expects the provider's own resource name, which is the audience Cobranch asks for.
2. A grant to the runs you trust, such as those on `main`:

   ```sh
   gcloud storage buckets add-iam-policy-binding gs://my-bucket --role=roles/storage.objectViewer \
     --member="principalSet://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/attribute.ref/refs/heads/main"
   ```

   To act as a service account instead, grant that member `roles/iam.workloadIdentityUser` on it, and name it as the job's `serviceAccount`.

Nothing is set up in Cobranch.

**Hold the grant to a ref.** A branch may redefine a job and name your provider, and its token says the branch's ref. A grant on `attribute.ref/refs/heads/main` trusts only those who may write to `main`.

## What a container finds

| | |
| --- | --- |
| `GOOGLE_APPLICATION_CREDENTIALS`, `CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE` | `/cobranch-cloud/google/credentials.json`, Google's credential configuration. It names the token's file and holds no secret |
| `/cobranch-cloud/google/token` | The run's ID token for the provider, replaced every five minutes |
| `CLOUDSDK_CONFIG` | `/cobranch-cloud-state/gcloud`, a directory any user can write, for `gcloud`'s own state |

A variable you set yourself, in the pod's `env` or through `secrets`, wins.

The run has two steps of Cobranch's before your own: `cobranch-cloud-sign-in`, which writes the files, and `cobranch-cloud`, the sidecar, whose log has a line for each token.

## When it doesn't work

| What you see | Why |
| --- | --- |
| The push is refused: `provider must be projects/<number>/…` | The provider is named by its project's ID, or with the `//iam.googleapis.com/` prefix. Use the number, and no prefix |
| The run fails before its pod is made: `this installation serves no REST API…` | The installation has no REST URL (`urls.rest`) |
| The run fails at step `cobranch-cloud-sign-in` | Its log has the API's answer: the installation issues no ID tokens (no secrets key, or no signing key yet) |
| Google answers `invalid_target` | The provider doesn't exist, or is disabled: check the project's number, the pool and the provider |
| Google refuses the token otherwise | Its answer says which: the provider's condition refused the token's [claims](run-id-tokens.md#what-a-token-says), its issuer isn't the organization's, or Google can't reach the issuer's keys |
| `403` from the service you call | The run is signed in and its identity lacks the role: compare the grant's member with the token's ref |
| `429` in the sidecar's log | The job's own requests took the run's 60 ID tokens an hour. The sidecar tries again every 15 seconds |

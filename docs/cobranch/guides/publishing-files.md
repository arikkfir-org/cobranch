# Publishing files to a bucket

A job builds files and keeps them as a [run artifact](run-artifacts.md); a **bucket root** publishes them to an environment's bucket when the commit is delivered. The job holds no credentials for the bucket. The [design](../designs/bucket-delivery.md) says why and how.

```mermaid
flowchart LR
  J["Job ci/site<br/>keeps /dist"] --> A[("Artifact dist")]
  A --> R["Bucket root site<br/>in production's delivery"]
  R -->|"bundles/** first, never overwritten"| B[("gs://example-bucket")]
  R -->|"then setup.sh, no-cache"| B
```

## The file

```yaml
jobs:
  ci/site:
    on:
      push: {branches: [main]}
    image: alpine:3.22
    script: |
      mkdir -p /dist/bundles
      tar -czf /tmp/bundle.tar.gz -C src .
      sha="$(sha256sum /tmp/bundle.tar.gz | cut -d' ' -f1)"
      mv /tmp/bundle.tar.gz "/dist/bundles/$sha.tar.gz"
      sed "s/@BUNDLE@/$sha/" setup.sh.in > /dist/setup.sh
    artifacts: [{source: /dist}]

delivery:
  roots:
    bucket:
      site:
        source: {artifact: dist}
        objects:
          - paths: ["bundles/**"]
            cacheControl: "public, max-age=31536000, immutable"
            overwrite: false
          - paths: ["setup.sh"]
            cacheControl: no-cache
  environments:
    production:
      branches: [main]
      bucket:
        url: gs://example-bucket
        credentials:
          idToken:
            audience: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/providers/cobranch-deliveries
            exchange:
              url: https://sts.googleapis.com/v1/token
              scope: https://www.googleapis.com/auth/devstorage.read_write
```

- **The bundle is written before the script that names it,** because its rule comes first. A client that fetches `setup.sh` always finds the bundle it names.
- **A bundle is never written twice:** it is named by its content, and `overwrite: false` leaves one that is there.
- **`setup.sh` is written when it changed,** content or `Cache-Control`, and skipped otherwise.
- **An object someone changed or removed is put back** at the next look, every `bucket.driftInterval` (the installation's drift interval by default), from the files the last delivery published. `overwrite: false` objects that are there are left as they are.
- **Nothing is deleted.** Old bundles stay; expire them with the bucket's own lifecycle rules.
- **The root waits for `ci/site`'s run of the delivered commit,** on `main` the merge commit, and fails, saying why, when that run failed or kept nothing.

## Signing in to Google Cloud Storage with an ID token

The root's pod asks Cobranch for an ID token that says which environment delivers, and trades it at Google's Security Token Service for an access token. Cobranch stores no key.

1. Create a workload identity pool and an OIDC provider whose issuer is the organization's (`<REST API URL>/v1/oidc/orgs/<organization ID>`, as for [a job](run-id-tokens.md#google-cloud)). Map the claims you grant on, and refuse every other repository:

   ```sh
   gcloud iam workload-identity-pools create cobranch --location=global
   gcloud iam workload-identity-pools providers create-oidc cobranch-deliveries \
     --location=global --workload-identity-pool=cobranch \
     --issuer-uri="<issuer>" \
     --attribute-mapping="google.subject=assertion.delivery_id,attribute.environment_id=assertion.environment_id,attribute.environment=assertion.environment,attribute.action=assertion.action" \
     --attribute-condition="assertion.repo_id == '<repository ID>'"
   ```

2. Let the environment read and write the bucket's objects, and nothing else. Grant on the environment's ID, which `GET /v1/orgs/<org>/repos/<repo>/environments` lists, rather than on its name:

   ```sh
   gcloud storage buckets add-iam-policy-binding gs://example-bucket \
     --role=roles/storage.objectUser \
     --member="principalSet://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/attribute.environment_id/<environment ID>"
   ```

   The pod reads each object's metadata, creates objects and writes over those whose rule overwrites, which Google counts as a delete. A root whose every rule has `overwrite: false` needs only `roles/storage.objectViewer` and `roles/storage.objectCreator`.
3. Name the provider in `main`'s `/cobranch.yaml`, as above. The audience is the provider's full name, for the token and for the exchange alike.
4. Deliver. The root's log lists each object as it goes, and a refusal carries the endpoint's own words, such as `invalid_grant` when the provider's condition turns the token away.

A stored service account key works too, where federation isn't set up: keep the key's JSON in a secret, grant the environment's principal Secret reader on it, and write `credentials: {key: {secret: <the secret's ID>}}`.

## Reading what a delivery published

- The delivery's page shows the root with its log, one line per object. A look that repaired something appears among the environment's deliveries with what had drifted as its reason.
- `GET /v1/orgs/<org>/repos/<repo>/deliveries/<number>/bucket-roots`, or the MCP tool `list_delivery_bucket_roots`, answers each root's state, its counts and each object with `written`, `unchanged` or `kept`, or for a dry delivery, which writes nothing, `missing` or `differs`.

## When it fails

| The root says | Do |
| --- | --- |
| `it waits for run #N of job ci/site, which keeps artifact dist` | Nothing: it starts when the run ends |
| `it takes artifact dist, and job ci/site has no run of this commit` | The job's trigger didn't match the delivered commit. On `main`, the job runs for the merge commit |
| `signing in with an ID token for …: exchanging the ID token at …: it answered 400: invalid_grant …` | The provider's condition or its issuer doesn't match the token |
| `writing <key>: … 403 …` | The environment's principal lacks a role on the bucket |
| `<path>'s key, <key>, is longer than a key may be, 1024 bytes` | Shorten the prefix or the path |

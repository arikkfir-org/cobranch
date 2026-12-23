# Publishing files to a bucket

A job builds files and keeps them as a [run artifact](run-artifacts.md); a **bucket root** syncs them to a prefix of an environment's bucket when the commit is delivered: it writes what is missing or changed and deletes what the artifact doesn't hold, unless the root says not to. The job holds no credentials for the bucket. The [design](../designs/bucket-delivery.mdx) says why and how.

```mermaid
flowchart LR
  J["A job keeps a directory"] --> A[("Run artifact")]
  A --> R["Bucket root<br/>in the environment's delivery"]
  R -->|"writes what is missing or changed"| B[("The bucket,<br/>under the root's prefix")]
  R -->|"then deletes what the artifact lacks<br/>(deleteAbsent)"| B
```

## A documentation site

The prefix holds the site and nothing else: a page the commit removed is deleted.

```yaml
jobs:
  ci/docs:
    on:
      push: {branches: [main]}
    image: alpine:3.22
    script: ./build-docs.sh /site
    artifacts: [{source: /site}]

delivery:
  roots:
    bucket:
      docs:
        source: {artifact: site}
        bucket: site
        prefix: docs/
        headers:
          "**": {Cache-Control: "public, max-age=300"}
          "assets/**": {Cache-Control: "public, max-age=31536000, immutable"}
  environments:
    production:
      branches: [main]
      buckets:
        site:
          url: gs://example-bucket
          credentials:
            idToken:
              audience: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/providers/cobranch-deliveries
              exchange:
                url: https://sts.googleapis.com/v1/token
                scope: https://www.googleapis.com/auth/devstorage.read_write
```

- **`deleteAbsent` is on by default,** so the root must write its `prefix`. `prefix: ""` makes the whole bucket the root's: everything in it that the artifact lacks is deleted.
- **Deletions come last,** once every file is written, and only under the prefix.
- **Every environment delivers the root,** so each names the root's bucket under its `buckets`. Where branches have an environment that publishes no files, hold the root to those that do with `environments: [production]` on it.
- **The environment names its buckets under `buckets`,** and the root says which one with `bucket`, also where there is one: see [several buckets](#several-buckets-in-one-environment).
- **A file takes every pattern that matches it,** in the order written, a later one's header over an earlier one's: `assets/app.js` is cached for a year, `index.html` for five minutes.

## A bundle named by its content, and the script that names it

Old bundles must stay, for clients that still hold last week's script: the root deletes nothing.

```yaml
jobs:
  ci/bundle:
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
      bundle:
        source: {artifact: dist}
        bucket: releases
        deleteAbsent: false
        headers:
          "bundles/**": {Cache-Control: "public, max-age=31536000, immutable"}
          "setup.sh": {Cache-Control: no-cache}
  environments:
    production:
      branches: [main]
      buckets:
        releases:
          url: gs://example-bucket
          credentials:
            idToken:
              audience: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/providers/cobranch-deliveries
              exchange:
                url: https://sts.googleapis.com/v1/token
                scope: https://www.googleapis.com/auth/devstorage.read_write
```

- **A bundle is written once.** It is named by its content, so the next delivery finds it unchanged and skips it.
- **Files are written by path,** so `bundles/…` is there before `setup.sh` names it. Where the names don't give the order you need, use two roots and `dependsOn`.
- **`setup.sh` is written when it changed,** content or header, and skipped otherwise.
- **Nothing is deleted.** Expire old bundles with the bucket's own lifecycle rules.

Both roots wait for their job's run of the delivered commit, on `main` the merge commit, and fail, saying why, when that run failed or kept nothing.

## Types and bytes

- **An object's `Content-Type` is its file's extension's,** from a fixed table: `.html`, `.css`, `.js`, `.json`, `.svg` (`image/svg+xml`), `.md` (`text/markdown`), `.sh` (`text/x-shellscript`), `.txt`, `.xml`, `.pdf`, `.wasm`, images, fonts and archives ([the whole table](../designs/bucket-delivery.mdx#cobranchyaml)). A pattern's `Content-Type` replaces it, and a file with any other extension gets what the store reads from its first bytes.
- **Files are stored byte for byte.** Nothing is compressed and no `Content-Encoding` is set unless a pattern sets one: a `.tar.gz` is `application/gzip`, and its checksum holds after a plain download.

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

2. Let the environment read, write and delete the bucket's objects, and nothing else. Grant on the environment's ID, which `GET /v1/orgs/<org>/repos/<repo>/environments` lists, rather than on its name:

   ```sh
   gcloud storage buckets add-iam-policy-binding gs://example-bucket \
     --role=roles/storage.objectUser \
     --member="principalSet://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/attribute.environment_id/<environment ID>"
   ```

   The pod reads each object's metadata, lists the prefix, creates objects, writes over those that changed, which Google counts as a delete, and deletes.
3. Name the provider in `main`'s `/cobranch.yaml`, as above. The audience is the provider's full name, for the token and for the exchange alike.
4. Deliver. The root's log lists each object as it goes, and a refusal carries the endpoint's own words, such as `invalid_grant` when the provider's condition turns the token away.

A stored service account key works too, where federation isn't set up: keep the key's JSON in a secret, grant the environment's principal Secret reader on it, and write `credentials: {key: {secret: <the secret's ID>}}`.

## Several buckets in one environment

An environment names its buckets under `buckets`, and each bucket root says which one it publishes to. They are roots of one delivery, so `dependsOn` orders them with each other and with the environment's other roots:

```yaml
delivery:
  roots:
    bucket:
      bundle: {source: {artifact: bundle}, bucket: releases, prefix: bundles/, deleteAbsent: false}
      pages: {source: {artifact: site}, bucket: site, prefix: "", dependsOn: [app]}
    helm:
      app: {path: deploy/chart, dependsOn: [bundle]}
  environments:
    production:
      branches: [main]
      buckets:
        releases: {url: gs://example-releases, credentials: {idToken: {…}}}
        site: {url: gs://example-site, credentials: {idToken: {…}}}
```

- **A bucket's name** is 1 to 40 lowercase letters, digits and `-`. It has its own `url` and `credentials`; `options.bucket` gives each what it leaves out.
- **Every bucket root names one,** with `bucket: <name>`, also where the environment names a single bucket. A name an environment that delivers the root lacks is refused at the push.
- **One identity signs in to them all.** Grant the environment's principal on each bucket, as [above](#signing-in-to-google-cloud-storage-with-an-id-token).
- **An environment's own `bucket` key is refused.** It once named one bucket for every root; write `buckets: {<name>: {…}}` in its place, and `bucket: <name>` on each bucket root ([the design](../designs/bucket-delivery.mdx#the-one-bucket-an-environment-once-named)).

## Between deliveries

Every `driftInterval` of the environment's buckets (the installation's drift interval by default), the prefix is synced again from the files the last delivery published: an object someone changed or removed is put back and, where the root deletes, one someone added is deleted.

## Reading what a delivery published

- The delivery's page shows the root's card above its log: its source, the bucket, its objects counted by state, and each object it wrote or deleted, or, for a dry delivery, would. The log has one line per object. A look that repaired something appears among the environment's deliveries with what had drifted as its reason.
- `GET /v1/orgs/<org>/repos/<repo>/deliveries/<number>/bucket-roots`, or the MCP tool `list_delivery_bucket_roots`, answers each root's state, its bucket's name and URL, its counts and each object with `written`, `unchanged` or `deleted`, or for a dry delivery, which changes nothing, `missing`, `differs` or `extra`.

## When it fails

| The root says | Do |
| --- | --- |
| `it waits for run #N of job ci/docs, which keeps artifact site` | Nothing: it starts when the run ends |
| `it takes artifact site, and job ci/docs has no run of this commit` | The job's trigger didn't match the delivered commit. On `main`, the job runs for the merge commit |
| `signing in with an ID token for …: exchanging the ID token at …: it answered 400: invalid_grant …` | The provider's condition or its issuer doesn't match the token |
| `writing <key>: … 403 …`, `deleting <key>: … 403 …` | The environment's principal lacks a role on the bucket |
| `<path>'s key, <key>, is longer than a key may be, 1024 bytes` | Shorten the prefix or the path |
| `artifact site of run #N holds no files` | The job kept an empty directory tree: fix the build |

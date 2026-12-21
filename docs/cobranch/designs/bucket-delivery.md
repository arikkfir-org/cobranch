# Bucket delivery

An environment publishes files to a bucket. A **bucket root** names an artifact a job kept, and each delivery writes the artifact's files to the environment's bucket, as it applies the environment's manifests and [copies its images](image-delivery.md). The job that makes the files holds no credentials for the bucket: only the environment signs in to it.

```mermaid
flowchart LR
  subgraph Run["A job's run"]
    Job["ci/site<br/>builds /dist"]
  end
  Job -->|"keeps"| Artifact[("Run artifact<br/>dist")]
  subgraph Delivery["An environment's delivery"]
    Root["Bucket root<br/>its own pod"]
  end
  Artifact -->|"takes, for the delivered commit"| Root
  Root -->|"1. bundles/** never overwritten"| Bucket[("The environment's bucket")]
  Root -->|"2. setup.sh, no-cache"| Bucket
  Root -->|"reports each object"| Cobranch["Cobranch<br/>the delivery's roots"]
```

## Why a root

- **The credentials are the environment's.** A job that uploads holds the bucket's credentials on every branch that can change the job. An environment's bucket and its credentials are read from `main`'s `/cobranch.yaml` alone, as its registry and its cluster are.
- **What is live is what was delivered.** The files a commit's delivery publishes are the files its jobs built for that commit, [by the run that kept them](run-artifacts.md#taking-a-delivery), and the delivery's page says what it wrote.
- **Order and headers matter.** A page that names a bundle by its hash must not be published before the bundle. The root's rules say what is written first, what is never written again, and which headers each file carries.

## `/cobranch.yaml`

```yaml
jobs:
  ci/site:
    on: {push: {branches: [main]}}
    script: make dist
    artifacts: [{source: /dist}]             # the artifact is named dist

delivery:
  roots:
    bucket:
      site:
        source: {artifact: dist}
        prefix: ""                           # what every key starts with; may name variables
        objects:                             # rules, in order; a file takes the first that matches it
          - paths: ["bundles/**"]
            cacheControl: "public, max-age=31536000, immutable"
            overwrite: false                 # an object that is there stays as it is
          - paths: ["setup.sh"]
            cacheControl: no-cache
  environments:
    production:
      branches: [main]
      bucket:
        url: gs://example-bucket
        driftInterval: 1h                    # how often its objects are looked at again
        credentials:
          idToken:
            audience: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>
            exchange:
              url: https://sts.googleapis.com/v1/token
              scope: https://www.googleapis.com/auth/devstorage.read_write
```

| Key | Read from | Holds |
| --- | --- | --- |
| `roots.bucket.<name>.source` | The delivered branch | `{artifact: <name>}`, an artifact a job of the file keeps. Nothing else is a source |
| `roots.bucket.<name>.prefix` | The delivered branch | What each object's key starts with, before the file's path in the artifact; may name [variables](delivery.md), and starts with no `/`. Empty by default |
| `roots.bucket.<name>.objects` | The delivered branch | At most 50 rules. A file takes the first rule whose `paths` match it, by the patterns `branches` takes (`*`, `**`, `?`, and `!` to exclude) |
| `objects[].cacheControl`, `contentType` | The delivered branch | The headers the rule's objects carry. Without `contentType`, the type the file's extension names, and otherwise what the store reads from its content |
| `objects[].overwrite` | The delivered branch | `false` leaves an object that is there as it is, whatever it holds. `true` by default |
| `roots.bucket.<name>.dependsOn` | The delivered branch | The roots that succeed before it starts, of any kind |
| `environments.<name>.bucket.url`, `options.bucket.url` | `main` | The bucket, as [Go Cloud](https://gocloud.dev/howto/blob/) names it: `gs://<bucket>`. Google Cloud Storage is the one store today, and any other scheme is refused with its line |
| `…bucket.driftInterval` | `main` | How often the objects an environment published are [looked at again](#drift), from `1m` to `24h`. The installation's `delivery.driftInterval` by default |
| `…bucket.credentials` | `main` | `idToken`, [as a registry's](image-delivery.md#id-tokens), or `key: {secret: <ID>}`, a secret that holds a service account's key, which the environment's principal reads. A key is never written in the file |

Two bucket roots of one file write under prefixes of their own: a root whose prefix starts another's is refused when the delivery is planned, so no two roots answer for one key.

## A delivery

```mermaid
sequenceDiagram
  participant Controller
  participant Pod as Root's pod (cobranch bucket)
  participant API as REST API
  participant Bucket
  Controller->>Controller: plan the root, find the run that kept its artifact
  Note over Controller: waits while that run runs, fails when it kept none
  Controller->>Pod: start, with the run, the rules and the delivery's token
  Pod->>API: report: publishing
  Pod->>API: download the artifact, unpack it
  Pod->>API: ID token, exchanged for an access token (or the stored key)
  loop each file, rule by rule, by path within a rule
    Pod->>Bucket: read the object's size, MD5 and headers
    alt missing, or it differs and its rule overwrites
      Pod->>Bucket: write the file with its headers
    end
  end
  Pod->>API: report: published or unchanged, with each object
  Controller->>Controller: the root succeeds with its pod
```

- **Order.** Files are written rule by rule, in the rules' order, and by path within a rule. Files no rule matches are written last, over what is there, with no `Cache-Control`.
- **Unchanged objects are skipped.** An object is as its file is when the store reports the file's size and MD5, the rule's `Cache-Control`, and the `contentType` the rule or the extension names. Anything else is written again, so a changed header alone republishes the file.
- **`overwrite: false`** leaves an object that exists, without reading the file. The write itself is conditional, so a writer that got there first wins too. The object is reported `kept`, and is never drift.
- **Nothing is deleted.** A file a later commit no longer builds stays in the bucket. See [decisions](#decisions).
- **A failure stops the root.** What it wrote stays, and the report says what was written before it failed. The next delivery skips what is already there.
- **Dry mode** plans and writes nothing: the pod reads each object and reports `missing` or `differs`, the root is `pending`, and the delivery says which objects it would write and leaves the environment in drift, as [a dry delivery of images](image-delivery.md) does.
- **Teardown leaves the objects,** as it leaves images: a deleted branch's files may be what something still reads, and the bucket's own lifecycle rules are the place to expire them.

The pod is Cobranch's own image, in the organization's job namespace, for at most `delivery.image.timeout`: an upload and a copy are the same kind of work, and get one bound. It is never the controller, and it signs in only as the root's credentials: it reads no default credentials and no metadata server, so nothing of the installation's own blob store reaches a root.

## The artifact

A bucket root takes its artifact exactly as [an image root does](image-delivery.md#an-image-a-job-kept), by the same code: the latest run of the keeping job at the delivered commit, which on `main` is the merge commit. It waits, saying for which run, while that run runs, and fails with the reason when the run failed or kept none. The delivery records the run, and the artifact isn't expired while that delivery runs, or while it is the one a living environment's files were last published by: [a look](#drift) writes from it.

Only regular files are published. Links and other special files in the artifact are skipped, and the log says so.

## Drift

```mermaid
flowchart LR
  D["Delivery of a commit<br/>succeeds"] -->|"the environment holds its bucket roots"| E[("Environment<br/>buckets_delivery_id")]
  E -->|"every driftInterval, while in sync"| L["Look: a resync<br/>with that delivery's roots and runs"]
  L --> P["Root's pod<br/>publishes again"]
  A[("The artifact that delivery took<br/>held while the environment lives")] --> P
  P -->|"writes what is missing or changed"| B[("Bucket")]
  P -->|"reports each object"| R["The look's reason:<br/>what had drifted"]
```

Between deliveries, the objects an environment published are looked at again, every `bucket.driftInterval`, by the same schedule that [looks at its images and its Terraform roots](delivery-reconciliation.md#terraform-roots).

- **A look is the delivery's publish, run again.** It is a resync whose bucket roots are those the last delivery of a commit to succeed planned, each with the run that delivery took its artifact from. Its pod does what a delivery's does: an object that is missing, or whose content or headers changed, is written again from the artifact, and the rest are skipped. There is one code path, so a look and a delivery can't disagree on what an object should hold.
- **It repairs in place.** The environment stays in sync while a look runs and after it wrote. The look's reason says what had drifted: `drift: object site/setup.sh of gs://example-bucket/site/ was missing or changed, and is written again`.
- **`overwrite: false` objects are never drift:** one that is there is kept whatever it holds, and one that is gone is written again.
- **Objects the delivery didn't publish aren't looked at.** A look reads the keys of the artifact's files and nothing else in the bucket.
- **The artifact is held.** It isn't expired while the environment lives and its files are that delivery's. The next delivery of a commit takes its own artifact and releases the last one.
- **In dry mode a look only looks:** an object that is missing or changed leaves the environment in drift, and one look that finds every object in place brings it back.
- **A look that fails** is retried by a delivery of the branch's head, with the backoff every failed delivery gets.
- **Paused environments aren't looked at.**
- **A look's ID token says `action: plan`,** as a look at images does, though it writes. Grant on the environment, not on the action.

## What a root reports

The delivery's page lists the root with its state and its log, as it does any root. `GET …/deliveries/{n}/bucket-roots`, and the MCP tool `list_delivery_bucket_roots`, answer each root's report:

| Field | Holds |
| --- | --- |
| `state` | `publishing`, then `published` (it wrote at least one object), `unchanged` (none), `pending` (a dry delivery would write some) or `failed` |
| `source` | `artifact <name> of run #<number>` |
| `destination` | The bucket's URL and the root's prefix |
| `counts` | How many objects it found in each state |
| `objects` | Each object's key with `written`, `unchanged`, `kept`, `missing` or `differs`. The first 1,000, those written or to write first; the log names every one |

GraphQL lists the root among a delivery's roots, with kind `BUCKET`; the report itself is REST's, as image roots' is.

## ID tokens

A bucket's `idToken` is [a registry's](image-delivery.md#id-tokens), parsed and exchanged by the same code: the pod asks Cobranch for the delivery's ID token for `audience`, exchanges it at `exchange.url` (RFC 8693), and uses the access token it gets as its credentials for the bucket. It asks again every 15 minutes, well within the hour Google gives a token. The token's claims are a delivery's (`repo_id`, `environment`, `environment_id`, `ref`, `sha`, `action`), so whoever runs the endpoint decides which environment may write to which bucket. [Publishing files to a bucket](../guides/publishing-files.md) sets it up on Google Cloud.

## Decisions

| Decision | Why | Rejected |
| --- | --- | --- |
| A root kind of its own, run by the delivery | The environment's credentials stay on `main`, and what is live is what was delivered | **A job that signs in itself:** any branch that changes the job holds the bucket's credentials, and nothing records what is live. **A Terraform root with one resource per file:** state for files that are already content-addressed, a provider per store, and no ordering between files |
| Nothing is deleted, and there is no `prune` key | Published files are read by clients Cobranch doesn't know, such as a page cached yesterday that still names last week's bundle. Removing them is rarely what a delivery should do, and never safely by default | **Prune by default,** as an `rsync --delete` would: one wrong prefix empties a bucket. A `prune` key can come once a case asks for it, off by default and held to the root's prefix |
| Rules in order, first match wins | The order of writes is the point: content-addressed files first, the files that name them after | Sorting by a `priority` number, or one root per group with `dependsOn`: more to write for the same order |
| Compare by size, MD5 and headers, as the store reports them | One read of metadata per object, and no download | Comparing by a manifest Cobranch keeps: it says what was written, not what the bucket holds |
| Google Cloud Storage alone, through Go Cloud | It is the case that asked. Go Cloud opens the others by URL too, but each signs in its own way | S3 and Azure with static keys: they would work for writes, but nobody has run them, and their `IfNotExist` and MD5 behave differently enough to need tests against the real stores |
| A stored key is a secret's ID, never a value | A service account's key in Git is leaked | A literal, as a registry's password may be |
| A look runs the publish again, from the held artifact | One code path decides what an object should hold, and the files are there to write from | **Recording each object's MD5 on the delivery and only comparing:** it finds drift but can't repair it without the artifact, and keeps a second copy of what the artifact already says. **Queueing a delivery of the head to repair:** it would wait for the keeper's run again, and can publish another commit's files than the one that drifted |
| One timeout with image roots | Same kind of work, one bound for the operator | A `delivery.bucket.timeout` of its own: a knob nobody asked for |
| Teardown leaves the objects | As for images | Deleting the prefix on teardown: the same risk as prune |

## Security and failure modes

- **A branch can't choose the bucket or the credentials:** both are read from `main`. A branch chooses what is published under the prefix its root names, which is what delivering a branch means.
- **The pod holds the key or the token, and the delivery's own token,** and its log masks them. It runs no code of the repository's.
- **An artifact can't make the pod read outside itself:** files are read through a root of the artifact's directory, and links aren't followed.
- **Keys** are at most 1,024 bytes, as the stores take them: a longer one fails the root before it writes.
- **A secret that is gone, or that the environment may not read,** fails the root, saying which.
- **The bucket refuses a write:** the root fails with the store's error, and what it wrote stays.

## Rollout

Migration `00144_bucket_roots.sql` adds the root kind, `deliveries.buckets` and table `delivery_bucket_roots`, and `00145_bucket_drift.sql` what an environment keeps for its looks. An environment that published before `00145` is looked at from its next delivery of a commit on. Nothing changes for a file that declares no bucket root. The chart is unchanged: the pod is the image the installation already runs, and it reaches the store as an image root's pod reaches a registry.

## Slices

| Slice | Holds |
| --- | --- |
| 1 | The keys, planning, the pod and `cobranch bucket`, uploads by rule, reports through REST and MCP, dry mode, and the hold on the artifact while a delivery runs |
| 2 | [Drift](#drift): looks at what the last delivery published, `driftInterval`, and the hold while the environment's files are that delivery's |

## Open questions

- **Not yet run against a real bucket.** Uploads are tested against Go Cloud's file store; the sign-in to Google with an exchanged token follows Google's documentation of workload identity federation with direct access to Cloud Storage.
- **Other stores,** once a case asks: S3 and Azure sign in differently, and each needs its own run.
- **A `prune` key,** if a case needs removed files to go.

# Bucket delivery

An environment syncs files to a bucket, or to several. A **bucket root** names an artifact a job kept and a prefix of one of the environment's buckets, and each delivery makes the prefix hold the artifact's files: it writes what is missing or changed and, unless told not to, deletes what the artifact doesn't hold. It is a plain synchronizer of one directory to another, as `rsync --delete` is. The job that makes the files holds no credentials for the bucket: only the environment signs in to it.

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
  Root -->|"1. writes what is missing or changed, by path"| Bucket[("The environment's bucket<br/>under the root's prefix")]
  Root -->|"2. deletes what the artifact lacks"| Bucket
  Root -->|"reports each object"| Cobranch["Cobranch<br/>the delivery's roots"]
```

## Why a root

- **The credentials are the environment's.** A job that uploads holds the bucket's credentials on every branch that can change the job. An environment's bucket and its credentials are read from `main`'s `/cobranch.yaml` alone, as its registry and its cluster are.
- **What is live is what was delivered.** The files a commit's delivery publishes are the files its jobs built for that commit, [by the run that kept them](run-artifacts.md#taking-a-delivery), and the delivery's page says what it wrote and deleted.
- **A prefix is the root's.** What the artifact holds is there, and what it doesn't is gone, so a removed page stops being served without anyone cleaning up.

## `/cobranch.yaml`

```yaml
jobs:
  ci/docs:
    on: {push: {branches: [main]}}
    script: make docs
    artifacts: [{source: /site}]             # the artifact is named site

delivery:
  roots:
    bucket:
      docs:
        source: {artifact: site}
        prefix: docs/                        # what every key starts with; may name variables
        deleteAbsent: true                   # the default: objects under docs/ the artifact lacks are deleted
        headers:                             # by pattern of the files' paths
          "**": {Cache-Control: "public, max-age=300"}
          "assets/**": {Cache-Control: "public, max-age=31536000, immutable"}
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
| `roots.bucket.<name>.bucket` | The delivered branch | Which of its environment's `buckets` it publishes to, by name. Required where the environment names `buckets`, refused where it names one `bucket`: [several buckets](#several-buckets) |
| `roots.bucket.<name>.prefix` | The delivered branch | What each object's key starts with, before the file's path in the artifact; may name [variables](delivery.md), and starts with no `/`. `""` is the whole bucket. Required while `deleteAbsent` is on |
| `roots.bucket.<name>.deleteAbsent` | The delivered branch | Whether objects under `prefix` that the artifact holds no file for are deleted. `true` by default |
| `roots.bucket.<name>.headers` | The delivered branch | At most 50 patterns of files' paths (`*`, `**`, `?`), each with the headers its objects carry: `Cache-Control`, `Content-Type`, `Content-Disposition`, `Content-Encoding` and `Content-Language`, those a store takes through Go Cloud |
| `roots.bucket.<name>.dependsOn` | The delivered branch | The roots that succeed before it starts, of any kind |
| `roots.bucket.<name>.environments` | The delivered branch | The environments that deliver it; every environment without it. An environment it doesn't name needs no `bucket` for it: [a root for some environments](delivery-reconciliation.md#a-root-for-some-environments) |
| `environments.<name>.buckets.<bucket>` | `main` | A bucket of the environment, by a name of 1 to 40 lowercase letters, digits and `-`: its `url`, `credentials` and `driftInterval`, each `options.bucket`'s where it sets none |
| `environments.<name>.bucket` | `main` | The environment's one bucket, with the same keys. Deprecated, and never beside `buckets`: [moving from `bucket` to `buckets`](#moving-from-bucket-to-buckets) |
| `…url`, `options.bucket.url` | `main` | The bucket, as [Go Cloud](https://gocloud.dev/howto/blob/) names it: `gs://<bucket>`. Google Cloud Storage is the one store today, and any other scheme is refused with its line |
| `…driftInterval` | `main` | How often the objects an environment published are [looked at again](#drift), from `1m` to `24h`. The installation's `delivery.driftInterval` by default. One look syncs every bucket of an environment, so its `buckets` share one interval: buckets that differ, one set beside one left to the default included, are refused with their line |
| `…credentials` | `main` | `idToken`, [as a registry's](image-delivery.md#id-tokens), or `key: {secret: <ID>}`, a secret that holds a service account's key, which the environment's principal reads. A key is never written in the file |

- **Headers.** A file takes the headers of every pattern that matches it, in the order the file writes them, a later pattern's header over an earlier one's. So a general pattern comes first and its exceptions after it, and no two patterns are ever ambiguous.
- **Content-Type comes from the extension.** Where no pattern sets one, an object carries the type Cobranch's own table names for its file's extension, whatever its case: `html` and `htm`, `css`, `js` and `mjs`, `json`, `map`, `webmanifest`, `xml`, `txt`, `md` (`text/markdown`), `sh` (`text/x-shellscript`), `yaml` and `yml`, `csv`, `svg`, `png`, `jpg` and `jpeg`, `gif`, `webp`, `avif`, `ico`, `woff`, `woff2`, `ttf`, `otf`, `pdf`, `wasm`, `gz` and `tgz` (`application/gzip`), `tar` and `zip`. Text types say `charset=utf-8`. Only a file with another extension, or none, is left to the store, which reads its type from its first bytes.
- **Bytes are stored as they are.** Cobranch sets no `Content-Encoding` of its own, compresses nothing and sets no per-object access: a `.tar.gz` is stored as `application/gzip` and served byte for byte, so its checksum holds after a plain download. An object that carries a `Content-Encoding` the root doesn't name is written again without it.
- **A root that deletes says where.** `deleteAbsent` is on by default, and a root that leaves it on must write its `prefix`. A root at the bucket's top writes `prefix: ""`, which says the whole bucket is the root's: every object in it that the artifact lacks is deleted. That is too sharp to be what a forgotten key means, so it is never the default.
- **Prefixes hold none of each other's objects.** Two bucket roots of one file that name the same bucket, or none, and whose prefixes are one, or where one starts the other, are refused with the file. A delivery's plan refuses them again by the bucket's URL, once their variables are expanded, which also catches two names of one bucket. Two roots to two buckets may share a prefix. Deletion is confined to the root's prefix, so no root deletes another's objects. The same bucket shared by two environments, or by two repositories, is the operator's to keep apart by prefix: Cobranch sees one file at a time.

## Several buckets

```mermaid
flowchart LR
  subgraph Production["Environment production, one delivery"]
    X["Bucket root bundle<br/>bucket: releases"] --> App["Helm root app<br/>dependsOn: bundle"] --> Z["Bucket root pages<br/>bucket: site, dependsOn: app"]
  end
  X -->|"syncs"| Y[("gs://example-releases")]
  Z -->|"syncs"| W[("gs://example-site")]
```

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
        site: {url: gs://example-site, credentials: {key: {secret: <ID>}}}
```

- **The environment names its buckets, the root names one of them.** `buckets` is read from `main`, as `bucket` is: a name is all a branch can say about where its files go.
- **A root always names its bucket** where the environment names `buckets`, even where it names one: a second bucket added later then changes no root's destination.
- **The name must be one of every environment's that delivers the root.** A push is refused with the file's line where the same file's environments lack it. A delivery is planned against `main`'s environments, so its plan checks again, and fails the root with `its bucket key names cdn, which environment production doesn't name under buckets`.
- **Each bucket has its own credentials,** and so its own `key` secret, or its own `idToken` exchange. The ID token itself is unchanged: one identity per environment's delivery, which the operator grants on each bucket.
- **`options.bucket` is each bucket's default,** key by key. In practice that is the credentials or the drift interval, which an environment's buckets share: a `url` there would be several names of one bucket.
- **One status, one order.** The roots of several buckets are roots of one delivery, so `dependsOn` joins them with each other and with roots of other kinds, and the environment is in sync when all of them are.
- **A delivery records the bucket it published to,** by name and URL. [A look](#drift) syncs to the recorded URL with the recorded credentials. A bucket renamed, or moved to another URL, in `main` moves nothing by itself: the next delivery of a commit plans against the new file, and fails as above if a root still writes the old name.

### Moving from `bucket` to `buckets`

`environments.<name>.bucket` is deprecated. It works unchanged until its users have moved, and is then removed ([ENG-537](https://linear.app/arikkfir/issue/ENG-537)).

| Before | After |
| --- | --- |
| `environments.production.bucket: {url: …, credentials: …}` | `environments.production.buckets: {site: {url: …, credentials: …}}` |
| `roots.bucket.docs: {source: …, prefix: docs/}` | `roots.bucket.docs: {source: …, bucket: site, prefix: docs/}` |

1. Rename the key in every environment that delivers the file's bucket roots, giving the bucket the same name in each.
2. Write `bucket: <name>` on every bucket root, in the same change: a root that names a bucket is refused where an environment still names one `bucket`, and a root that names none is refused where one names `buckets`.
3. Merge. A branch pushed before the merge fails its bucket roots' plans, saying which key to write, until it takes `main`'s file in.

The bucket's URL, its credentials and the objects are unchanged, so the first delivery after the move finds every object as it is and writes nothing.

## A delivery

```mermaid
sequenceDiagram
  participant Controller
  participant Pod as Root's pod (cobranch bucket)
  participant API as REST API
  participant Bucket
  Controller->>Controller: plan the root, find the run that kept its artifact
  Note over Controller: waits while that run runs, fails when it kept none
  Controller->>Pod: start, with the run, the headers and the delivery's token
  Pod->>API: report: publishing
  Pod->>API: download the artifact, unpack it
  Pod->>API: ID token, exchanged for an access token (or the stored key)
  loop each file, by path
    Pod->>Bucket: read the object's size, MD5 and headers
    alt missing, or it differs
      Pod->>Bucket: write the file with its headers
    end
  end
  opt deleteAbsent
    Pod->>Bucket: list the prefix
    Pod->>Bucket: delete each object the artifact holds no file for
  end
  Pod->>API: report: published or unchanged, with each object
  Controller->>Controller: the root succeeds with its pod
```

- **Order.** Files are written by path, and deletions come last, by key, once every file is written: nothing a reader still follows goes before what replaces it is there. A sync has no other order. Files that must be there before others are roots of their own, joined by `dependsOn`.
- **Unchanged objects are skipped.** An object is as its file is when the store reports the file's size and MD5 and the headers the root gives it. Anything else is written again, so a changed header alone republishes the file. A file named by its content, such as `bundles/<sha256>.tar.gz`, is written once and skipped ever after: it needs no key of its own.
- **Deletion is confined to the prefix.** The pod lists the keys that start with the root's prefix, and deletes those it wrote no file for. It reads nothing else of the bucket.
- **A failure stops the root.** What it wrote stays, and the report says what was done before it failed. A write that fails deletes nothing, since deletions come after the last write; a deletion that fails leaves the earlier deletions done. The next delivery skips what is already there.
- **An artifact without files fails the root.** A job keeps no empty directory, so this is a broken artifact and not a reason to empty a prefix.
- **Dry mode** plans and changes nothing: the pod reads each object and reports `missing`, `differs` or, where the root deletes, `extra`; the root is `pending`, and the delivery says which objects it would write and delete and leaves the environment in drift, as [a dry delivery of images](image-delivery.md) does.
- **Teardown leaves the objects,** as it leaves images, whether or not the root deletes: an environment that goes says nothing about who still reads its files, and a prefix emptied because a branch was deleted can't be put back. The bucket's own lifecycle rules, or its owner, expire them.
- **Stale caches are the bucket's owner's.** A deleted object may be served by a cache until its `Cache-Control` runs out; Cobranch purges nothing.

The pod is Cobranch's own image, in the organization's job namespace, for at most `delivery.image.timeout`: a sync and a copy are the same kind of work, and get one bound. It is never the controller, and it signs in only as the root's credentials: it reads no default credentials and no metadata server, so nothing of the installation's own blob store reaches a root.

## The artifact

A bucket root takes its artifact exactly as [an image root does](image-delivery.md#an-image-a-job-kept), by the same code: the latest run of the keeping job at the delivered commit, which on `main` is the merge commit. It waits, saying for which run, while that run runs, and fails with the reason when the run failed or kept none. The delivery records the run, and the artifact isn't expired while that delivery runs, or while it is the one a living environment's files were last published by: [a look](#drift) syncs from it.

Only regular files are published. Links and other special files in the artifact are skipped, and the log says so.

## Drift

```mermaid
flowchart LR
  D["Delivery of a commit<br/>succeeds"] -->|"the environment holds its bucket roots"| E[("Environment<br/>buckets_delivery_id")]
  E -->|"every driftInterval, while in sync"| L["Look: a resync<br/>with that delivery's roots and runs"]
  L --> P["Root's pod<br/>syncs again"]
  A[("The artifact that delivery took<br/>held while the environment lives")] --> P
  P -->|"writes what is missing or changed,<br/>deletes what has no file"| B[("Bucket")]
  P -->|"reports each object"| R["The look's reason:<br/>what had drifted"]
```

Between deliveries, the objects an environment published are looked at again, every `bucket.driftInterval`, by the same schedule that [looks at its images and its Terraform roots](delivery-reconciliation.md#terraform-roots).

- **A look is the delivery's sync, run again.** It is a resync whose bucket roots are those the last delivery of a commit to succeed planned, each with the run that delivery took its artifact from. Its pod does what a delivery's does. There is one code path, so a look and a delivery can't disagree on what a prefix should hold.
- **It repairs in place.** The environment stays in sync while a look runs and after it changed something. The look's reason says what had drifted: `drift: object docs/index.html of gs://example-bucket/docs/ was missing or changed, and is written again`.
- **An object the artifact lacks is drift only where the root deletes.** With `deleteAbsent` on, an object someone added under the prefix is deleted by the next look, and named in its reason. With it off, such objects aren't listed at all.
- **The artifact is held.** It isn't expired while the environment lives and its files are that delivery's. The next delivery of a commit takes its own artifact and releases the last one.
- **In dry mode a look only looks:** an object that is missing, changed or, where the root deletes, without a file leaves the environment in drift, and one look that finds the prefix as the artifact is brings it back.
- **A look that fails** is retried by a delivery of the branch's head, with the backoff every failed delivery gets.
- **Paused environments aren't looked at.**
- **A look's ID token says `action: plan`,** as a look at images does, though it writes. Grant on the environment, not on the action.

## What a root reports

The delivery's page lists the root with its state and its log, as it does any root, and shows its report in a card above the log: its source, its bucket's name and URL, its objects counted by state, and the objects it changed, the unchanged counted and not listed. `GET …/deliveries/{n}/bucket-roots`, and the MCP tool `list_delivery_bucket_roots`, answer each root's report:

| Field | Holds |
| --- | --- |
| `state` | `publishing`, then `published` (it wrote or deleted at least one object), `unchanged` (neither), `pending` (a dry delivery would) or `failed` |
| `source` | `artifact <name> of run #<number>` |
| `bucket` | The bucket's name among its environment's `buckets`; left out where the environment names one `bucket` |
| `destination` | The bucket's URL and the root's prefix |
| `counts` | How many objects it found in each state |
| `objects` | Each object's key with `written`, `unchanged` or `deleted`, or from a pod that only looked `missing`, `differs` or `extra`. The first 1,000, those changed or to change first; the log names every one |

GraphQL lists the root among a delivery's roots, with kind `BUCKET`; the report itself is REST's, as image roots' is.

## ID tokens

A bucket's `idToken` is [a registry's](image-delivery.md#id-tokens), parsed and exchanged by the same code: the pod asks Cobranch for the delivery's ID token for `audience`, exchanges it at `exchange.url` (RFC 8693), and uses the access token it gets as its credentials for the bucket. It asks again every 15 minutes, well within the hour Google gives a token. The token's claims are a delivery's (`repo_id`, `environment`, `environment_id`, `ref`, `sha`, `action`), so whoever runs the endpoint decides which environment may write to which bucket. [Publishing files to a bucket](../guides/publishing-files.md) sets it up on Google Cloud.

## Decisions

| Decision | Why | Rejected |
| --- | --- | --- |
| A root kind of its own, run by the delivery | The environment's credentials stay on `main`, and what is live is what was delivered | **A job that signs in itself:** any branch that changes the job holds the bucket's credentials, and nothing records what is live. **A Terraform root with one resource per file:** state for files the artifact already lists, a provider per store, and a plan of thousands of resources for a site |
| A sync that deletes by default (the owner, 2026-12-21) | A docs site whose removed pages stay served is wrong, and a synchronizer that leaves them is half of one. The bundle case, where old files must stay, turns it off in one line | **Never deleting, with a `prune` key off by default,** as first built: every site would need the key, and forget it. **Prune by default without a required prefix:** see the next row |
| A root that deletes must write its prefix | With deletion on, an empty prefix makes the whole bucket the root's. One key forgotten would empty a bucket other things share | An empty prefix by default: the sharpest reading for the commonest omission. Refusing an empty prefix outright: a bucket that is one site's is a fair case |
| Deletions after every write, and none when a write failed | A reader never finds a page gone before its replacement is there, and a failed sync loses nothing | Deleting first, or as it goes: a window, or a half-synced prefix with pages missing |
| `headers` by pattern, every match applied in the file's order | It is read top to bottom and never ambiguous, and a general rule with exceptions is two lines | **Most specific wins:** which of `docs/**/*.html` and `**/index.html` is more specific has no answer everyone expects. **Refusing overlaps:** whether two globs overlap can't be told cheaply, and `**` with an exception is the usual case |
| No `overwrite` key and no ordered rules (the owner, 2026-12-21) | A sync skips what is unchanged, which is all a content-named file needs, and ordering belongs to `dependsOn` | The first build's `objects` rules, written in order with `overwrite: false`: more keys than a synchronizer has |
| Content-Type from a table of Cobranch's own | The same file gets the same type on every installation, and an SVG is an image and Markdown is Markdown | **Go's `mime.TypeByExtension`:** it reads the image's system tables, so the answer changes with the image. **The store's sniffing alone:** an SVG is stored as XML and Markdown as plain text |
| Compare by size, MD5 and headers, as the store reports them | One read of metadata per object, and no download | Comparing by a manifest Cobranch keeps: it says what was written, not what the bucket holds |
| A look runs the sync again, from the held artifact | One code path decides what a prefix should hold, and the files are there to write from | **Recording each object's MD5 on the delivery and only comparing:** it finds drift but can't repair it without the artifact. **Queueing a delivery of the head to repair:** it would wait for the keeper's run again, and can publish another commit's files than the one that drifted |
| An environment names several buckets, and a root names one ([ENG-536](https://linear.app/arikkfir/issue/ENG-536)) | A bundle and the pages that link it are one production: one delivery, one status, one identity, and `dependsOn` between them and the chart that serves them | **A second environment per bucket:** `dependsOn` can't cross environments, and one production becomes two identities and two statuses. **A URL on the root:** the bucket and its credentials are `main`'s to say, not a branch's |
| A root must name its bucket even where `buckets` names one | Adding a second bucket then moves no root | The only bucket by default: the destination of a root that says nothing would change with a line added elsewhere |
| A look syncs to the bucket its delivery recorded | A look is that delivery's sync run again, credentials included, as it was with one bucket | **Resolving the name against `main`'s current file:** a look would publish a commit's files to a bucket no delivery of it planned, with no push to say why |
| Google Cloud Storage alone, through Go Cloud | It is the case that asked. Go Cloud opens the others by URL too, but each signs in its own way | S3 and Azure with static keys: they would work, but nobody has run them, and their MD5 and listing behave differently enough to need tests against the real stores |
| A stored key is a secret's ID, never a value | A service account's key in Git is leaked | A literal, as a registry's password may be |
| One timeout with image roots | Same kind of work, one bound for the operator | A `delivery.bucket.timeout` of its own: a knob nobody asked for |
| Teardown leaves the objects | As for images, and a deleted branch isn't a request to empty a prefix | Deleting the prefix on teardown where `deleteAbsent` is on: irreversible, and triggered by something as small as a renamed environment |

## Security and failure modes

- **A branch can't choose the bucket or the credentials:** both are read from `main`. A branch chooses the prefix its root syncs, what goes there, and whether the rest is deleted, which is what delivering a branch means: an environment whose branches aren't trusted with a whole bucket gets a bucket, or credentials, of its own.
- **The pod holds the key or the token, and the delivery's own token,** and its log masks them. It runs no code of the repository's.
- **An artifact can't make the pod read outside itself:** files are read through a root of the artifact's directory, and links aren't followed.
- **Keys** are at most 1,024 bytes, as the stores take them: a longer one fails the root before it writes.
- **A secret that is gone, or that the environment may not read,** fails the root, saying which.
- **The bucket refuses a write, a listing or a deletion:** the root fails with the store's error, and what it wrote stays.
- **Two syncs of one prefix at once** can't come from one environment, whose deliveries run one at a time. Two environments on one prefix would delete each other's files: give each its own.

## Rollout

Migration `00144_bucket_roots.sql` adds the root kind, `deliveries.buckets` and table `delivery_bucket_roots`, and `00145_bucket_drift.sql` what an environment keeps for its looks. Migration `00149_bucket_root_bucket.sql` adds the bucket's name to a root's report. Nothing changes for a file that declares no bucket root, nor for one whose environments name one `bucket`. The chart is unchanged: the pod is the image the installation already runs, and it reaches the store as an image root's pod reaches a registry.

The root was first built with `objects` rules and `overwrite`, and never deleted. Nothing used those keys before they became `headers` and `deleteAbsent`: a file that still writes `objects` is refused with its line.

## Slices

| Slice | Holds |
| --- | --- |
| 1 | The keys, planning, the pod and `cobranch bucket`, uploads, reports through REST and MCP, dry mode, and the hold on the artifact while a delivery runs |
| 2 | [Drift](#drift): looks at what the last delivery published, `driftInterval`, and the hold while the environment's files are that delivery's |
| 3 | The sync: `deleteAbsent` and `headers` in place of the ordered rules and `overwrite` |
| 4 | [Several buckets](#several-buckets): `buckets` on an environment and `bucket` on a root ([ENG-536](https://linear.app/arikkfir/issue/ENG-536)) |

## Open questions

- **Not yet run against a real bucket.** The sync is tested against Go Cloud's file store; the sign-in to Google with an exchanged token follows Google's documentation of workload identity federation with direct access to Cloud Storage.
- **Other stores,** once a case asks: S3 and Azure sign in differently, and each needs its own run.
- **Other headers,** such as custom metadata, once a case asks: Go Cloud takes a map of them.

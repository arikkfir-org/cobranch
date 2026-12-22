# Cobranch image delivery

**Status**: Agreed 2026-12-20 · v4 · Pull requests [391](https://github.com/arikkfir-org/cobranch/pull/391), [394](https://github.com/arikkfir-org/cobranch/pull/394) [395](https://github.com/arikkfir-org/cobranch/pull/395) and [400](https://github.com/arikkfir-org/cobranch/pull/400) · Adds a kind of root to [delivery reconciliation](delivery-reconciliation.md) · Uses [jobs](jobs.md) to build · Four slices, all built

A job builds an image and pushes it to a registry, or keeps it as a [run artifact](run-artifacts.md); an **image root** copies that image to the registry of each environment that delivers it. Delivery builds nothing: the image that reaches production is, digest for digest, the one the commit's jobs built and tested.

```mermaid
flowchart LR
  push([Push]) --> job[Job: build and push<br/>ci.example.com/acme/api:3b7d0c4]
  job --> gate{Jobs green?}
  gate -- no --> failed([Delivery fails])
  gate -- yes --> dev[Environment dev<br/>image root api]
  gate -- yes --> prod[Environment prod<br/>image root api]
  dev -- copy --> devreg[(dev.example.com/acme/api)]
  prod -- copy --> prodreg[(prod.example.com/acme/api)]
  prodreg --> app[Root app<br/>dependsOn: api]
```

## Why copy, and not build

- **One image.** A second build, of the same commit, makes a second image: other layers, another digest, and what ran in the tests is not what runs in production. A copy keeps the digest.
- **Building needs what delivery mustn't have.** A build runs the repository's code, as root in most builders. A job's pod is the place for that ([building images in a job](../guides/building-images.md)); a delivery's pod holds an environment's credentials.
- **A copy runs nothing of the image.** The pod reads manifests and layers from one registry and writes them to another.

## `/cobranch.yaml`

```yaml
# /cobranch.yaml
delivery:
  options:                                   # per kind, for every environment; from main only
    image:
      registry: dev.example.com/acme         # where image roots publish
      driftInterval: 1h                      # how often published tags are looked at again
      sources:                               # how to sign in to the registries roots copy from, by host
        ci.example.com:
          username: ci
          password: { secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63 }
  roots:                                     # named, by kind; from the delivered branch
    image:
      api:
        source: ci.example.com/acme/api:${commit.short}   # what a job pushed: a tag or a digest
        repository: api                      # under the environment's registry
        tags: ["${commit.short}", latest]    # one to 20
    manifests:
      app: { path: deploy, dependsOn: [api] }
  environments:                              # from main only
    dev:
      branches: ["**", "!main"]
      kubernetes: { namespace: "shop-${branch.slug}" }
    prod:
      branches: [main]
      kubernetes: { namespace: shop }
      image:                                 # over options.image
        registry: prod.example.com/acme
        credentials:
          username: robot
          password: { secret: 0195d3c4-0000-7000-8000-0000000000f1 }
```

A registry that takes short-lived tokens names an [ID token](#id-tokens) in the password's place, and Cobranch stores no password for it:

```yaml
        credentials:
          username: oauth2accesstoken
          idToken:
            audience: //iam.example.com/pools/cobranch/providers/cobranch   # whom Cobranch's token is for
            exchange:
              url: https://sts.example.com/v1/token   # an OAuth 2.0 token exchange endpoint, over https
              audience: //iam.example.com/pools/cobranch/providers/cobranch   # as the endpoint names it; the token's own when left out
              scope: https://www.example.com/auth/registry                    # the scopes to ask for, if it takes any
```

| Key                             | Read from           | Meaning                                                                                                                              |
|---------------------------------|---------------------|--------------------------------------------------------------------------------------------------------------------------------------|
| `roots.image.<name>.source`     | The delivered branch | The image to copy: registry, repository and a tag or `@sha256:` digest. Takes the [variables](delivery.md#variables). Or `{artifact: <name>}`: [an image a job kept](#an-image-a-job-kept) |
| `roots.image.<name>.repository` | The delivered branch | The repository under the environment's registry. Takes variables                                                                     |
| `roots.image.<name>.tags`       | The delivered branch | The tags to publish there, 1 to 20. Take variables                                                                                   |
| `…dependsOn`                    | The delivered branch | The roots that end first, of any kind, as for [every root](delivery-reconciliation.md#roots-as-a-graph)                              |
| `…environments`                | The delivered branch | The environments that deliver it; every environment without it, as for [every root](delivery-reconciliation.md#a-root-for-some-environments) |
| `image.registry`                | `main`              | The registry an environment publishes to: a host, with its port and a path if it has them. `options.image`, or the environment's own |
| `image.credentials`             | `main`              | A username, and a password or an `idToken`, for that registry                                                                        |
| `image.sources.<host>`          | `main`              | The same for a registry roots copy from, by its host and port. An environment's entry replaces the options' for that host            |
| `…idToken.audience`             | `main`              | The audience of the [ID token](#id-tokens) the root's pod asks Cobranch for, 255 characters at most                                  |
| `…idToken.exchange.url`         | `main`              | The token endpoint that trades the ID token for the registry's password, an `https` URL without credentials                          |
| `…idToken.exchange.audience`    | `main`              | The audience the endpoint is asked for. The token's own when left out                                                                |
| `…idToken.exchange.scope`       | `main`              | The scopes the endpoint is asked for. None when left out                                                                             |
| `image.driftInterval`           | `main`              | How often the tags an environment published are looked at again, one minute to 24 hours. Without it, the installation's `delivery.driftInterval` |

A username or a password is a string, or `{secret: <ID>}`: an organization or repository secret the environment's target reads, with Secret reader on it, as a Terraform root's `env` does. A string is taken as written, without variables. An environment needs `image.registry` exactly when the file declares an image root [it delivers](delivery-reconciliation.md#a-root-for-some-environments), and the check that refuses a file says which is missing.

Where an image goes, and every credential, is `main`'s to say: a branch chooses what to copy and under which name, never the registry it goes to or a secret. A source's credentials are sent only to the host `main` names them for, and a source on any other host is read as anyone, so a branch that names a host of its own gets no secret there. Two image roots of one environment may not publish the same tag.

## A delivery

```mermaid
sequenceDiagram
  participant C as Controller
  participant P as Root's pod<br/>cobranch image
  participant S as Source registry
  participant D as Destination registry
  participant A as REST API
  C->>C: Plan roots, expand variables,<br/>read the credentials' secrets as the target
  C->>P: Start, with the run and a token of the delivery
  P->>S: Resolve source
  S-->>P: Digest
  P->>A: copying (source digest)
  loop each tag
    P->>D: Resolve tag
    alt holds the source's digest
      D-->>P: present
    else holds another, or none
      P->>S: Read manifests and layers
      P->>D: Write them, then the tag
    end
  end
  P->>A: published or unchanged, with each destination
  C->>C: Pod succeeded: the root succeeded
```

- **The controller reaches no registry.** It plans the root, reads the secrets as the environment's target and starts the pod, in the organization's job namespace, under that namespace's NetworkPolicies: registries on the internet, and nothing of `jobs.egress.except`.
- **The pod** runs Cobranch's own image with `cobranch image`. It has no checkout: it reads nothing of the commit. Its run, the passwords included, is in the pod's Secret, and the passwords are masked in its log.
- **Registries are reached over TLS**, with a username and a password, or as anyone. The password is a stored one, or the access token an [ID token](#id-tokens) was exchanged for.
- **The root succeeds with its pod.** An environment of a file that declares no Kubernetes root has no namespace and ends `Applied`, whatever its image roots.
- **Dry mode** looks and copies nothing: the root ends `pending` where a tag lacks the source's digest.
- **A teardown leaves images.** A registry's tags outlive the environment that published them; nothing deletes them.
- **`delivery.image.timeout`** (30 minutes) bounds one root's copy.

## An image a job kept

A source may name a [run artifact](run-artifacts.md) in a registry's place: a job builds the image into a directory it keeps, as an [OCI image layout](https://github.com/opencontainers/image-spec/blob/v1.1.1/image-layout.md), and the root publishes it from there. No registry sits between the build and the environment's own, and the job holds no registry's credentials.

```yaml
# /cobranch.yaml
jobs:
  ci/image:
    on:
      push: {}
    artifacts:
      - source: /image                # the builder writes the layout here
        size: 2Gi
    script: make image                # the guide builds with kaniko
delivery:
  roots:
    image:
      api:
        source: { artifact: image }   # in a reference's place
        repository: api
        tags: ["${commit.short}"]
```

```mermaid
sequenceDiagram
  participant G as Push
  participant J as Run of ci/image
  participant C as Controller
  participant P as Root's pod<br/>cobranch image
  participant A as REST API
  participant D as Destination registry
  G->>J: queues the run, for the commit
  G->>C: queues the delivery, of the same commit
  C->>C: latest run of ci/image at the commit? running
  C->>C: root api waits: "it waits for run #4 of job ci/image, which keeps artifact image"
  J->>A: uploads artifact image, and succeeds
  C->>C: run #4 kept image: record it on the delivery
  C->>P: Start, with a volume for the archive and a token of the delivery
  P->>A: GET …/runs/4/artifacts/image/content
  A-->>P: the tar, or a 302 to the store
  P->>P: unpack, read index.json: one image, its digest
  P->>A: copying (source "artifact image of run #4", digest)
  P->>D: Write manifests and layers, then each tag
  P->>A: published
```

- **`source: {artifact: <name>}`** names an artifact a job of the same file keeps, the delivered branch's. The check refuses a name no job keeps, with its line, and any other key. A string source stays what it was.
- **Which run.** The latest run of the keeping job at the delivery's repository and commit, found as [a job that takes an artifact](run-artifacts.md#taking-the-run-waits) finds it, by one rule in one place (`runner.Keeper.Standing`). The controller looks once the root's `dependsOn` succeeded, and again on each pass while it waits.

  | That run | The root |
  | --- | --- |
  | Waiting, queued or running | Waits. Its reason says "it waits for run #4 of job ci/image, which keeps artifact image", where a root's state and reason show |
  | Succeeded, and kept the artifact | Starts. The run is recorded on the delivery (`deliveries.images`), and the source reads "artifact image of run #4" from then on |
  | Succeeded, and kept none (or it expired) | Fails: "it takes artifact image, and run #4 of job ci/image kept none (`<commit>`): a delivery takes the artifact kept for the commit it delivers, on main the merge commit" |
  | Failed or cancelled | Fails, the same way: "… run #4 of job ci/image failed …" |
  | None at the commit | Fails: "… job ci/image has no run of this commit …". The commit's runs are all queued by then: a delivery isn't started before its commit's push is processed, which queues them ([a commit's jobs come first](delivery-reconciliation.md#a-commits-jobs-come-first)) |

- **The commit is the delivery's.** A delivery of `main` delivers the merge commit, which is the [merge queue](merge-queue.md)'s candidate: the branch's jobs ran for it there, and the queue landed it only once they had all ended. So `main`'s delivery takes the artifact the candidate's run kept, the image that was tested, and the job needn't run on `main`. If it does, its run on `main` is the commit's latest, and the delivery waits for it and takes its artifact instead. The artifact of the branch's last commit is another commit's, and isn't taken.
- **The pod.** It gets one more volume, ephemeral and sized as the archive, a tenth more and 64 MiB, as a run's taken artifact does. `cobranch image` downloads the archive from the run's read route with the delivery's token and unpacks it there, with the code a run's restore uses, the first time it reads the source. The delivery's token reads its own repository, as it does to check a commit out, and so that repository's runs' artifacts and no other's.
- **One image.** The layout's `index.json` must list exactly one manifest: an image, or an image index, which is copied whole, every platform. A layout that lists none or several is refused, saying how many, since nothing says which to publish. The digest reported is that manifest's.
- **Dry mode** finds the run and reads the layout's digest, so it downloads the artifact, and copies nothing: the root ends `pending` where a tag lacks that digest.
- **Drift.** A look takes the run its delivery recorded, never a later one, and downloads the artifact only when a tag lacks the recorded digest. An artifact whose layout is another image than the one recorded is refused.
- **An artifact in use is kept.** Maintenance doesn't expire an artifact while a delivery that takes it runs, or while that delivery is the one a living environment's images were last published by (`environments.images_delivery_id`), however old it is: a repair needs it. The expiry query computes this from the deliveries' recorded runs; nothing is written on the artifact. Once the environment publishes from another delivery, or is torn down, the artifact expires as any other, by [its retention](run-artifacts.md#retention).

## Publishing a version

An [environment of tags](delivery.md#tags) publishes a version, the tag's name, from the image an environment of `main` already published for the tagged commit: nothing new, since `source` takes the variables, and no build.

```mermaid
sequenceDiagram
  participant M as Push to main
  participant P as Environment production
  participant T as Push of tag v1.2.0
  participant R as Environment release
  participant D as registry.example.com/acme/api
  M->>P: deliver 3b7d0c4
  P->>D: publish :3b7d0c4
  T->>R: deliver 3b7d0c4, tag v1.2.0
  R->>D: resolve :3b7d0c4, by digest
  R->>D: publish :v1.2.0, the same digest
```

```yaml
# /cobranch.yaml
delivery:
  options:
    image:
      registry: registry.example.com/acme
  roots:
    image:
      api:
        source: ci.example.com/acme/api:${commit.short}
        repository: api
        tags: ["${commit.short}"]
        environments: [production]
      api-version:
        source: registry.example.com/acme/api:${commit.short}
        repository: api
        tags: ["${tag}"]
        environments: [release]
  environments:
    production:
      branches: [main]
    release:
      tags: ["v*"]
      reachableFrom: main
```

- **A copy, by digest:** the version is, digest for digest, the image `production` published and the commit's jobs tested, however long ago: a registry keeps it, where a [run artifact](#an-image-a-job-kept) expires by its retention once no environment publishes from it.
- **`reachableFrom: main`** holds versions to commits that `main` reached, which `production` delivered once its jobs passed. A tag of a commit `main` never delivered finds no `:${commit.short}` to copy, and its root fails, naming the source.
- **Drift** holds what the newest delivery published: the look holds `:v1.2.0` to its digest; an older version's tag is no longer looked at.

## Drift

A tag is a name anyone with the registry's credentials can move or delete. Between deliveries, an environment's published tags are looked at again, and one that lacks its image is copied again.

```mermaid
sequenceDiagram
  participant C as Controller
  participant P as Root's pod<br/>cobranch image
  participant D as Destination registry
  participant S as Source registry
  participant A as REST API
  C->>C: Images due a look: queue a resync with the roots<br/>of the last delivery that published, each at its recorded digest
  C->>P: Start, with the run, the digest and a token of the resync
  loop each tag
    P->>D: Resolve tag
    alt holds the recorded digest
      D-->>P: present
    else holds another, or none
      P->>S: Read the image, by its digest
      P->>D: Write it, then the tag
    end
  end
  P->>A: published or unchanged, with each destination and what a copy replaced
  C->>C: Resync succeeded: in sync, its reason the drift it repaired
```

- **What is recorded.** An environment keeps which delivery of a commit last succeeded with image roots (`environments.images_delivery_id`). That delivery's plan (`deliveries.images`) says where its tags are and how to sign in, and its reports (`delivery_image_roots`) the digest each root's source had. Nothing is copied onto the environment.
- **When.** The schedule queues a look once the images were last looked at `image.driftInterval` ago or longer, for an environment in sync, or in drift in dry mode; never for a paused one, nor while a delivery of it works or waits. A look is a resync, as a [look at Terraform roots](delivery-reconciliation.md#drift) is, and one resync looks at both when both are due.
- **The digest, not the source's tag.** The look's roots name their source as `repository@sha256:…`, the recorded digest, and their pod holds every tag to it. A source tag that moved since changes nothing: what was delivered is what is restored.
- **The pod reaches the source only to copy.** With a recorded digest it asks the source's registry nothing until a tag lacks its image, so a look at tags that are in place needs no source, and a source its registry has since deleted fails only a repair.
- **Looking and repairing are one pod.** The pod that finds a tag without its image copies it there and then; the resync ends `Succeeded` and the environment is in sync again. The resync's reason names each tag that had drifted and what it held (`drift: image prod.example.com/acme/api:latest held sha256:…, and is copied again`), and each destination's report has `replacedDigest`, the digest the copy wrote over.
- **A copy that fails** fails its root and the resync. The environment then retries with backoff, each try a delivery of its branch's head, or of the tag an environment of tags was last given, and ends in `Error` once they run out, as for any root.
- **Dry mode** looks and copies nothing: the look's roots end `pending`, the environment is Out of sync, and a dry delivery of its branch's head, or its tag's commit, lists each tag (`image … is missing`, `image … holds sha256:…`). It is in sync again once a look finds every tag in place.
- **A look signs in as its delivery did,** with a password or with an [ID token](#id-tokens). The token is the look's own, and says `action: plan`, as every resync's does, whether or not its pod copies: a cloud that lets an environment push holds its trust to `environment_id` and `ref`, not to `action`, or a repair is refused and the look fails.
- **A dry delivery records too.** Its pods read each source's digest and copy nothing, so the looks that follow hold the tags to those digests, and say so while they lack them.

### What a root reports

| Root's state | When                                                        |
|--------------|-------------------------------------------------------------|
| `copying`    | The pod read the source's digest and started                |
| `published`  | It copied to at least one tag                               |
| `unchanged`  | Every tag held the source's digest already                  |
| `pending`    | A dry delivery, or a dry look, found a tag that lacks it    |
| `failed`     | The source isn't there, a registry refused, or a copy broke |

Each destination says `copied`, `present`, `missing` or `differs`, with the digest it holds, and `replacedDigest`, the digest a copy wrote over, when it wrote over one. `GET /v1/orgs/{org}/repos/{repo}/deliveries/{number}/image-roots` lists them, the MCP server's `list_delivery_image_roots` reads it, and a root's kind is `image` wherever roots are listed. The delivery's page shows the report in the root's card above its log: its source and digest, and each destination with what happened there. The pod reports with the delivery's token to `POST` of the same path.

## ID tokens

A registry that names `idToken` gets no stored password. The root's pod asks Cobranch for the delivery's [ID token](delivery-reconciliation.md#id-tokens), as a delivery's Terraform roots do, and trades it at the endpoint the credentials name for an access token, which is the registry's password for that copy.

```mermaid
sequenceDiagram
  participant P as Root's pod<br/>cobranch image
  participant A as REST API
  participant X as Token endpoint<br/>exchange.url
  participant R as Registry
  P->>A: GET …/deliveries/{n}/id-token?audience=… (delivery's token)
  A-->>P: ID token: environment, ref, commit, action
  P->>X: POST grant_type=token-exchange,<br/>subject_token=the ID token, audience, scope
  X->>A: Fetch the issuer's keys (cached)
  X-->>P: access_token
  P->>R: Sign in: username, access_token
```

- **The exchange is OAuth 2.0 token exchange** ([RFC 8693](https://www.rfc-editor.org/rfc/rfc8693)): a form `POST` with `grant_type` `urn:ietf:params:oauth:grant-type:token-exchange`, the ID token as `subject_token` of type `urn:ietf:params:oauth:token-type:id_token`, `requested_token_type` `urn:ietf:params:oauth:token-type:access_token`, `audience`, and `scope` when set. The answer's `access_token` is the password; the username is the one the credentials name. Cobranch names no cloud: whoever runs the endpoint decides what the token may do.
- **The token says the environment.** Its claims are a delivery's: `environment` and `environment_id`, `ref`, `sha`, and `action`, `apply` for a delivery of a commit and `plan` for a dry one. `workspace` is empty in a delivery that runs no Terraform root. A cloud can then let `prod` push and nothing else.
- **A delivery that runs image roots is issued tokens** while it runs, as one that runs Terraform roots is: `GET …/id-token` answered 404 to a delivery with neither. One that runs [bucket roots](bucket-delivery.md#id-tokens) is issued them the same way. The 60 an hour count for the delivery, whichever roots ask.
- **One exchange a side, at the pod's start.** A copy that outlasts the access token fails, and the next delivery copies what is left; a cloud's tokens usually live an hour, and `delivery.image.timeout` is 30 minutes.
- **Tokens stay where they are sent.** The endpoint is reached over `https` alone and no redirect is followed, so neither token reaches another host; the pod's log and its errors name the hosts and what they answered, never a token.

What is checked, and how: the request's shape against RFC 8693 and Google's Security Token Service reference, by reading them; that Google Artifact Registry takes an access token as the password of `oauth2accesstoken`, and that it serves federated identities, from Google's documentation; that it takes the *federated* token this exchange answers, without a service account in between, only from third-party write-ups. No delivery has copied to a cloud registry this way yet ([the guide](../guides/image-registry-id-tokens.md) says the same).

## Decisions

| Decision                                      | Why                                                                                                         | Rejected                                                                                   |
|-----------------------------------------------|-------------------------------------------------------------------------------------------------------------|--------------------------------------------------------------------------------------------|
| Delivery copies; jobs build                   | One digest from test to production; no build in a pod that holds an environment's credentials               | A root that builds a Dockerfile                                                            |
| "Signature" is the digest                     | A digest names the content exactly, and every registry answers it                                           | cosign signatures: another system to run, and nothing asked for it                         |
| The registry and its credentials from `main`  | A branch must not send an image, or a password, where it likes                                              | Per-root registries from the delivered branch                                              |
| Source credentials from `main`, by host       | A root's `sourceCredentials`, read as the environment's target, let a branch send any secret the target reads to a host it chose (review of pull request 391) | Credentials on the root, in the delivered branch                                           |
| The pod copies the digest it resolved         | A source tag that moves mid-copy would give two tags of one root different images                           | Copying by the source's tag for each destination                                           |
| Authentication in the first slice             | Development registries are usually gated                                                                    | Public registries first                                                                    |
| A teardown leaves images                      | Tags are shared and cheap, and deleting one another environment runs is worse than keeping it               | Deleting the tags an environment published                                                 |
| The pod copies, the controller plans          | The controller stays off the internet and out of image data                                                 | Copying in the controller                                                                  |
| Jobs run under Pod Security `baseline`        | Builders need root in the container ([jobs](jobs.md))                                                       | `restricted` by default, with no way to build                                              |
| An ID token is exchanged as RFC 8693 says     | A standard any endpoint can speak, so the product names no cloud; Google's Security Token Service speaks it | A setting per cloud (`gcp`, `aws`, `azure`), each with its own exchange in Cobranch's code |
| The pod exchanges, not the controller         | The controller reaches no registry or cloud, and the access token never leaves the pod that uses it         | The controller exchanging and handing the pod a password                                   |
| `idToken` beside `username`, in `main`'s file | A branch names neither an audience nor an endpoint, so it can't have a token sent to a host of its own      | An audience on the root                                                                    |
| One exchange, no refresh                      | A copy is bounded by `delivery.image.timeout`, shorter than a cloud's tokens live                           | Refreshing mid-copy                                                                        |
| A look repairs in the pod that looks          | The pod that resolves a tag holds everything a copy needs; a second delivery would only resolve it again    | Terraform's two steps: a look that marks drift, then a delivery of the branch's head, or of the environment's tag, which copies whatever the source's tag holds by then |
| A look holds tags to the recorded digest      | Drift is a registry that no longer holds what was delivered; a source tag that moved is a new push's to deliver | Resolving the source's tag again at each look                                              |
| The environment points at its last delivery   | The plan holds credentials' secret IDs and literals: one copy of them, and one place the digests are        | Copying the roots and digests onto the environment                                         |
| The source is read only to copy               | CI registries expire what they hold; a look must not fail because an image nobody needs again is gone       | Resolving the source first, as a delivery does                                             |
| `source: {artifact: <name>}`                  | One key says where the image is, a registry or an artifact; a string stays a string for every file and client (the owner, 2026-12-21) | A second key beside `source`, which a file could set both of                               |
| An OCI image layout, one image                | What builders write without a registry, and what a registry copy reads as it is; the digest is the layout's own | Docker's archive tar: another format to read, with no manifest digest of its own           |
| The pod downloads the artifact when it reads the source | A look at tags in place downloads nothing, where the artifact may be gigabytes; one piece of code restores for runs and roots | A restore init container, as a run has: every look would download the archive to compare digests it already has |
| The run is recorded on the delivery's plan    | The pod, the report and every look name one run, and the hold reads it; no new column                       | Finding the latest run again at each look: a rerun of the job would change what an environment holds |
| An artifact in use is held by the expiry query | Nothing to keep in step: the hold ends the moment the environment moves on (the owner, 2026-12-21)         | A retention written on the artifact, set and reset as deliveries come and go               |
| A version is copied from the image an environment of `main` published | One image from test to every version, by digest, a month later as a minute later, with nothing new to build or keep ([ENG-556](https://linear.app/arikkfir/issue/ENG-556)) | A tag's job rebuilding the commit, and a run artifact, which expires |

## Security and failure modes

- A password is read as the environment's target, at the pod's start; a secret the target may not read, or that is gone, fails the root and says which.
- A branch can name any `source`. It reaches only the environment's registry, under `repository` and `tags`, so an environment that must not take a branch's image doesn't list that branch. The source's host gets credentials only when `main` names that host.
- The reports name registries, so their table and their route are closed to visitors: a visitor of a public repository is asked to sign in, or answered as for a repository that isn't there, as for a delivery's Terraform roots.
- An ID token is asked for with the delivery's token, which every pod of the delivery holds. A delivery with image roots can now be issued one where it couldn't before, as one with Terraform roots always could; the cloud's trust, held to `environment_id` and `ref`, is what bounds it.
- A token endpoint that refuses, or a cloud that grants the environment nothing, fails the root with the endpoint's own `error` and `error_description`.
- A pod that dies mid-copy leaves layers without a tag; the next delivery copies again, and the tag moves only once the manifest is written.
- A source tag that moves between two environments' deliveries gives them different digests. Name the commit in the tag (`${commit.short}`), or a digest.
- A tag two environments publish with different images is drift to each in turn: each look copies its own over the other's. Publish a moving tag (`latest`) from one environment.
- A repair needs the image at its source, or at least there by digest. Once the source's registry has deleted it, the look fails, the retries deliver the branch's head, or the environment's tag, whose source is gone too, and the environment ends in `Error`, which is true: it can no longer be restored. A push delivers a new image.
- A look signs in as its delivery planned: with the secrets `main` named then, read again at each look, so a rotated secret's value is picked up and a renamed one waits for the next delivery.
- A delivery deleted with its record (none is today) leaves the environment without looks until the next delivery of a commit publishes.
- An artifact is written by a job of the delivered branch, as a pushed image is, and reaches only the environment's registry under `repository` and `tags`. Its archive is unpacked as untrusted, inside its own volume, and the pod runs nothing of it. The restore keeps links as they are, so the layout is read, and never written, through an `os.Root` of that volume: an `index.json`, an `oci-layout` or a blob that is a link out of it is refused, and the pod's own files, its token among them, stay unread.
- Artifacts in use are kept without limit: an environment that publishes from an artifact holds one archive for as long as it lives. An installation whose objects are in PostgreSQL holds them in its database.
- A root whose keeper has no run at the commit fails at once. A job whose trigger leaves the delivered commit out never feeds that delivery.

## Rollout and manual steps

- Migration `00139` adds `deliveries.images`, table `delivery_image_roots` and kind `image` to the roots' check; its Down removes them, and the image roots planned.
- No manual steps for an installation. A repository that wants image roots gives its environments' targets Secret reader on the secrets its credentials name.
- `delivery.image.timeout` defaults to 30 minutes.
- ID tokens add no migration. They need what a run's ID tokens need of the installation, a public REST URL and a secrets key ([run ID tokens](run-id-tokens.md)), and the cloud's side as [the guide](../guides/image-registry-id-tokens.md) sets it up.
- Migration `00140` adds `environments.images_delivery_id`, `images_drift_interval_seconds`, `images_observed_at` and `images_drifted`; its Down removes them, and the looks stop. An environment delivered before it is looked at from its next delivery of a commit on.
- Rolling back to a version without image roots fails the check of a `/cobranch.yaml` that declares one.
- Artifact sources add no migration and no setting. A file that names one was refused before, so none exists. Rolling back refuses such a file again, and expires the artifacts in use by ordinary retention.

## Slices

| Slice | What                                                                                                                             | State   |
|-------|----------------------------------------------------------------------------------------------------------------------------------|---------|
| 1     | A push's delivery copies the image: the file's keys, planning, the pod, `cobranch image`, reports, the APIs and the Console's row | Built   |
| 2     | Drift: a tag that is missing, or no longer the digest last recorded, is copied again every `driftInterval`; dry mode says so     | Built   |
| 3     | ID tokens for registries that take them, in place of a password                                                                  | Built   |
| 4     | A source that is a run artifact, an OCI image layout a job kept, held while an environment publishes from it                      | Built   |

## Open questions

1. Registries that speak plain HTTP inside a cluster: refused today.
2. Registries whose cloud doesn't speak RFC 8693 for this: AWS's (`AssumeRoleWithWebIdentity`, then ECR's own token) and Azure's (a client assertion, then ACR's exchange). Each needs an exchange of its own, or a broker that speaks RFC 8693 in front of it.
3. Google Artifact Registry behind a service account: impersonation is a second call after the exchange, which the pod doesn't make. Needed only if the federated token turns out not to be enough.
4. A look's ID token says `action: plan`, as every resync's does, though its pod copies where a tag lacks its image. Whether a look that isn't dry should say `apply`, which needs a look at images apart from a look at Terraform roots, whose token must keep saying `plan`.

# Cobranch image delivery

**Status**: Agreed 2026-12-20 · v2 · [Pull request 391](https://github.com/arikkfir-org/cobranch/pull/391) · Adds a kind of root to [delivery reconciliation](delivery-reconciliation.md) · Uses [jobs](jobs.md) to build · Three slices, the first built

A job builds an image and pushes it to a registry; an **image root** copies that image to the registry of each environment that delivers it. Delivery builds nothing: the image that reaches production is, digest for digest, the one the commit's jobs built and tested.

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

| Key                             | Read from           | Meaning                                                                                                                              |
|---------------------------------|---------------------|--------------------------------------------------------------------------------------------------------------------------------------|
| `roots.image.<name>.source`     | The delivered branch | The image to copy: registry, repository and a tag or `@sha256:` digest. Takes the [variables](delivery.md#variables)                 |
| `roots.image.<name>.repository` | The delivered branch | The repository under the environment's registry. Takes variables                                                                     |
| `roots.image.<name>.tags`       | The delivered branch | The tags to publish there, 1 to 20. Take variables                                                                                   |
| `…dependsOn`                    | The delivered branch | The roots that end first, of any kind, as for [every root](delivery-reconciliation.md#roots-as-a-graph)                              |
| `image.registry`                | `main`              | The registry an environment publishes to: a host, with its port and a path if it has them. `options.image`, or the environment's own |
| `image.credentials`             | `main`              | A username and a password for that registry                                                                                          |
| `image.sources.<host>`          | `main`              | A username and a password for a registry roots copy from, by its host and port. An environment's entry replaces the options' for that host |

A username or a password is a string, or `{secret: <ID>}`: an organization or repository secret the environment's target reads, with Secret reader on it, as a Terraform root's `env` does. A string is taken as written, without variables. An environment needs `image.registry` exactly when the file declares an image root, and the check that refuses a file says which is missing.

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
- **Registries are reached over TLS**, with a username and a password, or as anyone.
- **The root succeeds with its pod.** An environment whose roots are all image roots has no namespace and ends `Applied`, as one of Terraform roots alone does.
- **Dry mode** looks and copies nothing: the root ends `pending` where a tag lacks the source's digest.
- **A teardown leaves images.** A registry's tags outlive the environment that published them; nothing deletes them.
- **`delivery.image.timeout`** (30 minutes) bounds one root's copy.

### What a root reports

| Root's state | When                                                        |
|--------------|-------------------------------------------------------------|
| `copying`    | The pod read the source's digest and started                |
| `published`  | It copied to at least one tag                               |
| `unchanged`  | Every tag held the source's digest already                  |
| `pending`    | A dry delivery found a tag that lacks it                    |
| `failed`     | The source isn't there, a registry refused, or a copy broke |

Each destination says `copied`, `present`, `missing` or `differs`, with the digest it holds. `GET /v1/orgs/{org}/repos/{repo}/deliveries/{number}/image-roots` lists them, the MCP server's `list_delivery_image_roots` reads it, and a root's kind is `image` wherever roots are listed. The pod reports with the delivery's token to `POST` of the same path.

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

## Security and failure modes

- A password is read as the environment's target, at the pod's start; a secret the target may not read, or that is gone, fails the root and says which.
- A branch can name any `source`. It reaches only the environment's registry, under `repository` and `tags`, so an environment that must not take a branch's image doesn't list that branch. The source's host gets credentials only when `main` names that host.
- The reports name registries, so their table and their route are closed to visitors: a visitor of a public repository is asked to sign in, or answered as for a repository that isn't there, as for a delivery's Terraform roots.
- A pod that dies mid-copy leaves layers without a tag; the next delivery copies again, and the tag moves only once the manifest is written.
- A source tag that moves between two environments' deliveries gives them different digests. Name the commit in the tag (`${commit.short}`), or a digest.

## Rollout and manual steps

- Migration `00139` adds `deliveries.images`, table `delivery_image_roots` and kind `image` to the roots' check; its Down removes them, and the image roots planned.
- No manual steps for an installation. A repository that wants image roots gives its environments' targets Secret reader on the secrets its credentials name.
- `delivery.image.timeout` defaults to 30 minutes.
- Rolling back to a version without image roots fails the check of a `/cobranch.yaml` that declares one.

## Slices

| Slice | What                                                                                                                             | State   |
|-------|----------------------------------------------------------------------------------------------------------------------------------|---------|
| 1     | A push's delivery copies the image: the file's keys, planning, the pod, `cobranch image`, reports, the APIs and the Console's row | Built   |
| 2     | Drift: a tag that is missing, or no longer the digest last recorded, is copied again every `driftInterval`; dry mode says so     | Planned |
| 3     | ID tokens for registries that take them, in place of a password                                                                  | Planned |

## Open questions

1. Whether a resync should also notice a `source` tag that moved, or only the destinations.
2. Registries that speak plain HTTP inside a cluster: refused today.

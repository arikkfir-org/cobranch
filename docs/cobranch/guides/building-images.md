# Building a container image in a job

A job can build the repository's Dockerfile, to check that it builds, keep the image as a run artifact, and push it to a registry for later use. This guide shows each with [kaniko](https://github.com/GoogleContainerTools/kaniko), which builds inside its own container without a Docker daemon. The [jobs design](../designs/jobs.mdx) says what a job's pod may hold.

```mermaid
flowchart LR
  P["A push"] --> J["The job's pod"]
  J --> C["Checkout<br/>into /workspace"]
  C --> B["kaniko builds<br/>the Dockerfile, as root"]
  B --> V{"Push?"}
  V -- "--no-push" --> D["The run succeeds:<br/>the Dockerfile builds"]
  V -- "--tar-path, --oci-layout-path" --> A["A run artifact"]
  A --> I["An image root<br/>publishes it"]
  V -- "--destination" --> R["The registry"]
```

## What the installation must allow

A build runs the Dockerfile's `RUN` steps as root inside the job's container. The job namespaces' Pod Security level, the chart's `jobs.podSecurity`, decides whether a pod may:

| `jobs.podSecurity` | A build |
| --- | --- |
| `baseline`, the default | Runs |
| `restricted` | Is refused: the run fails as its pod is made, with Kubernetes's own message, `violates PodSecurity "restricted:latest"` |
| `privileged` | Runs |

No job's container may be `privileged: true` at any level, so builders that need it, such as Docker in Docker, don't run.

## Checking that the Dockerfile builds

```yaml
# /cobranch.yaml
jobs:
  ci/image:
    on:
      push: {}
    pod:
      containers:
        - name: build
          image: gcr.io/kaniko-project/executor:v1.23.2
          args: [--context=dir:///workspace, --dockerfile=Dockerfile, --no-push]
          securityContext:
            runAsUser: 0
            runAsNonRoot: false
            capabilities:
              add: [CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID]
          resources:
            requests: {cpu: "1", memory: 2Gi}
            limits: {memory: 4Gi}
```

- **`runAsUser: 0` and `runAsNonRoot: false`** on the container: Cobranch runs a job's containers as user 65532 and refuses root unless the job says otherwise. Set on this container alone, the checkout before it stays unprivileged.
- **`capabilities`**: Cobranch drops every capability from a container that names none. A container that names some keeps its runtime's default set, which holds the five here, and a build needs them to write files as the users its image declares.
- **The context** is `/workspace`, where the run's commit is checked out.

## Pushing the image

kaniko reads a registry's credentials from `/kaniko/.docker/config.json`. Its image has no shell, so an init container writes that file from a [secret](../designs/jobs.mdx) into a volume both share:

```yaml
jobs:
  ci/image:
    on:
      push: {}
    secrets:
      REGISTRY_USERNAME: 0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90
      REGISTRY_PASSWORD: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63
    pod:
      volumes:
        - name: docker-config
          emptyDir: {}
      initContainers:
        - name: sign-in
          image: busybox:1.37.0
          command:
            - sh
            - -c
            - |
              set -eu
              auth="$(printf '%s:%s' "$REGISTRY_USERNAME" "$REGISTRY_PASSWORD" | base64 | tr -d '\n')"
              printf '{"auths":{"registry.example.com":{"auth":"%s"}}}' "$auth" > /docker-config/config.json
          volumeMounts:
            - {name: docker-config, mountPath: /docker-config}
      containers:
        - name: build
          image: gcr.io/kaniko-project/executor:v1.23.2
          args:
            - --context=dir:///workspace
            - --dockerfile=Dockerfile
            - --destination=registry.example.com/acme/api:$(COBRANCH_SHA)
          securityContext:
            runAsUser: 0
            runAsNonRoot: false
            capabilities:
              add: [CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID]
          volumeMounts:
            - {name: docker-config, mountPath: /kaniko/.docker}
```

- **The tag** is the commit, so every push publishes an image of its own and a later step can name it exactly.
- **A cloud's registry** needs no stored password: the job trades its [ID token](run-id-tokens.md) for the cloud's credentials and writes those in place of the secrets.
- **The registry must be on the internet.** A job reaches DNS, the internet, this installation's own servers and the gateway `jobs.egress.gateway` names, and nothing else of the cluster's network (`jobs.egress.except`).

## Keeping the image as an artifact

A job that builds without pushing can keep the image as a [run artifact](run-artifacts.md), to download or to load elsewhere: kaniko writes the image as a tar into a directory the job keeps.

```yaml
jobs:
  ci/image:
    on:
      push: {}
    artifacts:
      - source: /image
        size: 2Gi
    pod:
      containers:
        - name: build
          image: gcr.io/kaniko-project/executor:v1.23.2
          args:
            - --context=dir:///workspace
            - --dockerfile=Dockerfile
            - --no-push
            - --tar-path=/image/image.tar
            - --destination=acme/api:$(COBRANCH_SHA)
          securityContext:
            runAsUser: 0
            runAsNonRoot: false
            capabilities:
              add: [CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID]
          resources:
            requests: {cpu: "1", memory: 2Gi}
            limits: {memory: 4Gi}
```

- **`--destination`** only names the image inside the tar here: `--no-push` sends nothing.
- **The artifact** is `image`, an archive that holds `image.tar`, which `docker load` or `crane push` takes.

Another job of the file [takes the image](run-artifacts.md#taking-another-jobs-artifact) by the artifact's name. Its run waits for `ci/image`'s run of the same commit, and starts with `image.tar` in its `target`:

```yaml
jobs:
  ci/scan:
    on:
      push: {}
    artifacts:
      - artifactName: image
        target: /image
    script: tar -tf /image/image.tar
```

- **It fails without starting** when `ci/image`'s run failed or kept no image, saying so.

## Delivering the image from the artifact

An [image root](../designs/image-delivery.mdx#an-image-a-job-kept) publishes an image a job kept, without a registry in between and without credentials in the job. kaniko's `--oci-layout-path` places the built image's OCI image layout in a directory, and `--no-push` sends nothing to a registry; the job keeps that directory, and the root names the artifact as its source.

```yaml
# /cobranch.yaml
jobs:
  ci/image:
    on:
      push:
        branches: ["**", "!main"]
    artifacts:
      - source: /image
        size: 2Gi
    pod:
      containers:
        - name: build
          image: gcr.io/kaniko-project/executor:v1.23.2
          args:
            - --context=dir:///workspace
            - --dockerfile=Dockerfile
            - --no-push
            - --oci-layout-path=/image
          securityContext:
            runAsUser: 0
            runAsNonRoot: false
            capabilities:
              add: [CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID]
          resources:
            requests: {cpu: "1", memory: 2Gi}
            limits: {memory: 4Gi}
delivery:
  options:
    image:
      registry: dev.example.com/acme
  roots:
    image:
      api:
        source: {artifact: image}
        repository: api
        tags: ["${commit.short}"]
  environments:
    dev:
      branches: ["**", "!main"]
    prod:
      branches: [main]
      image:
        registry: prod.example.com/acme
        credentials:
          username: robot
          password: {secret: 0195d3c4-0000-7000-8000-0000000000f1}
```

- **The root waits for the job.** A delivery takes the artifact of `ci/image`'s latest run at the commit it delivers, waits while that run runs, and fails, saying why, when it failed or kept none.
- **`main` gets the image the merge queue tested.** Every merge goes through the [merge queue](../designs/merge-queue.mdx), which merges `main` and the branch into a candidate and runs the branch's jobs on it, `ci/image` among them. `main` then moves to that same commit, so `prod` publishes the image built for the candidate, with no second build.
- **So `ci/image` doesn't run on `main`.** Run there too, it would build the commit again, and `prod` would wait for that build and publish it instead of the one that was tested.
- **A push past the queue builds nothing.** The push that creates `main`, and one by someone holding `repo.bypass`, bring a commit no candidate ran, and `prod`'s delivery fails, saying `ci/image` has no run of it. Run the job for that commit by hand.
- **Every job of the commit must have succeeded.** A delivery fails when a job's latest run at its commit failed or was cancelled. The queue lets no such commit into `main`: any failed job or delivery on a candidate takes its branch out.
- **One image per artifact.** The layout must hold a single image, or a single image index, which is what kaniko writes.
- **The artifact outlives its day** while an environment publishes from it, so a tag that moves can be repaired; it expires once the environment publishes another.
- **Not checked on a real run here:** that kaniko v1.23.2 writes the layout into a kept volume as this job has it. Its README documents both flags, and its source writes the layout before `--no-push` returns.

## Publishing a version without a rebuild

A version is a tag pushed on a commit `main` already delivered. An [environment of tags](../designs/delivery.mdx#tags) copies the image `main`'s environment published for that commit under the tag's name, so the version is the image that was tested, and nothing builds again:

```yaml
# /cobranch.yaml, beside the job and the roots above
delivery:
  roots:
    image:
      api-version:
        source: prod.example.com/acme/api:${commit.short}   # what prod published for the commit
        repository: api
        tags: ["${tag}"]
        environments: [release]
  environments:
    release:
      tags: ["v*"]
      reachableFrom: main
      image:
        registry: prod.example.com/acme
        credentials:
          username: robot
          password: {secret: 0195d3c4-0000-7000-8000-0000000000f1}
```

Then `git tag v1.2.0 && git push origin v1.2.0` publishes `prod.example.com/acme/api:v1.2.0`, by digest, the image `prod` published as `:<commit>`.

- **`environments: [release]`** on the root: `${tag}` is set only in a tag's delivery, and the file's check refuses a root that uses it unless it lists only environments of tags.
- **Give root `api` its environments too,** `environments: [dev, prod]`: a root that lists none goes to every environment, `release` among them, which would then wait for the artifact of the tagged commit and publish it again.
- **`reachableFrom: main`** refuses a tag whose commit `main` doesn't reach: its delivery fails, saying so, and nothing is copied.
- **Copy from the registry, not from the artifact.** `{artifact: image}` would take the run artifact kept for the commit, which expires by its retention once `prod` publishes from another delivery; the registry keeps the image a month later as a minute later.
- **No job need run on the tag.** One that does, with `on.tag`, runs first: the delivery waits for every job at its commit.
- **Granting the registry** with an [ID token](run-id-tokens.md#from-a-delivery-of-a-tag) goes by the environment's name and `ref_type` `tag`.

## What the Dockerfile can reach

A `RUN` step runs in the job's container, so it has what the job has: the same network, and the run's own token in its environment. That is the trust the job's script already holds, since both come from the commit. A base image's `ONBUILD` steps run there too, so build from base images you trust, pinned by digest.

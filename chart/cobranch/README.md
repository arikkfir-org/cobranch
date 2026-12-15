# Cobranch's Helm chart

Installs Cobranch on your Kubernetes cluster: its Auth, REST, GraphQL and Admin servers, the Console and the
Back-office, the controller that runs jobs, a Job that migrates the database before each rollout, an hourly maintenance CronJob, a backup CronJob if you name where backups go, and a PostgreSQL unless you bring yours. You bring an
identity provider, and a bucket only if you choose one. Cobranch's designs and
source: <https://github.com/arikkfir-org/cobranch>.

## Install

Every version is published to `oci://me-west1-docker.pkg.dev/arikkfir/cobranch/charts/cobranch`, readable by anyone,
beside its images; the chart's version, its app version and its images' tag are one, such as `1.2.3`
([releases](https://github.com/arikkfir-org/cobranch/releases)).

```bash
helm install cobranch oci://me-west1-docker.pkg.dev/arikkfir/cobranch/charts/cobranch --version 1.2.3 \
  --namespace cobranch --create-namespace
helm test cobranch --namespace cobranch
```

Each commit of `main` that CI builds is published there too, once its images are, at `0.0.0-main.<n>.g<short SHA>`: a
prerelease that Helm installs only when asked. A commit that a newer push overtakes while its build waits is never
published. An installation that follows `main` installs the newest, with `--version '>=0.0.0-main.0, <0.0.0'`.

Every value has a default: `values.yaml` lists them, and `values.schema.json` checks them at install.

- **Git's packs** live in the database by default, each a large object, so PostgreSQL is the one store to run and a
  backup of the database holds every repository whole; give `postgresql.storage.size` room for them. For packs that
  outgrow it, set `blob.url` to a cloud's bucket (`s3://`, `gs://` or `azblob://`), with its credentials from
  `blob.envFromSecret` or the Git server's workload identity (`serviceAccount.annotations`); to try Cobranch out, to a
  directory (`file://`) on `blob.volume`, a volume that lasts and that every Git server and maintenance mount
  ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-object-storage.md)).
- **Backups:** set `backup.url` to a bucket (`gs://`, `s3://` or `azblob://`) or a directory (`file://` on
  `backup.volume`), and a CronJob (`backup.schedule`, daily at 03:00 by default) writes the whole installation there,
  each backup a folder named for when it started: the database's `pg_dump`, every repository with it while packs live
  in the database, and, when `blob.url` names a bucket or a directory, a copy of its objects; `backup.json`, written
  last, marks a backup complete. It runs as ServiceAccount `<fullname>-backup` (`backup.serviceAccount.annotations` for
  the cloud's workload identity, or credentials from `backup.envFromSecret`), which creates objects in the target and
  reads `blob.url`'s bucket. Cobranch deletes no backup: give the target a lifecycle rule. A backup holds no secrets
  key: keep yours apart, since a restore needs it to open the secrets. Restore with `pg_restore --no-owner` into an
  empty database as the role Cobranch connects as, then copy `objects/` back into the store
  ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/backups.md)).
- **Moving packs** from one store to another, such as from a bucket into the database: set `blob.url` to the new store
  and `blob.moveFromURL` to the old one, as `blob.url` named it; a `file://` one on a lasting volume, never an emptyDir,
  which maintenance can't see. The Git server writes to the new store and reads from the
  old one what the new one lacks, and the maintenance CronJob copies the old store over every hour, each object checked
  by its size and MD5, logging how many are left. Once a run logs that none are, remove `blob.moveFromURL`; nothing
  deletes the old store, so delete it when you like. Until then, moving back is the same move the other way round.

- **Routes.** Every workload serves as if it were alone, so you choose where each lives: a host each, or paths on one
  host (`https://cobranch.example.com/api`), the prefix stripped. Route them from your Gateway, or set `urls.console`,
  `urls.rest`, `urls.graphql`, `urls.auth`, `urls.admin`, `urls.backOffice`, `urls.git` and `urls.mcp` with `httpRoute.enabled` for an HTTPRoute each. Keep every URL under one
  parent domain: the session cookie is set for the one host they share, or else for their nearest common parent. The
  Console's pages route in the browser under `urls.console`'s path, so set it when a route mounts the Console at a prefix.
- **Sign-in.** Set `urls.console` and `urls.auth`, the Console's and the Auth server's public URLs: without `urls.auth`
  the Auth server isn't deployed and the Console says sign-in isn't set up. Then list your identity providers in `auth.providers`: any OpenID Connect provider by its issuer, or
  `preset: google`, with the client you registered there (its redirect URI is `urls.auth` plus `/callback`) and a
  Secret of yours holding the client's secret. `auth.signUpPolicy` says who may sign up (`anyone`, `domains` or `invited`),
  `auth.admins` lists the first administrators' emails, and `organizations.selfServe` lets every user create
  organizations. Left unset, `auth.signUpPolicy` and `organizations.selfServe` are the Back-office's to change (anyone signs
  up, and creates organizations, until an administrator changes them); set, the Back-office only shows them. Without a provider the Console says sign-in isn't set up yet either
  ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/sign-in-and-organizations.md)).
- **MCP server.** Set `urls.mcp` to run the MCP server, where Model Context Protocol clients such as Claude connect
  signed in as a person with OAuth, at the Auth server that `urls.auth` names, or with an API key or a personal token as
  their bearer token
  ([connecting Claude](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/guides/mcp-server.md)). It calls the
  REST server through its Service and takes no database and no secret; its clients carry no cookie, so its URL needn't
  share the others' parent domain. With `urls.admin`, it offers the Back-office's tools too, which call the Admin
  server through its Service with their caller's credential, so the Admin API still admits only your administrators.
- **Back-office.** Set `urls.admin` and `urls.backOffice`, together, to run the Admin server and the Back-office, where
  the administrators that `auth.admins` names list and create organizations, enter one (recorded in its audit trail),
  list the users and change the installation's settings and identity providers. Both may stay on a gateway only your
  operators reach ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/back-office.md)).
- **Git.** Set `urls.git`, the Git server's public URL, to run the Git server and the push worker. Clients clone, fetch
  and push at `urls.git` plus `/<organization>/<repository>.git`, with a personal token as the password. The Git
  server records each push before it answers, and the push worker does what follows, woken by the database: nobody
  calls it, so it has no Service. Keep `gitServer.storage.sizeLimit`, the Git server's disk, above
  `gitServer.cache.size` by a few `gitServer.maxPushSize`. Set `pushWorker.replicas` to null to leave its count to an
  autoscaler, which may scale it to zero while no push waits: KEDA's PostgreSQL scaler, for one, counting
  `SELECT count(*) FROM pushes WHERE processed_at IS NULL AND retry_at <= now()`. The maintenance CronJob compacts a repository's packs into one once it has `maintenance.compaction.minPacks` (8), on a disk of `maintenance.storage.sizeLimit` and with the Git server's ServiceAccount for a bucket, and deletes what compaction replaced a day later; null leaves packs alone, as a `file://` URL on a `blob.volume` that is an `emptyDir` does, since only each Git server's own pod holds that directory. Set `urls.gitSSH` too, such as `ssh://git@git.cobranch.example.com`, for Git over SSH with the SSH keys users add in the Console: the Git server also listens on port 2222, behind Service `<fullname>-git-server-ssh` (`<fullname>` is the release's name when it holds `cobranch`, and `<release>-cobranch` otherwise; `gitServer.ssh.service`: ClusterIP on port 22 by default, or LoadBalancer with your cloud's annotations), which no route reaches, so expose it yourself and name its port in `urls.gitSSH` unless it is 22. Its host key is a Secret the chart generates on install and keeps; under Argo CD, or anything else that renders without the cluster, set `gitServer.ssh.hostKey.existingSecret`, a Secret holding a private key in PEM under `key` (`gitServer.ssh.hostKey.secretKey`), such as `ssh-keygen -t ed25519 -N '' -f host_key` writes
  ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-hosting.md)). The REST and GraphQL servers read repositories' trees and files from the Git server's port 8081, behind Service `<fullname>-git-server-internal`, which no route names, each read carrying the viewer's own token, which the Git server checks itself; if your NetworkPolicies select the Git server's pods, admit the REST and GraphQL servers' pods to that port ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/code-browsing.md)).
- **Mirrors.** With `urls.git`, the mirror worker pushes each repository to the remotes it mirrors to, over HTTPS or SSH, whenever one falls behind; it claims the mirrors that are due from the database, so nobody calls it and it has no Service. It keeps a cache of the bucket's packs as the Git server does: keep `mirrorWorker.storage.sizeLimit`, its disk, above `mirrorWorker.cache.size` by a few of your largest repositories. A push to a remote may take `mirrorWorker.pushTimeout` (30m). Every `mirrorWorker.reconcileInterval` (15m) it compares each mirror's remote with its repository again, and puts back what someone else wrote there. It is the one workload that connects to Git hosts, and only at addresses outside `jobs.egress.except`, unless `mirrorWorker.allowedCIDRs` holds them, as a Git host on your own network needs; if your NetworkPolicies hold your workloads' egress, admit its pods to the hosts your repositories mirror to, on ports 443 and 22. It opens each mirror's credential with the installation's secrets key and holds no rights in the cluster ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.md)).
- **Quotas.** A user creates 5 organizations for themselves, and an organization holds 100 repositories and stores 1 GiB
  of Git data, its repositories' packs, unless `limits.organizationsPerUser`, `limits.repositoriesPerOrganization` and
  `limits.gitDataPerOrganization` (such as `5Gi`) say otherwise; 0 caps nothing. Left unset, they are the
  Back-office's to change, for the installation and for any one organization; set, the Back-office only shows them,
  and still sets an organization's own limits, which win over them. A creation or a push that would cross one is
  refused with a message that names it, and nothing over it is stored. Organizations an administrator creates for a
  user count against nobody
  ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/quotas.md)).
- **Visitors.** Where an organization or a repository is public, each REST and GraphQL server replica answers one visitor's address 300 requests a minute, 30 of them costly reads (diffs, blame, a tree's last commits, runs' logs), a minute's worth at once and then at that rate, and refuses the rest with 429 and `Retry-After`; `visitors.requestsPerMinute` and `visitors.costlyReadsPerMinute` change them, and 0 limits none. Members are never limited. Behind proxies, set `visitors.trustedProxyCount` to how many of them append the address they saw to `X-Forwarded-For`, such as 1 for a Gateway that sees the caller's own address: at 0 the servers read the connection's, the proxy's, and every visitor shares one allowance. Each replica counts its own, in memory, so an address gets as much of each ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/public-access.md)).
- **Secrets key.** The Auth and Admin servers seal the identity providers the Back-office adds, their client secrets,
  and the REST and GraphQL servers the organizations' and repositories' secrets, which their jobs receive and the Git server searches pushes to public repositories for, with a key the chart generates on install and keeps. Under Argo CD, or anything else that renders without the
  cluster, set `secretsKey.existingSecret`, a Secret holding 32 characters or more under `key` (`secretsKey.secretKey`). A lost key loses those
  secrets, which administrators and organizations then enter again.
- **ID token issuers.** With `urls.rest`, each organization has an issuer at `<urls.rest>/v1/oidc/orgs/<organization ID>`, whose metadata and public keys anyone reads, for the clouds its jobs prove themselves to; without it the installation has none, and those routes answer 404. Changing `urls.rest` changes every issuer, so every cloud that trusts one must be told. The controller makes the installation's signing keys, rotates them every 30 days and seals their private halves with the secrets key: without that key it makes none, and a lost key loses them, after which its next sweep makes a new one that signs at once, and clouds verify again once they refresh the issuer's keys ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-id-tokens.md)).
- **Jobs.** The controller runs the pods and scripts that repositories' `/cobranch.yaml` declares, each organization's in a namespace of its own that it makes (`jobs.namespacePrefix`, `<namespace>-jobs-` by default, then the organization's ID), labelled `cobranch.dev/installation: <namespace>-<fullname>`, enforcing Pod Security `jobs.podSecurity`, and owned by the controller's ClusterRole, so that uninstalling the release deletes them and the runs in them. To do so the chart installs cluster-scoped RBAC, named `<namespace>-<fullname>-…`, and a ValidatingAdmissionPolicy that holds the controller to its own namespaces and bindings (Kubernetes 1.30 or later; `jobs.admissionPoliciesEnabled: false` where your own policies hold it). Where you can't grant either, set `jobs.podsEnabled: false`: the controller then only delivers webhooks, without a Kubernetes token, and pod and script runs fail. Isolation needs a network plugin that enforces NetworkPolicies: each job namespace admits no ingress, and egress only to DNS (`jobs.egress.dns`), every address outside `jobs.egress.except`, the REST, GraphQL and Git servers' port `8080` and the controller's port `8090` alone, its cluster route, so NetworkPolicies of yours that select the servers or the controller must admit the job namespaces there too. The cluster route is how a Helm root's pod reaches its environment's cluster, as the identity a delivery there applies as: it serves a delivery's token only while that token's root is a Helm root that runs, answers any other 403, and nothing else of the controller's is within a job's reach ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md#the-cluster-route)). Runs reach the servers at their Services unless `jobs.urls` names others. Place job pods with `jobs.nodeSelector`, `jobs.tolerations` and `jobs.affinity`, apart from your own workloads, and bound each organization with `jobs.quota`. Scripts run in Cobranch's own image unless `jobs.script.image` names another with Bash; each container's log is kept in the object store, as packs are, when its run ends, for `jobs.logs.retention` (`720h`; `0s` keeps them), after which the maintenance CronJob deletes it. The REST and GraphQL servers read a running run's logs from its pod, with the `<namespace>-<fullname>-jobs-logs` ClusterRole that the controller binds in each job namespace to the servers' ServiceAccount, so with `jobs.podsEnabled` on those servers mount a Kubernetes token. Webhooks reach what a job pod could, checked at the address the controller connects to; list a private receiver's range in `jobs.webhooks.allowedCIDRs` ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.md)).
- **Agents.** The controller runs each agent task in a pod of its own, in its organization's job namespace, with the job namespaces' egress, placement and quota, so `jobs.podsEnabled: false` runs no tasks either. The harness runs in the image an organization names for the agent on its settings page or, without one, in `agents.image`, Cobranch's own image unless you name one with the tools your agents use (Git, a shell, your toolchains), as user 65532; the pod copies the `cobranch` binary into it, and keeps the model provider's key in a container of Cobranch's beside it, which the harness's tools can't read. With `imagePullSecrets`, the controller copies those Secrets into each job namespace, through a Role that reads them alone, so that agents' pods pull their images with them. Kubernetes gives pull secrets to the pod, not to a container, so an image an organization names for an agent is pulled with them too: give them access only to images every organization may run. `agents.resources` sizes the harness (`jobs.resources` without it), `agents.timeout` ends a task that runs too long, `agents.idleTimeout` stops the pod of a task that has waited that long for an answer to its question, until someone else posts in its thread, which starts its next one, and `agents.maxTurns`, `agents.shellTimeout` and `agents.maxTokens` bound its model's turns, a shell command and a turn's answer. `agents.providerURLs` sends a provider's requests to a gateway of yours that speaks its protocol instead of the provider's own address ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/agents.md)).
- **Model catalog.** The models agents run on, with what their tokens cost, come from LiteLLM's catalog file. Each release carries a snapshot of it, which the migrate Job seeds the catalog from when it is newer than the last sync, and the maintenance CronJob syncs the catalog every hour from `models.catalog.url`, LiteLLM's file on GitHub by default, sending the last ETag, so an unchanged file costs one request; the Back-office's Models page syncs at once. Maintenance and the Admin server reach that URL: where your egress is closed, open it to `raw.githubusercontent.com`, point the URL at a copy of the file that they reach, or set it empty to stay on each release's snapshot. A sync that fails changes nothing, and the Back-office shows why ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.md)).
- **Delivery.** Each delivery renders in a pod of its organization's job namespace, under `delivery.render.timeout` and `delivery.render.resources`, which uploads the render for the controller to apply. Each environment keeps its newest `delivery.renders.maxKept` renders, 10 by default, in the database; the controller deletes older ones, but its last to succeed. A target without a `clusterSecretID` delivers into this cluster only for the repositories `delivery.inCluster.repositories` lists, such as your own, each by its ID with a ServiceAccount: `[{id: <repository ID>, serviceAccount: {namespace: platform, name: deliverer}}]` (with `jobs.podsEnabled`). For a listed repository the controller applies as that account, which the chart lets it impersonate. An entry may name an account per environment instead of, or beside, the repository's, by the environment's name in the repository's file: `[{id: <repository ID>, environments: {production: {serviceAccount: {namespace: site, name: deliverer}}}}]`. That environment's deliveries apply as its own account, so they hold none of another environment's rights; an environment the entry doesn't name applies as the repository's account, or needs a `clusterSecretID` when the entry has none. You make the account and grant it what its repository may deliver: the cluster's RBAC is the only boundary, so a render may hold namespaces, cluster-scoped objects and objects of several namespaces wherever the account may apply them, and a delivery of an object it may not apply fails before anything is applied, naming it. Cobranch makes and fences nothing for it, uses an environment's namespace as it is (the account must be able to read it), and makes a missing one only where the account may. A repository that isn't listed is told only "this installation requires a clusterSecretID on every target" ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md#this-installations-cluster)).
- **Other clusters.** A target with a `clusterSecretID` delivers into the cluster whose kubeconfig that organization secret holds, which the target needs Secret reader on, and which the installation's secrets key opens. The kubeconfig has one context, an `https` server with its CA given inline, and a token or a client certificate and key given inline: the controller refuses exec plugins and auth providers, which it would run, files, which it would read from its own disk, `insecure-skip-tls-verify` and proxies. It connects to the server only at addresses outside `jobs.egress.except`, unless `delivery.clusters.allowedCIDRs` holds them, as a private cluster's control plane may need. There it applies, prunes, reads and deletes as the kubeconfig's identity, which that cluster's RBAC bounds, and makes the environment's namespace when it is missing, if the identity may ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md#other-clusters)).
- **Terraform roots.** Each of an environment's Terraform roots runs in a pod of its own, in the image its `/cobranch.yaml` names, for at most `delivery.terraform.timeout`, an hour by default, in a container sized by `delivery.terraform.resources` ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.md#terraform-roots)).
- **Drift, retries and teardown.** Every `delivery.driftInterval`, 10 minutes by default, or as often as an environment's target says in `/cobranch.yaml`, the controller compares each environment no delivery works on with its cluster, unless it is paused: when applying its last render would change something, the environment is in drift and the render is applied again, putting back what someone changed or deleted. A delivery that fails is tried again after `delivery.backoff.initial`, 30 seconds by default, then after twice as long each time; once `delivery.backoff.retries` tries, 5 by default, failed too, the environment is in error until a new commit or a redelivery ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.md)). Deleting a branch, or a push into `main` whose targets no longer give a branch one of its environments, tears that environment down, and so does the controller's schedule, for one whose branch is gone: the controller deletes what the environment holds, then its namespace if Cobranch made it, and fails after `delivery.teardownTimeout`, 10 minutes by default, naming what remains ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md#teardown)).
- **Database.** The bundled PostgreSQL generates its password on install and keeps it. Under Argo CD, or anything else
  that renders without the cluster, set `postgresql.auth.existingSecret`. For your own database, set
  `postgresql.enabled=false` and `externalDatabase.existingSecret`, a Secret holding its URL.
- **Telemetry.** Logs go to stdout as JSON; set `telemetry.traces.endpoint` to an OTLP endpoint for traces. Metrics
  go there too once it is set, or to `telemetry.metrics.endpoint`; with `telemetry.metrics.exporter: prometheus` every
  server serves them at `/metrics` on port `metrics` (`telemetry.metrics.port`, 9464) for your Prometheus to scrape, and
  NetworkPolicies that select the servers must admit your scraper to it. They time each Console page, REST route and
  GraphQL field, and measure the Git server's throwaway repositories and pack cache
  ([the design](https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/monitoring.md)).
- **Demo data.** `seed.enabled` adds Cobranch's demo data after each migration, and lets the sign-in page sign in as
  any of its users with no provider, for a demo installation such as Cobranch's own pull request previews. With the
  Git server, a Job after each install and upgrade also pushes a history to the demo organization's website, unless it
  has one; NetworkPolicies that select the servers must admit the Job (pods labelled `app.kubernetes.io/component: seed`)
  to the Auth, REST and Git servers' port `8080`, or it waits for them until its deadline. It is off by default; leave it
  off.

## Upgrade

```bash
helm upgrade cobranch oci://me-west1-docker.pkg.dev/arikkfir/cobranch/charts/cobranch --version 1.2.4 \
  --namespace cobranch --reset-then-reuse-values
```

`--reset-then-reuse-values` (Helm 3.14 or later) keeps the values you set and takes the new version's defaults for the
rest. `--reuse-values` keeps the previous version's defaults too, so a value a version adds or changes stays as it was:
from a version before the Back-office's settings, it keeps `auth.signUpPolicy: anyone` and `organizations.selfServe: true`,
which then lock those settings in the Back-office.

From a version before quotas, the built-in limits apply as soon as the new pods serve: a user who already created 5
organizations, or an organization that already holds 100 repositories or 1 GiB of Git data, keeps what it has and is
refused more. Set `limits` before upgrading to lift them, or raise them in the Back-office once it serves.

The new version's migrate Job brings the schema forward while the old pods serve; the new pods turn ready once it is
done. Each version's migrations keep the previous version's pods working, so roll back one version at most. The version that brings migration 00079 is the one exception: it renames database columns in place, so the old pods fail their queries on them for the minute or two until the new pods replace them, and rolling it back needs that migration's Down applied first (`db/migrations/00079_column_names.sql`).

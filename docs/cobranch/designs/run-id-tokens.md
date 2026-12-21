# Cobranch ID tokens for runs

> **Snapshot.** This design lives in its [ID tokens for runs page](https://claude.ai/artifact/XoaM9y28cM7WyrhWZ3MPxM),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-06, and synced
> again once Cobranch's shape settles.

**Status**: Proposed 2026-12-07 · [ENG-354](https://linear.app/arikkfir/issue/ENG-354) · Builds what [principals and
permissions](principals-and-permissions.md#jobs) agreed for [jobs](jobs.md#who-a-run-is) · Extends the REST server and
the controller; no new workload · Built by [ENG-354](https://linear.app/arikkfir/issue/ENG-354), in three pull requests

A job’s run asks Cobranch for a short-lived, signed ID token that says which organization, repository, job, ref and
commit it is. A cloud told to trust the organization’s issuer exchanges it for its own credentials, and can refuse by
claim, so an identity can be held to `main` even while a branch may redefine the job. Nobody stores a secret.

## Scope

How a job's run proves who it is to a system outside Cobranch ([ENG-354](https://linear.app/arikkfir/issue/ENG-354)). A
run already reaches Cobranch with its [run token](jobs.md#who-a-run-is), but a job that changes a cloud (applies
Terraform, pushes an image, writes a bucket) can authenticate there only with a long-lived key kept as a
[secret](principals-and-permissions.md#secrets). A run's pod may name no ServiceAccount and its
[namespace](jobs.md#job-namespaces) can't reach a cloud's metadata server, so the cluster's own workload identity is out
of reach, as it should be: it would be the installation's identity, not the job's. [Principals and
permissions](principals-and-permissions.md#jobs) agreed that a run reaches other clouds with an ID token; this page
builds it.

**Today a job holds a cloud’s key; with an ID token nobody stores a secret**

![Today a job holds a cloud’s key; with an ID token nobody stores a secret](run-id-tokens/trust.svg)

The token lasts ten minutes and is good for one audience. Neither Cobranch nor the cloud stores a secret for it.

- **Out of scope:** tokens for agents' tasks (a delivery's are in [delivery
  reconciliation](delivery-reconciliation.md#id-tokens)); the opposite direction, an outside workload trading its
  platform's token for a Cobranch one ([workload identities](principals-and-permissions.md#workload-identities));
  pinning which branches may redefine a job ([phase 2](product.md#phase-2)).

## A run gets cloud credentials

**A run trades its run token for an ID token, and the ID token for the cloud’s credentials**

![A run trades its run token for an ID token, and the ID token for the cloud’s credentials](run-id-tokens/exchange.svg)

Steps 5 to 9 are the cloud’s own SDK at work: given a file that names the URL of step 1, it fetches and exchanges tokens
by itself, and again when its credentials expire.

- **One request, with the run token.**
  `GET {COBRANCH_URL}/v1/orgs/{org}/repos/{repo}/runs/{number}/id-token?audience=…`, authorized by `COBRANCH_TOKEN`,
  answers `{"token": "…", "expiresAt": "…"}` with `Cache-Control: no-store`. A run reads only its own: any other run's
  number answers 404.
- **A `GET`, so cloud SDKs fetch it themselves.** Google's, AWS's and Azure's credential files can name a URL and a
  header to read a token from; a job writes such a file once and Terraform, the cloud's CLI and its libraries refresh
  their credentials through it with no helper of Cobranch's.
- **Every container gets `COBRANCH_ID_TOKEN_URL`,** the URL above without the audience, beside the variables it [already
  gets](jobs.md#pods-and-scripts).
- **The audience is required** and the caller's to choose, up to 255 characters: it names who the token is for, and a
  cloud refuses a token made for another audience. No default, so a token is never valid somewhere its job didn't mean.
- **Ten minutes.** A cloud exchanges the token at once for its own credentials, whose lifetime is the cloud's; a run
  that needs another asks again. Tokens end with the run: the run token that fetches them does.
- **Any pod or script run may ask.** The token grants nothing by itself: it states facts about the run, and only a cloud
  that was told to trust them acts on it. An opt-in in the job's definition would protect nothing while [a branch may
  redefine a job](jobs.md#branches-and-main) ([question 2](#open-questions)).
- **Limited** to 60 tokens an hour per run, 429 past it: enough for every SDK's refresh, too few to hammer the signing
  key.

## What a token says

A JSON Web Token, signed with RS256, which every cloud's federation accepts.

| Claim | Holds | Example |
| --- | --- | --- |
| `iss` | The organization's issuer ([below](#the-issuer)) | `https://api.cobranch.example.com/v1/oidc/orgs/0193a8c2-…` |
| `sub` | The repository's ID, the ref and the job, for systems that match on the subject alone | `repo:0193b7…:ref:refs/heads/main:job:deploy` |
| `aud` | The audience the run asked for | `//iam.googleapis.com/projects/…/providers/cobranch` |
| `iat`, `nbf`, `exp`, `jti` | Issued now, valid for ten minutes, a unique ID | |
| `org_id`, `org` | The organization's ID, which never changes, and its slug | `0193a8c2-…`, `acme` |
| `repo_id`, `repo` | The repository's ID and its name | `0193b7…`, `api` |
| `job`, `job_id` | The job's name and its principal's ID | `deploy`, `0193c1…` |
| `ref`, `ref_type`, `sha` | Where the run's commit is: the full ref, `branch` or `tag`, and the commit | `refs/heads/main`, `branch`, `4f2a…` |
| `definition_ref` | The ref whose `/cobranch.yaml` defined the job: the run's own for a push, `refs/heads/main` for a tag, a schedule or an event | `refs/heads/main` |
| `event` | What triggered the run | `push` |
| `run_id`, `run_number`, `attempt` | The run | `0193d4…`, `42`, `1` |
| `outside_push` | Whether the ref's tip was pushed from outside the organization | `false` |

- **Cobranch sets every claim from the run's row;** the run chooses only the audience. A job can't say it runs on
  `main`.
- **Match on IDs.** A slug or a repository's name can be renamed and reused by someone else; `org_id`, `repo_id` and
  `sub` can't.

**A branch can redefine a job, but not what its token says**

![A branch can redefine a job, but not what its token says](run-id-tokens/refuse.svg)

Cobranch sets every claim from the run’s own row. The run chooses only the audience.

- **This is what holds an identity to `main`** before phase 2 pins job security. A branch may redefine job `deploy`, and
  its run still gets a token, but the token says `refs/heads/pr-7`, and the cloud's condition refuses it. Nothing a
  branch pushes changes what `main`'s runs are trusted with.
- **`ref` is `main` only for commits that reached `main`:** through a merge that met its
  [requirements](branch-status.md#merge-requirements), or a push by someone holding `repo.bypass`. A cloud that trusts
  `main` trusts whoever may write to it.

## The issuer

**Each organization is its own issuer:** `{urls.rest}/v1/oidc/orgs/{org ID}`.

**Trusting an organization’s issuer trusts that organization alone**

![Trusting an organization’s issuer trusts that organization alone](run-id-tokens/issuer.svg)

The signing keys are the installation’s; the issuer inside each signed token is what tells organizations apart.

- **Why not one issuer for the installation.** With one, every organization's tokens come from the same issuer, and a
  cloud's trust is only as tight as the claim conditions its administrator wrote: a federation that trusts the issuer
  and forgets to match the organization accepts every tenant's runs. With an issuer per organization, trusting an issuer
  is trusting that organization and no other, whatever the conditions say.
- **Discovery is public and says nothing.** `GET {issuer}/.well-known/openid-configuration` and `GET {issuer}/jwks`,
  with no credential, as clouds fetch them. Both answer for any well-formed ID, whether or not an organization has it,
  so they reveal no organization; the keys are the installation's and the same under every issuer.
- **An installation the cloud can't reach** (a private network) uploads the keys instead: Google Cloud and others take a
  JWKS file in place of discovery, which anyone inside fetches from the issuer's `jwks`. Rotation then needs the upload
  repeated, so the Back-office says when the next key starts signing.
- **Renaming an organization changes nothing:** the issuer carries its ID. Changing `urls.rest` changes every issuer,
  and clouds must be told; the chart's notes say so.

## Signing keys

**A signing key is published a day before it signs and a day after its last token expires**

![A signing key is published a day before it signs and a day after its last token expires](run-id-tokens/keys.svg)

An installation’s first key signs at once, since no cloud has cached anything yet; so does one made by Rotate now.

- **The installation's, generated by Cobranch.** RSA 2048, made by the controller on its sweeps, kept in PostgreSQL with
  the private half encrypted under the [secrets key](architecture.md#settings-secrets-and-models), as secrets are.
  Nothing for an operator to create, mount or rotate; an installation without a secrets key issues no tokens and answers
  409 `secrets_key.missing`, as secrets do.
- **Rotated every 30 days, announced a day ahead.** The controller makes the first key when an installation with a
  secrets key upgrades, and it signs at once. Maintenance holds no secrets key, so the controller, which does, rotates
  them. Clouds cache an issuer's keys, so a new key is published for 24 hours before the REST server signs with it, and
  an old one stays published for 24 hours after its last token expired. A cloud never meets a token whose key it
  couldn't have fetched.
- **The REST server signs,** which already holds the secrets key; it reads the keys at most once a minute, so a caller
  without a credential costs no query.
- **A leaked key** is replaced from the Back-office: Rotate now publishes a new key and signs with it at once, and
  removes the old one, so tokens it signed stop verifying as clouds refresh their caches.

## Data model

| Table | Change | Why |
| --- | --- | --- |
| `id_token_keys` | New: `id` (the JWT's `kid`), `public_jwk`, `private_key` (sealed), `signs_from`, `created_at` | The installation's keys: the newest whose `signs_from` has passed signs, and a key is deleted a day and a token's life after the next took over. No `org_id`, closed to visitors, audited without its private half |
| `job_runs` | `id_tokens_issued`: a count | What the run's page shows; the hourly limit counts the run's `run.id_token_issued` events |

- **Each token issued is an event,** `run.id_token_issued`, with its audience and `jti`, in the repository's activity:
  who asked a cloud for what, and when. The token itself is never stored.

## APIs

| Operation | What it does | Takes |
| --- | --- | --- |
| `GET /v1/orgs/{org}/repos/{repo}/runs/{number}/id-token?audience=` | Issues the run an ID token | That run's token |
| `GET /v1/orgs/{org}/repos/{repo}/deliveries/{number}/id-token?audience=` | Issues a delivery that runs Terraform roots, image roots or bucket roots an ID token, which says its environment, workspace and action in place of a job ([delivery reconciliation](delivery-reconciliation.md#id-tokens)) | That delivery's token |
| `GET /v1/oidc/orgs/{orgID}/.well-known/openid-configuration`, `GET /v1/oidc/orgs/{orgID}/jwks` | The issuer's discovery document and keys | Nothing |
| `GET /v1/id-token-keys`, `POST /v1/id-token-keys` (Admin API) | The published keys, with when each signs; replace them all with a new key that signs now | `installation.manage` |

- **REST only.** A run calls it from a script or an SDK; GraphQL gains `Run.idTokensIssued` and nothing that issues.
- **An installation whose REST API has no public URL** (`urls.rest` unset) has no issuers: both routes answer 404
  `issuer.not_found`.
- **The Console's run page** shows how many ID tokens the run was issued, and for which audiences, where it shows the
  run's secrets. The frame is added to the Figma file first.

## Trusting it from a cloud

Cobranch's guide gives each cloud's steps; the shape is the same everywhere.

| Cloud | Trust the issuer with | Hold it to | The run uses |
| --- | --- | --- | --- |
| Google Cloud | A workload identity pool provider (OIDC) whose issuer is the organization's | An attribute condition and IAM bindings on mapped claims, such as `attribute.ref` | Its job's `cloud.google` key, which [signs its pod in](job-cloud-access.md); elsewhere, a credential configuration file whose source is `COBRANCH_ID_TOKEN_URL` |
| AWS | An IAM OIDC identity provider | A role's trust policy conditions on `sub` and `aud` | `AssumeRoleWithWebIdentity` with the token in a file |
| Azure | A federated credential on an app registration or managed identity | Its subject, matched exactly | `AZURE_FEDERATED_TOKEN_FILE` |
| Anything that verifies JWTs | The issuer's discovery URL | Its own rules over the claims | The token as a bearer |

## Rollout

**Three pull requests: keys and issuers, then tokens, then the screens**

![Three pull requests: keys and issuers, then tokens, then the screens](run-id-tokens/rollout.svg)

After the first, an issuer answers discovery and nothing issues tokens yet, so a cloud’s trust can be set up ahead.

- **Nothing changes for existing jobs:** no run asks for a token until its job does.
- **No migration of secrets.** Jobs that hold a cloud key keep working; each moves to a token when its owner sets up the
  trust and deletes the key.

## Risks

- **A cloud that trusts `main` trusts its writers.** `repo.bypass`, and merge requirements that anyone can satisfy, are
  part of that trust; the guide says so.
- **A step that leaks the token** gives ten minutes of the run's identity to whoever reads it, for one audience. A run's
  logs show `***` in place of any token Cobranch signed, which they tell by its form, as they mask the run's secrets.
- **A cloud condition on a slug** follows the name to its next holder. The claims carry IDs for this, and the guide's
  examples match on them.
- **The discovery endpoints are unauthenticated.** The metadata reads nothing and the keys come from memory, read from
  the database at most once a minute, so a flood of requests costs the database nothing.
- **Losing the secrets key** loses the signing keys: the controller's next sweep makes a new one that signs at once, and tokens verify again once clouds
  refresh their caches, with no trust to redo, since the issuer is unchanged.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| A run fetches a token over REST with its run token, by `GET` | Cloud SDKs read a token from a URL with a header; no helper binary in the job's image | Proposed |
| The audience is required, with no default | A token is valid only where its job meant it | Proposed |
| Tokens last ten minutes | Long enough to exchange, short enough that a leak expires | Proposed |
| An issuer per organization, by its ID | Trusting an issuer can't admit another tenant, whatever the cloud's conditions | Agreed 2026-12-07 |
| Claims carry IDs beside names, the ref and the ref the job was defined on | Conditions that survive renames; an identity held to `main` without pinned job security | Proposed |
| Keys are the installation's, made and rotated by Cobranch, encrypted under the secrets key | Nothing for an operator to manage; no new secret in the chart | Proposed |
| RS256 | The one algorithm every cloud's federation accepts | Proposed |
| No opt-in in the job's definition | It would protect nothing while a branch may redefine a job; the cloud decides what a token is worth | Proposed |
| Pod and script runs only | Webhook receivers and agents' tasks have no use for it yet | Proposed |

## Open questions

1. **An issuer per organization, or one for the installation?** Decided 2026-12-07: per organization.
2. **Should a job have to ask for the right to get tokens,** as GitHub's `id-token: write` does? Proposed: no, until
   phase 2 pins job security, when `main` could say which jobs may.
3. **Thirty days between rotations?** Proposed as it is; an administrator can rotate at any time.

Cobranch is a Kfirs project, created by Arik Kfir.

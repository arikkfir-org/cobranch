# Reaching a cloud from a job without a stored secret

A job's run can ask Cobranch for a short-lived ID token that says which organization, repository, job, ref and commit it is. A cloud you tell to trust your organization's issuer trades that token for its own credentials, so the job holds no key of the cloud's. This guide sets that up; the [design](../designs/run-id-tokens.mdx) says why it is built this way.

```mermaid
sequenceDiagram
  participant Run as Run
  participant Cobranch
  participant Cloud
  Run->>Cobranch: GET $COBRANCH_ID_TOKEN_URL?audience=… (run token)
  Cobranch-->>Run: ID token, valid ten minutes
  Run->>Cloud: exchange the ID token
  Cloud->>Cobranch: fetch the issuer's keys (cached)
  Cloud-->>Run: the cloud's own credentials
```

## What you need

| | |
| --- | --- |
| The issuer | `<REST API URL>/v1/oidc/orgs/<organization ID>`. The organization's ID, never its slug: read it from `GET /v1/orgs/<slug>`. |
| Its metadata and keys | `<issuer>/.well-known/openid-configuration` and `<issuer>/jwks`, readable by anyone. |
| The installation | A public REST API URL (`urls.rest`) the cloud can reach, and a secrets key. A cloud that can't reach the installation takes the keys as a file instead, fetched from `<issuer>/jwks`, and needs it again after each key rotation. |

## Getting a token in a job

Every container of a pod's or a script's run has `COBRANCH_ID_TOKEN_URL` and `COBRANCH_TOKEN`:

```sh
curl -fsS -H "Authorization: Bearer $COBRANCH_TOKEN" "$COBRANCH_ID_TOKEN_URL?audience=<audience>"
# {"token":"eyJ…","expiresAt":"2026-12-07T09:10:00Z"}
```

- The audience is required, and is whatever the cloud expects (below).
- A token is valid for ten minutes, and a run gets at most 60 an hour (`429` past them). Ask again when the cloud's credentials expire.
- The run's logs show `***` in place of a token.

## What a token says

| Claim | Holds |
| --- | --- |
| `iss` | The organization's issuer |
| `sub` | `repo:<repository ID>:ref:<ref>:job:<job name>` |
| `aud` | The audience the run asked for |
| `org_id`, `org` | The organization's ID and slug |
| `repo_id`, `repo` | The repository's ID and slug |
| `job`, `job_id` | The job's name and its principal's ID |
| `ref`, `ref_type`, `sha` | The full ref (`refs/heads/main`), `branch` or `tag`, and the commit |
| `definition_ref` | The ref whose `/cobranch.yaml` defined the job |
| `event` | What triggered the run: `push`, `tag`, `annotation`, `review`, `event`, `schedule` or `manual` |
| `run_id`, `run_number`, `attempt` | The run |
| `outside_push` | Whether the ref's tip was pushed by someone outside the organization |

**Hold a cloud identity to a ref.** A branch may redefine a job, and its run still gets a token, but the token says the branch's ref. An identity that may change production should be granted only where `ref` is `refs/heads/main` (and `repo_id` is yours): then it trusts exactly those who may write to `main`, through a merge that met its requirements or a push with `repo.bypass`.

**Match on IDs.** A slug can be renamed and taken by someone else; `org_id`, `repo_id` and `sub` can't.

## From a delivery's Terraform roots

A delivery that runs Terraform roots gets ID tokens the same way: the container that runs them has `COBRANCH_ID_TOKEN_URL` and `COBRANCH_TOKEN`, so the same `curl`, or a cloud's credential file that names the URL, works from the root's providers. Its token says the environment in place of a job:

| Claim | Holds |
| --- | --- |
| `sub` | `repo:<repository ID>:ref:<ref>:environment:<environment name>` |
| `environment`, `environment_id` | The environment's name in `/cobranch.yaml` and its ID |
| `workspace` | The Terraform workspace the roots run in: `default` on `main` and for an environment of tags, the branch's slug otherwise; empty in a delivery that runs no Terraform root |
| `action` | `plan` when the delivery only looks for drift, `apply` when it delivers a commit, `destroy` when it tears the environment down |
| `ref`, `ref_type`, `sha` | The environment's branch as a full ref, `branch`, or the tag a [tag's delivery](#from-a-delivery-of-a-tag) runs, `tag`, and the commit whose roots run |
| `delivery_id`, `delivery_number` | The delivery |

A delivery's image roots ask for the same token, to sign in to a registry that takes one in a password's place ([signing in to a registry with an ID token](image-registry-id-tokens.md)), and its bucket roots to sign in to a bucket ([publishing files to a bucket](publishing-files.md#signing-in-to-google-cloud-storage-with-an-id-token)); `workspace` is empty in a delivery that runs no Terraform root.

It carries `iss`, `aud`, `org_id`, `org`, `repo_id` and `repo` as a run's token does, and none of `job`, `job_id`, `definition_ref`, `event`, `run_id`, `run_number`, `attempt` or `outside_push`. Grant an identity that may change production only where `ref` is `refs/heads/main`; an identity that only reads can be held to `action` `plan`.

### From a delivery of a tag

An [environment of tags](../designs/delivery.mdx#tags) delivers each pushed tag that matches it, and its token says so: `ref` is the tag, `refs/tags/v1.2.0`, `ref_type` is `tag`, and `environment` the environment's name. Only `main`'s file names environments, so a grant by the repository, the environment's name and `ref_type` holds to the tags that environment takes, `reachableFrom` included. Grant by name, not `environment_id`: the environment and its ID are made with the first tag that reaches it, whose delivery needs the grant already, and the ID then stays for every tag after.

For environment `release`, in Google Cloud, map an attribute that joins the three and grant on it:

```sh
gcloud iam workload-identity-pools providers create-oidc cobranch-deliveries \
  --location=global --workload-identity-pool=cobranch \
  --issuer-uri="<issuer>" \
  --attribute-mapping="google.subject=assertion.delivery_id,attribute.delivery=assertion.repo_id + '/' + assertion.environment + '/' + assertion.ref_type" \
  --attribute-condition="assertion.repo_id == '<repository ID>'"
gcloud artifacts repositories add-iam-policy-binding <repository> --location=<location> --role=roles/artifactregistry.writer \
  --member="principalSet://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/attribute.delivery/<repository ID>/release/tag"
```

In AWS, hold the role's trust policy to the subject with `StringLike`: `repo:<repository ID>:ref:refs/tags/v*:environment:release`.

## Google Cloud

1. Create a workload identity pool and an OIDC provider whose issuer is the organization's. Map the claims you grant on, and refuse everything else with a condition:

   ```sh
   gcloud iam workload-identity-pools create cobranch --location=global
   gcloud iam workload-identity-pools providers create-oidc cobranch \
     --location=global --workload-identity-pool=cobranch \
     --issuer-uri="<issuer>" \
     --attribute-mapping="google.subject=assertion.run_id,attribute.repo_id=assertion.repo_id,attribute.ref=assertion.ref,attribute.job=assertion.job" \
     --attribute-condition="assertion.repo_id == '<repository ID>'"
   ```

   `google.subject` is at most 127 bytes, so map it to a short claim such as `run_id` and grant on attributes.
2. Grant roles to the principals a mapped attribute selects, such as runs on `main`: `principalSet://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/attribute.ref/refs/heads/main`. To tell jobs apart too, map an attribute that joins them (`attribute.job_ref=assertion.job + '@' + assertion.ref`).
3. In a job, name the provider under `cloud.google` and write nothing more: Cobranch [signs the run in](cloud-access.md). Anywhere else that holds `COBRANCH_ID_TOKEN_URL`, such as a delivery's Terraform roots, write a credential configuration that reads the token from Cobranch, and point Google's libraries at it. The audience is the provider's full name:

   ```sh
   provider="//iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/providers/cobranch"
   gcloud iam workload-identity-pools create-cred-config "${provider#//iam.googleapis.com/}" \
     --credential-source-url="$COBRANCH_ID_TOKEN_URL?audience=$provider" \
     --credential-source-headers="Authorization=Bearer $COBRANCH_TOKEN" \
     --credential-source-type=json --credential-source-field-name=token \
     --output-file=/tmp/google-credentials.json
   export GOOGLE_APPLICATION_CREDENTIALS=/tmp/google-credentials.json
   ```

   Terraform, `gcloud` (after `gcloud auth login --cred-file=…`) and Google's libraries then fetch and refresh credentials by themselves.

## AWS

1. Create an IAM OIDC identity provider for the issuer, with `sts.amazonaws.com` as its audience.
2. Give the role a trust policy that allows `sts:AssumeRoleWithWebIdentity` from that provider, with conditions on `<issuer without https://>:aud` and `<issuer without https://>:sub`. AWS matches on `sub` and `aud` alone, so hold the role to a ref through `sub`: `repo:<repository ID>:ref:refs/heads/main:job:deploy`.
3. In the job, save the token to a file and name the role:

   ```sh
   curl -fsS -H "Authorization: Bearer $COBRANCH_TOKEN" "$COBRANCH_ID_TOKEN_URL?audience=sts.amazonaws.com" | jq -r .token > /tmp/aws-token
   export AWS_WEB_IDENTITY_TOKEN_FILE=/tmp/aws-token AWS_ROLE_ARN=arn:aws:iam::<account>:role/<role>
   ```

   The file holds one token, so a run longer than the role's session writes it again before the session ends.

## Azure

1. Add a federated credential to a user-assigned managed identity or an app registration: the issuer, the subject (matched exactly, so one credential per repository, ref and job) and the audience `api://AzureADTokenExchange`:

   ```sh
   az identity federated-credential create --name cobranch --identity-name <identity> --resource-group <group> \
     --issuer "<issuer>" --subject "repo:<repository ID>:ref:refs/heads/main:job:deploy" --audiences api://AzureADTokenExchange
   ```

2. In the job, save the token to a file and name the identity:

   ```sh
   curl -fsS -H "Authorization: Bearer $COBRANCH_TOKEN" "$COBRANCH_ID_TOKEN_URL?audience=api://AzureADTokenExchange" | jq -r .token > /tmp/azure-token
   export AZURE_FEDERATED_TOKEN_FILE=/tmp/azure-token AZURE_CLIENT_ID=<client ID> AZURE_TENANT_ID=<tenant ID>
   ```

## Anything else that verifies JSON Web Tokens

Give it the issuer's discovery URL, have it require your audience, and write its rules over the claims above. The run sends the token as a bearer.

## When it doesn't work

| Answer | Why |
| --- | --- |
| `404` | The caller isn't that run: only a running pod's or script's run gets its own token, with its own run token. Or `issuer.not_found`: the installation has no public REST API URL. |
| `409 secrets_key.missing` | The installation has no secrets key to keep its signing keys with. |
| `409 id_token.no_key` | The installation has no signing key yet: its controller makes the first as it starts. |
| `429 id_token.limited` | The run was issued 60 tokens within the hour. |
| The cloud refuses the token | Compare its audience, issuer and conditions with the token's claims: decode the token's middle part. A cloud caches an issuer's keys, and a new signing key is published a day before it signs. |

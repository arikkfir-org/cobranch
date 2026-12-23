# Signing in to a registry with an ID token

An image root copies an image to an environment's registry. A registry that takes short-lived tokens needs no password stored in Cobranch: the root's pod asks Cobranch for an ID token that says which environment delivers, and trades it at a token endpoint for the registry's password. This guide sets that up for Google Artifact Registry; the [design](../designs/image-delivery.mdx#id-tokens) says why it is built this way.

```mermaid
sequenceDiagram
  participant Pod as Image root's pod
  participant Cobranch
  participant STS as Token endpoint
  participant Registry
  Pod->>Cobranch: GET …/id-token?audience=… (delivery's token)
  Cobranch-->>Pod: ID token: environment, ref, commit
  Pod->>STS: exchange the ID token (RFC 8693)
  STS->>Cobranch: fetch the issuer's keys (cached)
  STS-->>Pod: access token
  Pod->>Registry: sign in with the access token
```

## What you need

| | |
| --- | --- |
| The issuer | `<REST API URL>/v1/oidc/orgs/<organization ID>`, as for [a job's ID tokens](run-id-tokens.md#what-you-need): the same issuer signs a delivery's. |
| The installation | A public REST API URL the cloud can reach, and a secrets key. |
| The environment's ID | `GET /v1/orgs/<org>/repos/<repo>/environments` lists each environment with its `id`. Grant on it, never on the name, except for [an environment of tags](#an-environment-of-tags). |
| A token endpoint | One that speaks OAuth 2.0 token exchange ([RFC 8693](https://www.rfc-editor.org/rfc/rfc8693)) and answers an access token the registry takes as a password. |

## What the token says

The token is [a delivery's](run-id-tokens.md#from-a-deliverys-terraform-roots):

| Claim | Holds |
| --- | --- |
| `environment`, `environment_id` | The environment's name in `/cobranch.yaml` and its ID |
| `ref`, `ref_type`, `sha` | The environment's branch as a full ref, `branch`, or the tag a delivery of tags copies, `tag`, and the commit whose image is copied |
| `action` | `apply` when the delivery copies, `plan` when a dry one only looks |
| `workspace` | Empty, unless the delivery also runs Terraform roots |
| `repo_id`, `org_id`, `delivery_id` | The repository, the organization and the delivery |

Match on IDs: a name can be given to another environment, and a slug to another repository. An environment of tags is the exception.

## `/cobranch.yaml`

The credentials go in `main`'s file, under an environment's `image` or `options.image`, for the registry it publishes to (`credentials`) or one its roots copy from (`sources.<host>`):

```yaml
delivery:
  environments:
    prod:
      branches: [main]
      image:
        registry: <registry host>/<path>
        credentials:
          username: <the username the registry takes with an access token>
          idToken:
            audience: <whom the ID token is for, as the endpoint expects>
            exchange:
              url: <the token endpoint, https>
              audience: <the audience to ask the endpoint for; the token's own when left out>
              scope: <the scopes to ask for, if the endpoint takes any>
```

A branch can't change any of it: a delivery reads these keys from `main` alone.

## Google Artifact Registry

1. Create a workload identity pool and an OIDC provider whose issuer is the organization's, as for [a job](run-id-tokens.md#google-cloud). Map the claims you grant on, and refuse every other repository:

   ```sh
   gcloud iam workload-identity-pools create cobranch --location=global
   gcloud iam workload-identity-pools providers create-oidc cobranch \
     --location=global --workload-identity-pool=cobranch \
     --issuer-uri="<issuer>" \
     --attribute-mapping="google.subject=assertion.delivery_id,attribute.environment_id=assertion.environment_id,attribute.action=assertion.action" \
     --attribute-condition="assertion.repo_id == '<repository ID>'"
   ```

   A provider made for jobs maps `google.subject` to `run_id`, which a delivery's token lacks: give deliveries a provider of their own, or map a claim both carry.
2. Let the environment write to the repository, and nothing else:

   ```sh
   gcloud artifacts repositories add-iam-policy-binding <repository> --location=<location> \
     --role=roles/artifactregistry.writer \
     --member="principalSet://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/attribute.environment_id/<environment ID>"
   ```

   An environment that only copies from a registry needs `roles/artifactregistry.reader` there.
3. Name the provider in `main`'s `/cobranch.yaml`. The audience is the provider's full name, for the token and for the exchange alike:

   ```yaml
   image:
     registry: <location>-docker.pkg.dev/<project>/<repository>
     credentials:
       username: oauth2accesstoken
       idToken:
         audience: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/cobranch/providers/cobranch
         exchange:
           url: https://sts.googleapis.com/v1/token
           scope: https://www.googleapis.com/auth/cloud-platform
   ```

4. Deliver. The root's log says `Signing in to the destinations' registry with an ID token for …`, and a refusal carries the endpoint's own words, such as `invalid_grant` when the provider's condition turns the token away.

**Not run end to end.** These steps follow Google's documentation of workload identity federation, the Security Token Service and Artifact Registry's `oauth2accesstoken` sign-in; nobody has yet delivered an image to Artifact Registry with them. The step most likely to need a change is the last: the exchange answers a *federated* token, and whether Artifact Registry's Docker sign-in takes it without a service account in between is confirmed only by third-party write-ups. If it refuses, the registry needs a token made by impersonating a service account, which the pod doesn't do ([open question](../designs/image-delivery.mdx#open-questions)).

### An environment of tags

An [environment of tags](../designs/delivery.mdx#tags), which publishes each version's image, is made with the first tag that reaches it, whose delivery needs the grant already. Grant it by the repository, its name and `ref_type` instead of `environment_id`, as [a delivery of a tag](run-id-tokens.md#from-a-delivery-of-a-tag) shows for Artifact Registry: only `main`'s file names environments, so that grant holds to the tags the environment takes.

## Other registries

- **AWS (ECR) and Azure (ACR)** don't take an RFC 8693 exchange for this: AWS trades the token through `AssumeRoleWithWebIdentity` and then asks ECR for a password, and Azure takes it as a client assertion and then exchanges again at the registry. Use a stored password for them, or a broker in front that speaks RFC 8693.
- **Any registry behind your own token service** works as long as the service takes the ID token as `subject_token` and answers `access_token`.

## When it fails

| The root's log says | Look at |
| --- | --- |
| `asking Cobranch for an ID token … it answered 404` | The installation has no public REST URL (`urls.rest`) |
| `… it answered 409` | No secrets key, or the first signing key isn't made yet |
| `… it answered 429` | More than 60 tokens for the delivery in an hour |
| `exchanging the ID token at … it answered 400: invalid_grant …` | The provider's issuer, audience or condition doesn't match the token |
| `a token is exchanged over https alone` | `exchange.url` |
| A `401` or `403` from the registry | The role granted to the environment, or the username |

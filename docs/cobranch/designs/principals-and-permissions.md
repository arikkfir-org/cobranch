# Cobranch principals and permissions

> **Snapshot.** This design lives in its [principals and permissions
> page](https://claude.ai/artifact/J8TVehKS9N6qGSsgjBH7hw), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-11-05, and synced again once Cobranch's shape settles.

**Status**: Agreed 2026-10-27 · [ENG-196](https://linear.app/arikkfir/issue/ENG-196) ·
[ENG-203](https://linear.app/arikkfir/issue/ENG-203) · Revised after review, 2026-10-27 · Fills in the
[architecture](architecture.md#authentication) · Built by [ENG-197](https://linear.app/arikkfir/issue/ENG-197)

Every actor in Cobranch is a principal, and a principal can do something only because a grant says so: a role given at
the installation, an organization, a repository, one secret, one artifact or a person’s artifacts. Nothing is ambient,
not even for jobs, agents or administrators.

## Scope

The identity and access design ([ENG-196](https://linear.app/arikkfir/issue/ENG-196)): the kinds of principal, how each
signs in or gets a token, the built-in permissions and roles, and how grants are scoped and checked. It builds on the
[product design](product.md) and fills in the [architecture](architecture.md)'s
[credentials](architecture.md#authentication) and [tables](architecture.md#data-model). Sign-in, sign-up and
organizations are built in [ENG-197](https://linear.app/arikkfir/issue/ENG-197).

Choices the product design did not make are marked **Agreed**, or **Proposed** while still open, and collected under
[Decisions](#decisions).

## Principal kinds

Eight kinds of principal cover every actor, and two more are built in: Anonymous and Cobranch.

**Users live at the installation; every other principal lives inside one organization**

![Users live at the installation; every other principal lives inside one organization](principals-and-permissions/kinds.svg)

One person can work in several organizations because users belong to the installation. Nothing granted inside an
organization reaches outside it.

| Kind | Created by | Authenticates with |
| --- | --- | --- |
| User | Themselves, at sign-up; or the push worker, login-less, for an unknown commit author | An identity provider (a session), SSH keys, personal tokens |
| Group | A member manager of the organization | Nothing: it only receives grants |
| Agent | A user, inside one of their organizations, which owns it | A short-lived token for each task |
| Job | A job in a repository's `/cobranch.yaml`, one principal per job name | A short-lived token for each run |
| API key | A principal manager of the organization | Its secret, as a bearer token |
| OAuth app | A person's consent, for an app that acts as them ([connected apps](mcp-server.md#with-oauth-as-a-person)); a principal manager of the organization, for an app that acts as itself, still to come | A member's consent; client credentials, still to come |
| Workload identity | A principal manager of the organization | An outside platform's OpenID Connect token, exchanged |
| Mirror | Whoever adds a [mirror](remote-mirrors.md) to a repository, one principal per mirror | Nothing: Cobranch syncs as it, and it only receives its secret |
| Anonymous | Built in: one row, made by the first migration | Nothing: every caller, with a credential or without, holds its grants |
| Cobranch | Built in: one row, kind `installation` | Nothing: nobody acts as it, and it holds no grant; it names what Cobranch does by itself, such as [archiving by a policy](branch-archiving.md#the-policy) |

> **Agreed:** credentials are not principals. A session, an SSH key or a personal token proves who a user is and acts as
> that user. An API key is a principal of its own, with its own grants, so a script never borrows a person's access.

## Users

A user signs in only through an identity provider the installation trusts; Cobranch stores no passwords. A user's email
ties them to their commits, but never decides who they are.

### Sign-in and sign-up

**Sign-in goes through an identity provider; the identity, never the email, names the user**

![Sign-in goes through an identity provider; the identity, never the email, names the user](principals-and-permissions/sign-in.svg)

The sign-up policy is anyone (the default), listed email domains, or invited emails only. A user can link more
identities and sign in with any of them; Cobranch never merges users because their emails match.

- **Identity providers.** Any OpenID Connect provider from the first slice, with Google as a preset; GitHub's OAuth,
  which is not OpenID Connect, later ([sign-in and organizations](sign-in-and-organizations.md#identity-providers)).
- **Organizations' providers.** Decided on 2026-10-27: each organization lists which of the installation's providers its
  members may use, all of them until it narrows the list. A member's grants there count only while they are signed in
  through one of them; a personal token counts as the identity of the session that created it.
- **The first administrators.** **Agreed:** the chart's values name them by email. Nobody becomes an administrator by
  being first.
- **Sessions** are rows the user, or an installation admin, can revoke; their lifetimes are under
  [Lifetimes](#lifetimes).

### Organizations first

**A new user belongs nowhere until they create or join an organization**

![A new user belongs nowhere until they create or join an organization](principals-and-permissions/onboarding.svg)

Every member holds one membership role. A user’s last membership cannot be left; deleting the account is the way out.
When an organization is deleted, its members who belong nowhere else return to No organization.

### Emails and login-less users

Each email belongs to exactly one principal, verified by its identity provider or by a Cobranch mail. The push worker
resolves every commit's author and committer by email, and an email nobody holds gets a new **login-less user**.

**A login-less user stands in for an unknown author until someone proves the email**

![A login-less user stands in for an unknown author until someone proves the email](principals-and-permissions/claim.svg)

Authorship is a label: anyone can write any email into a commit. What Cobranch trusts is the pusher, who authenticated,
and a signature, below.

**Agreed:** users register signing keys, GPG keys or SSH keys marked for signing, and the push worker checks every new
commit's signature.

**A commit is Verified only when a key of its committer signed it**

![A commit is Verified only when a key of its committer signed it](principals-and-permissions/verified.svg)

The push worker checks each signature in the push’s transaction and keeps the result, so removing a key later never
changes history. A branch can require Verified commits in `/cobranch.yaml`; commits Cobranch writes itself are signed
with the installation’s key.

## Organizations and groups

Membership says that a user belongs to an organization; grants say what they may do there. Joining gives one grant, the
membership role, and nothing else.

- **Membership role.** Member by default. **Changed** (review, 2026-10-27): Member no longer reads every repository, so
  a new one stays [private](#visibility); an organization that wants every member to read everything makes a custom role
  with Reader its membership role. Guest is the narrower default.
- **Owners.** The creator is the first Owner, and the last Owner cannot leave, be removed or be demoted.
- **People from elsewhere** join the organization, usually as Guests, and get grants on the repositories they need.
  Grants never cross organizations.
- **Groups** hold the organization's users and agents. **Agreed:** groups do not nest, so a check never walks a tree.
- **Leaving** drops every grant held in the organization, directly or through its groups. Agents the user created stay,
  since the organization owns them; tasks they assigned stop.

## Machine principals

Agents, jobs, API keys, OAuth apps and workload identities hold grants the way users do, each capped by whoever stands
behind it.

**Every principal is capped by whoever stands behind it**

![Every principal is capped by whoever stands behind it](principals-and-permissions/caps.svg)

A token always names the principal it acts as. When it acts for another, as an OAuth app does for a user, every event it
causes records both.

### Agents

**Decided:** a user with `agents.create` creates an agent and grants it roles within their own permissions; the
organization owns it, and `org.principals.manage` manages it. Cobranch ships no agent of its own: an organization
defines the agents that review ([review agents](review-agents.md)). Its outside credentials are [secrets](#secrets) it may read; its tools belong to
the agents design.

**A task runs as the agent, and never beyond what its assigner can do**

![A task runs as the agent, and never beyond what its assigner can do](principals-and-permissions/agent-task.svg)

### Jobs

Each job name in a repository is one principal, kept across runs, so audit reads "job `ci` of this repository".
**Agreed:** the job ceiling, a setting in the default branch's `/cobranch.yaml`, caps what any job declares, and
defaults to Automation. A branch's own `/cobranch.yaml` counts only once it merges.

### Mirrors

Each mirror of a repository on another Git host is one principal, kind `mirror`, made with the mirror and deleted with
it ([remote mirrors](remote-mirrors.md#credentials)). It never signs in and holds one thing: Secret reader on the
secret that holds its credential, granted when the mirror is added by someone who could grant it, `org.grants.manage`
and `secrets.read` on the secret, or later by someone who can. It takes no other role. A change of where its
credential goes, by someone who couldn't grant it, takes the grant away.

**A job run reaches Cobranch with its run token, and other clouds with an ID token**

![A job run reaches Cobranch with its run token, and other clouds with an ID token](principals-and-permissions/job-tokens.svg)

The run token lasts as long as the run, at most 24 hours. Neither Cobranch nor the cloud stores a secret.

### API keys and personal tokens

An API key's secret is shown once, stored hashed, may expire, and rotates with two secrets valid during the overlap. Its
roles at the organization change after it is made, by a person who could make a key holding them, so a script that
needs more is granted it without a new secret. A
personal token is a user's credential for Git over HTTPS and the command line: it lists the permissions and scopes it
may use, a subset of the user's, and must expire. Every Cobranch secret carries a fixed prefix so scanners spot a leaked
one.

### Git credentials

A Git credential, `cbg_…`, is a password for one repository's Git over HTTPS that lasts an hour at most. Any caller of the REST API asks for one, `POST /v1/orgs/{org}/repos/{repo}/git-credentials`, with whatever they called with: a session, a personal token, an API key, an app's access token, or a run's, a task's or a delivery's token; clients connected to the [MCP server](mcp-server.md#git-for-git) ask through its tool. It is built for clients whose answers a model reads and keeps, which is why it is short, one repository's and Git's alone ([ENG-434](https://linear.app/arikkfir/issue/ENG-434)).

- **It acts as its caller, through the credential that made it.** A push with it is the caller's push in events, the audit log, authorship and approvals, and every use checks again that the credential that made it acts: once that session signs out, that token or key is revoked or expires, or that app is disconnected, the Git credential stops too. An app's credential follows its grant, whose access tokens come and go while it lasts.
- **Read or write.** Read takes `repo.read` on the repository, and clones and fetches. Write takes `repo.push`, and pushes as the caller would: it also carries `repo.merge` and `repo.bypass` as far as the caller holds them, since a push by someone without `repo.merge` turns a branch's auto-merge off. Both are held of the caller's own, never as a visitor, and as far as their credential lets them use them: an app that only reads gets read alone.
- **One repository, Git alone.** The Git server refuses it at any other repository, public ones included; the REST API, GraphQL, the Admin API and the MCP server refuse it everywhere. It makes no other credential.
- **An hour, never renewed:** it ends an hour after it was made, or when the credential that made it does if sooner; a client asks for another. One caller holds at most 20 that haven't ended for a repository, and gets `429` past them.
- **Kept like the others:** shown once, stored as its hash, audited without it, closed to visitors, and deleted by the hourly maintenance job once it has ended. It is not a personal token: it isn't listed among the caller's tokens and has none of their limits.

### OAuth apps

Cobranch is an OAuth authorization server. Decided on 2026-10-27: an app belongs to the
organization that registers it and acts only there, as itself with client credentials, or for a consenting member
through the authorization code flow with PKCE.

The authorization code half came first, with the MCP server ([signing in with
OAuth](mcp-server.md#with-oauth-as-a-person)): any app that names itself by its client document asks a person's consent,
with no registration, and then acts as that person, read only, read and write, or, an administrator, running the
installation too, in all their organizations or, but for running the installation, those they pick, never beyond what
they may do and never managing their tokens, sessions, keys or grants. The person lists and ends those apps in their
account, under Connected apps, and those holding `org.principals.manage` list the apps that act in their organization.
Apps an organization registers, acting as themselves with client credentials, are still to come.

### Workload identities

A workload identity is a principal plus the rules for trusting an outside token: issuer, audience, and conditions on the
claims, such as a CI system's repository and branch or a cluster's ServiceAccount.

**An outside workload trades its platform’s token for a short-lived Cobranch token**

![An outside workload trades its platform’s token for a short-lived Cobranch token](principals-and-permissions/workload.svg)

## Scopes and grants

A grant is one principal, one role and one scope, and it applies at its scope and everything inside it.

**A grant reaches its scope and everything inside it**

![A grant reaches its scope and everything inside it](principals-and-permissions/scopes.svg)

There is no branch scope: merge requirements and `repo.bypass` decide who changes a branch. A secret, in an organization
or a repository, is a scope for `secrets.manage` and `secrets.read` only; an artifact, attached to a repository or to
none, for its artifact permissions only; and a person for `artifacts.list` and `artifacts.read` on the artifacts they
own ([artifacts](artifacts.md#access)).

- **Who may receive one.** At the installation, users only. At an organization or repository, its members and its own
  principals, and [Anonymous](#visibility) too. Jobs receive only `secrets.read`; their declarations and the ceiling
  decide the rest.
- **Permissions apply where they fit.** A role granted on a repository gives only its repository permissions.
- **An artifact, and a person, are scopes too.** **Agreed** (2026-11-05,
  [ENG-259](https://linear.app/arikkfir/issue/ENG-259)): a grant on one artifact gives only its artifact permissions; a
  grant on a person gives `artifacts.list` or `artifacts.read` on every artifact they own, and everyone holds both on
  themselves; a grant on a repository or at an organization reaches only the artifacts attached to them. An artifact's
  audience lets its repository's or organization's readers view or edit it as a whole
  ([artifacts](artifacts.md#access)).
- **Additive only.** **Agreed:** no deny rules. To give someone less on one repository, give less at the organization
  and more where needed.
- **Nobody grants more than they hold.** Granting a role takes `org.grants.manage` and every permission of the role, at
  that scope; defining a custom role, the same.
- **Administrators do not see content.** **Agreed:** an installation admin who must look inside an organization makes
  themselves its Owner from the Back-office, and that lands in the organization's audit trail.
- **Administration at any scope.** **Agreed:** the Admin API checks these same permissions wherever they are granted, so
  a principal can administer one organization without the installation ([API](architecture.md#api-conventions)).

### Visibility

**Agreed** (review, 2026-10-27): visibility is a label Cobranch infers from grants, never a setting of its own.

- **Private** by default. A new repository's creator becomes its Maintainer, with every repository permission, and
  nobody else but the organization's Owners can reach it. The inference never counts the Owners, who reach everything.
- **Internal** once another of the organization's users, besides its creator and the Owners, holds a grant that reaches
  it.
- **Who reaches it, listed.** A repository's Settings · Access lists every role that reaches it, a row each with when it
  was granted: the grants on the repository, Direct, then the organization's roles that give any repository permission,
  through the organization, the Owners' included. Only the direct ones are granted and revoked there; the organization's
  change on its Members page.
- **Public** once *Anonymous*, the built-in principal that stands for every caller, holds Public reader on the
  repository, which it may only while it holds Visitor at the repository's organization, and while the installation
  allows public access, which is off by default ([public access](public-access.md#how-a-read-is-answered)). Anonymous
  holds those two roles and no other, and whatever it holds counts only for reading: `org.view`, `repo.read`,
  `issues.read`, `artifacts.list` and `artifacts.read`. Its grant at an organization never reaches the organization's
  repositories.
- **Turned public, never granted.** Anonymous's grants change only through `PUT …/visibility`: `org.manage` turns an
  organization public or private, and `repo.manage` a repository, which turns public only in a public organization. An
  organization going private takes its repositories with it, in the same transaction, and a repository going private
  is Internal again while others still reach it.
- **Jobs for outside pushes.** A repository setting, off by default, decides whether jobs run for branch tips pushed
  from outside the organization, by Anonymous or by a user who is not a member. While it is off, such a branch's jobs
  wait for a member with `jobs.run` to start them.

## Secrets

**Agreed** (review, 2026-10-27): a secret is an outside credential an organization or a repository keeps in its
settings, and a grant decides which agents and jobs receive it.

**A grant decides which agents and jobs receive a secret**

![A grant decides which agents and jobs receive a secret](principals-and-permissions/secrets.svg)

A grant on the organization reaches every secret in it, its repositories’ included; on a repository, that repository’s.
No API returns a value: only a job run or an agent task receives it.

- **Where they live.** An organization's settings hold secrets its repositories share; a repository's hold its own.
  `secrets.manage` adds, replaces and deletes them there. A value is encrypted and never read back
  ([architecture](architecture.md#settings-secrets-and-models)).
- **Who receives one.** `secrets.read`, granted on the organization, a repository or one secret. An agent holds the
  credentials of tools beyond Cobranch this way, such as mail, Slack or its model provider.
- **Jobs.** **Agreed** (review, 2026-10-27): `secrets.read` is the one grant a job can receive. A run gets the secrets
  its `/cobranch.yaml` names, if its job holds `secrets.read` on them. Phase 2's pinned job security narrows which
  secrets a branch's jobs may read.
- **The assigner cap.** **Agreed** (review, 2026-10-27): an agent's task receives the agent's secrets whoever assigned
  it, since few people who assign tasks hold `secrets.read` themselves. The risk: an assigner could coax a value out of
  the agent, so a secret goes only to agents trusted with it.

## Permissions

**The core’s permissions, each at one scope**

![The core’s permissions, each at one scope](principals-and-permissions/permissions.svg)

Names are `<object>.<action>`. A release may add permissions but never renames one; later designs add theirs to the
catalog, at the organization: issues add `issues.read`, `issues.write` and `issues.manage`
([issues](issues.md#who-may-do-what)), `issues.read` at a repository too, where it reads the issues attached to it
([public access](public-access.md#how-a-read-is-answered)), and delivery and agents theirs in their own designs. Artifacts add
`artifacts.create` at the repository and the rest on an artifact, a person, a repository or the organization
([artifacts](artifacts.md#access)). The API lists the permissions a role may hold with a label for people and the area
each is about (Organization, Repositories, Reviews, Issues, Agents, Secrets, Webhooks, Artifacts), which the Console's role editor
ticks; a test keeps every such permission labelled.

| Permission | Allows |
| --- | --- |
| `installation.manage` | Change installation settings and identity providers; use the Admin API and the Back-office |
| `installation.users.manage` | See every user; suspend and restore users; revoke their sessions |
| `orgs.create` | Create organizations |
| `org.view` | See the organization's name and slug, and list the repositories one reads |
| `org.read` | See the organization, its members, groups and principals; every role holding it holds `org.view` too |
| `org.manage` | Rename the organization, change its settings, delete it |
| `org.members.manage` | Invite, approve and remove members, and see their emails; manage groups |
| `org.grants.manage` | Define custom roles; grant and revoke roles, within the granter's own permissions |
| `org.principals.manage` | List, create and delete API keys; create and delete OAuth apps and workload identities; manage agents |
| `org.audit.read` | Read the organization's audit trail |
| `agents.create` | Create agents, which the organization owns |
| `agents.assign` | Assign tasks to agents, which then do no more than the assigner can |
| `repos.create` | Create repositories |
| `repo.read` | See and clone the repository; read its branches, commits, annotations, reviews, chats, job runs and logs |
| `repo.push` | Push branches and tags; create and delete branches |
| `repo.merge` | Ask Cobranch to merge a Ready branch |
| `repo.bypass` | Push into or merge a branch whose merge requirements do not hold |
| `repo.manage` | Change settings from the Console, committed to `cobranch/settings`; rename or delete the repository |
| `repo.mirrors.manage` | Add, change, pause and delete the repository's mirrors on other Git hosts; a public one takes `repo.manage` too |
| `annotations.write` | Set annotations on commits, and change or delete one's own |
| `annotations.delete_any` | Delete annotations other principals set |
| `reviews.submit` | Review commits |
| `messages.post` | Post in branch chats, and edit or delete one's own messages |
| `messages.moderate` | Delete others' messages; resolve others' threads |
| `jobs.run` | Start manual jobs; re-run and cancel runs |
| `secrets.manage` | Add, replace and delete secrets in the organization's or a repository's settings |
| `secrets.read` | Receive a secret's value in one's job runs and agent tasks; no API returns a value |
| `webhooks.manage` | Add, change and delete the organization's or a repository's webhooks, replace their signing secrets and read their deliveries ([MCP server](mcp-server.md#events)) |
| `artifacts.create` | Attach new artifacts to a repository ([artifacts](artifacts.md#access)) |
| `artifacts.list` | See artifacts in lists without opening them; on a person, a repository or an organization |
| `artifacts.read` | View an artifact, its versions and who reaches it |
| `artifacts.write` | Add a version to an artifact; change its title and summary |
| `artifacts.manage` | Change an artifact's audience; share, unshare and delete it |

## Roles

**Seventeen built-in roles; each repository role includes the one before**

![Seventeen built-in roles; each repository role includes the one before](principals-and-permissions/roles.svg)

Whoever creates a repository becomes its Maintainer, with every repository permission; nobody else but the
organization’s Owners can reach it until someone grants more. Built-in roles are fixed; an organization defines custom
roles from the same permissions.

- **Custom roles** have a name, a description and any permissions their definer holds, and are granted at an
  organization or on a repository like built-in ones. Editing one changes every grant of it on the next check; one that
  is still granted cannot be deleted.
- **Built-in roles are fixed**, and the installation has no custom roles.
- **Jobs add Secret reader,** a repository role holding `secrets.read` alone, granted to a job on its repository or on
  one secret ([jobs](jobs.md#secrets)).
- **Artifacts add Artifact lister, viewer, editor and owner,** repository roles granted on a repository, on one artifact
  (all but lister) or on a person (lister and viewer); an artifact's owner, who asked for it, holds Artifact owner on it
  ([artifacts](artifacts.md#access)).
- **Public access adds Visitor and Public reader,** which Anonymous alone holds: Visitor, an organization role holding
  `org.view`; Public reader, a repository role holding `repo.read` and `issues.read`. Nobody grants either to anyone
  else, and neither is listed among the roles to grant ([public access](public-access.md#how-a-read-is-answered)).
- **Automation at an organization,** an organization role holding `org.read` and the repositories' Automation, which
  reaches every repository of the organization: the role an admin grants an agent that reviews them all, since a role
  has one scope ([review agents](review-agents.md)).

## How a check runs

**One authorizer answers every check, the same way for every surface**

![One authorizer answers every check, the same way for every surface](principals-and-permissions/check.svg)

A caller that cannot see an object gets `404`, never `403`, so it never learns the object exists.

**REST, GraphQL, Git and the workers all ask the same authorizer**

![REST, GraphQL, Git and the workers all ask the same authorizer](principals-and-permissions/where.svg)

A revoked grant stops working on the very next request. A page of a list never comes back short and never leaks.

Every change to grants, roles, memberships, principals or credentials, every claim, every bypassed requirement and every
Back-office entry into an organization is an event in the [architecture](architecture.md#events-and-background-work)'s
`events` table, naming the actor and whom it acted for. `org.audit.read` reads them as the organization's audit trail.

## Lifetimes

Decided on 2026-10-27: sensible defaults, each an installation setting. The hourly maintenance job drops what expired.

| Credential | Lifetime |
| --- | --- |
| Job's OpenID Connect token, for outside systems | 10 minutes |
| Agent task token | 1 hour, renewed by the controller while the task runs |
| Exchanged workload identity token | 1 hour |
| Job run token | As long as the run, at most 24 hours |
| Invitation, join request | 7 days |
| Session | 7 days without use, 30 days in all |
| Personal token | 30 days by default, at most 1 year |
| API key secret | 1 year by default, or none |
| SSH key, signing key | None; its user removes it |
| Git credential | 1 hour, or less when the credential that made it ends sooner; never renewed |

## Data model

These tables fill in the [architecture's data model](architecture.md#data-model). The job ceiling, like every repository
setting, comes from the default branch's `/cobranch.yaml`.

**The identity tables: who a principal is, how it proves it, and what it is granted**

![The identity tables: who a principal is, how it proves it, and what it is granted](principals-and-permissions/er.svg)

Every row an organization owns carries its `org_id`. A grant’s principal, role and scope are unique together. OAuth apps
and their consents add tables in their own slice.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| Credentials are not principals; an API key is a principal of its own | Scripts never borrow a person's access | Agreed |
| Agents are created by users and owned by the organization | Decided on 2026-10-27; an agent outlives its creator's membership | Changed |
| An agent's task never does more than its assigner can; assigning takes `agents.assign` | Otherwise assigning a task to a stronger agent escalates access | Agreed |
| One principal per job name, capped by a job ceiling in the default branch's `/cobranch.yaml` | Settings live in `/cobranch.yaml`; a branch's own copy counts once merged | Changed |
| Job runs can get Cobranch-signed OpenID Connect tokens | Jobs reach clouds without stored secrets | Agreed |
| Grants only add; there are no deny rules | One rule to reason about; checks never conflict | Agreed |
| Three scopes and no branch scope; a secret is a scope for secret permissions only | Merge requirements already govern branches; a grant can name one secret | Changed |
| An artifact and a person are scopes for artifact permissions only, with a repository and an organization audience | [ENG-259](https://linear.app/arikkfir/issue/ENG-259), the owner's answer 22 (2026-11-05): artifacts are shared with one person, a repository's readers or everyone, and one person's artifacts all at once, as grants | Agreed |
| Grants never cross organizations; outside people join as Guests | An organization sees everyone who can reach it | Agreed |
| Groups hold users and agents and do not nest | A check never walks a tree | Agreed |
| Installation admins see no organization content; entering one makes them Owner, audited | Operators run the installation, not the organizations | Agreed |
| The chart's values name the first installation admins | Nobody becomes an administrator by being first | Agreed |
| New members default to Member, which reads only the repositories it is granted | Review, 2026-10-27: a new repository is private to its creator | Changed |
| A verified email claims a login-less user; a background task rewrites its references | The commits become the person's without a long transaction | Agreed |
| ~~The AI reviewer is a built-in agent holding Automation in every organization~~ | It reads, annotates, reviews and posts, and nothing more | Superseded 2026-12-14: organizations define their own review agents ([review agents](review-agents.md)) |
| Commits signed by a key of the committer's verified email show as Verified; a branch can require them | Authorship can be proven, not only claimed | Agreed |
| Visibility is inferred from grants, never counting the Owners: Private, Internal once a user besides its creator can reach a repository, Public once Anonymous can | Review, 2026-10-27: one model for access, no setting to drift from it | Agreed |
| Anonymous is the one built-in principal, a row of its own kind, and can hold any repository role at a repository or its organization; Signed-in users is gone | Review, 2026-10-27: Internal means the organization's own users | Changed |
| Anonymous holds Visitor at an organization and Public reader on a repository, and nothing else; what it holds counts only for reading, its organization grant never reaches a repository, and only while the installation allows public access | Public access, 2026-11-29 ([public access](public-access.md#decisions)) | Changed |
| Listing an organization's API keys takes `org.principals.manage`, not `org.read`: a Guest no longer lists them | Public access, 2026-11-29: the open question from the roles work | Changed |
| Jobs for tips pushed from outside the organization run only where the repository allows it; off by default | Otherwise an anonymous push runs its code with the job's secrets | Agreed |
| Secrets live in organization and repository settings; `secrets.read` on the organization, a repository or one secret decides who receives them | Review, 2026-10-27: how agents hold outside credentials | Agreed |
| A job can receive `secrets.read`, its one grant | Review, 2026-10-27: jobs need outside credentials; phase 2 narrows which | Agreed |
| An agent's task receives the agent's secrets whoever assigned it | Review, 2026-10-27: few assigners hold `secrets.read`; the risk is an assigner coaxing a value out | Agreed |
| Each organization chooses among the installation's identity providers, any OpenID Connect provider | Decided on 2026-10-27; an organization keeps its members on providers it trusts. Widened from Google only on 2026-10-30 ([sign-in and organizations](sign-in-and-organizations.md#identity-providers)) | Agreed |
| An OAuth app belongs to the organization that registers it | Decided on 2026-10-27; an organization answers for every app that reaches its data | Agreed |
| Credentials' lifetimes default as listed, each an installation setting | Decided on 2026-10-27; machines get short tokens, people longer sessions | Agreed |
| Any caller gets a Git credential for one repository, for an hour, acting as them through the credential that made it, to write with `repo.merge` and `repo.bypass` as far as they hold them | 2026-12-16: clients connected through the MCP server use Git without an API key kept by hand; a push with it lands as the caller's own would | Decided |
| Organizations provision their members from their identity provider (SCIM) | Review, 2026-10-27: yes, in phase 2 | Planned |
| How phase 2's pinned job security meets the job ceiling | Belongs to phase 2's jobs design | Deferred |

The core's eleven built-in roles and 25 permissions are agreed too; the review added the two secret permissions, and the
AI reviewer Automation at an organization. The four artifact roles and five artifact permissions were agreed on
2026-11-05 ([artifacts](artifacts.md#access)), and `org.view` with the roles Visitor and Public reader on 2026-11-29
([public access](public-access.md#decisions)).

## Open questions

None: the review on 2026-10-27 settled every question and proposal on this page, under [Decisions](#decisions).

Cobranch is a Kfirs project, created by Arik Kfir.

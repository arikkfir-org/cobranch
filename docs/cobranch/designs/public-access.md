# Cobranch public access

> **Snapshot.** This design lives in its [public access page](https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-29, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-11-29 · [ENG-339](https://linear.app/arikkfir/issue/ENG-339) · Builds on [visibility inferred
from grants](principals-and-permissions.md#visibility) · Adds a third role to [tenant
isolation](tenant-isolation.md#roles-and-policies) · A product feature

An organization can turn public, and then each of its repositories on its own. Anyone, signed in or not, reads a public
repository’s branches, files, jobs, logs, deliveries, environments, issues and public artifacts, and nothing else. Three
layers, each closed by default, keep the rest private, and a check of what would be published comes before anything is.

## Scope

How an organization and its repositories become readable by anyone, as a feature of the product that any installation
can use or leave off. This is a plan, agreed on 2026-11-29: it settles the model and slices the work into issues. How one
installation turns it on over the data it already holds, searching that data for secrets first, is that installation's
work, outside this snapshot.

**Public is opt-in three times: the installation allows it, the organization turns public, then each repository**

![Public is opt-in three times: the installation allows it, the organization turns public, then each repository](public-access/model.svg)

Turning an organization private again takes every one of its repositories private with it, in the same transaction.

- **Public is opt-in three times.** The installation allows it (off by default), an organization turns public, and then
  each repository does, one at a time. A repository can be public only while its organization is; its other repositories
  stay private.
- **A visitor is anyone reading through Anonymous.** A caller with no credential, and a signed-in person who isn't a
  member, see exactly the same.
- **Read-only.** A visitor changes nothing: no pushes, comments, issues, runs or reactions. Contributing means joining
  the organization, as today.
- **Built on what is agreed.** The [principals design](principals-and-permissions.md#visibility) already makes Public a
  label inferred from grants to the built-in principal Anonymous, whose row exists since the first migration. This plan
  builds that, and changes three of its points, marked under [Decisions](#decisions).

## Who sees what

A visitor of a public repository sees what the owner asked for, and what those pages can't be read without.

| Surface | A visitor sees | A visitor never sees |
| --- | --- | --- |
| The organization | Name, slug, its public repositories | Members, roles and grants, invitations, API keys, secrets, agents and their tasks, models, spend of any kind (agents', tasks', models'), caps, usage and limits, the activity and audit trail, every Settings page |
| Branches and files | Branches, tags, commits, diffs, files, blame, history, annotations, the branch's status and merge requirements | Who has access; every repository Settings page; secrets, even their names; what a task or review cost |
| Jobs and logs | Runs, their steps, their definition, their logs, archived and live, masked as today | The run's token and Secret; webhook signing secrets; the names of the secrets a failure names |
| Delivery and environments | Targets' names, deliveries and their states, environments, their objects' kinds, names and health, the environment's URL | The rendered manifests; the cluster a target names; why a delivery failed or waits, and its target's annotation's summary |
| Issues | Issues attached to a public repository: fields, labels, activity, comments, linked branches | Issues attached to a private repository or to none |
| Artifacts | Artifacts of the repository whose owner marked them public, every version | Every other artifact, listed or not |
| Reviews and chats | Reviews, review threads and the branch's shared chat, read-only | Every private conversation; agents' task transcripts |

- **Spend and settings are never public** (owner, 2026-11-27). No visitor permission reaches agent spend, task spend,
  caps or any other cost, nor any organization or repository Settings page or the API behind one; `task_spend`, the
  limits' and the settings' tables aren't on `cobranch_public`'s list, and the leak tests name each of these operations.
- **404, never 403.** Whatever a visitor may not read answers as if it didn't exist, as the
  [authorizer](principals-and-permissions.md#how-a-check-runs) already answers everyone.
- **People are named where they acted.** A commit's author, an issue's reporter and a comment's writer show by display
  name. Emails show only where Git history itself holds them.

## How a read is answered

**How a read is answered: own grants first, then what Anonymous holds, kept to reading**

![How a read is answered: own grants first, then what Anonymous holds, kept to reading](public-access/check.svg)

The same answer for a caller with no credential and for a signed-in person who isn’t a member: both are visitors.

- **One new permission, `org.view`:** see the organization's name and slug, and list the repositories one reads.
  `org.read` keeps the rest (members, roles, principals), and every role that holds `org.read` gets `org.view` with it.
  A visitor never holds `org.read`.
- **Two new built-in roles, for Anonymous alone.** *Visitor*, an organization role holding `org.view`; *Public reader*,
  a repository role holding `repo.read` and `issues.read`. An organization is public when Anonymous holds Visitor at it;
  a repository when Anonymous holds Public reader on it. Neither role reaches anything the other scope holds, so a
  public organization's repositories stay private until each is published.
- **`issues.read` becomes a repository permission too.** Held on a repository, it reads the issues attached to that
  repository. Held at the organization, it reads them all, as today.
- **Artifacts get a public audience.** Beside its repository and organization audiences, an artifact gains a public one,
  none or view, which its owner sets with `artifacts.manage`. It counts only while the artifact's repository is public.
  Sharing with "the repository's readers" never becomes sharing with the world by itself.
- **The clamp.** Whatever Anonymous is granted, the authorizer passes on only five permissions: `org.view`, `repo.read`,
  `issues.read`, `artifacts.list` and `artifacts.read`. A grant of any other role to Anonymous is refused when it is
  made, and would give nothing if it existed.
- **The rules, held in the store's transaction.** Granting Public reader takes a public organization and an installation
  that allows it; revoking Visitor revokes every Public reader in the organization; turning the installation setting off
  leaves the grants in place and makes them count for nothing.
- **Tokens.** A personal token that lists no read permission, a run's token and a task's token still read what is
  public: public is what anyone reads.

## Three layers

**Three layers stand between a visitor and private data, each closed by default**

![Three layers stand between a visitor and private data, each closed by default](public-access/layers.svg)

A mistake in one layer is held by the next: an operation opened by accident still finds nothing it may read.

- **The adapters are closed by default.** Every REST operation, and every GraphQL field that runs a resolver, answers a
  caller with no credential `401` (`UNAUTHENTICATED`) before its handler reads a body. Each read that a visitor may make
  is marked, `x-visitor` in the OpenAPI document and `@visitor` in the GraphQL schema, one by one; the few that read
  nothing of an organization's, such as the version, take no credential and are named in a list of their own. A test
  lists every operation and field, and fails one that admits a caller with no credential unmarked and unlisted, a marked
  operation that isn't a `GET` of an organization's path or [the home](homepage.md#the-read), or a marked mutation.
- **A signed-in visitor finds the rest missing.** Whoever holds nothing of their own at the public organization a
  request reads, nor on the public repository when it reads one, reads its marked operations and fields as a visitor,
  and every other one there answers `404` (`NOT_FOUND`) as if it weren't there; asking to join is the one exception. A
  private organization or repository has no visitors: its services answer whoever holds nothing there, as before. A
  GraphQL mutation names what it changes by ID, so its service answers it, and refuses a visitor, whose permissions only
  read: `FORBIDDEN` where they read, `NOT_FOUND` elsewhere.
- **The authorizer is unchanged in shape.** Services keep asking `Can` and `Holds`; the grants store adds Anonymous's
  grants to the caller's own, clamped. No service learns the word "public".
- **PostgreSQL gets a third role.** A visitor's work runs pinned to the organization, as [tenant
  isolation](tenant-isolation.md#a-pinned-query) pins it, but as role `cobranch_public` instead of `cobranch_tenant`.
  This is the repository policy that design deferred "until a repository can be hidden".

| `cobranch_public` | What it means |
| --- | --- |
| `SELECT` only | No visitor request writes a row, whatever the code does; nor may it call a function that writes as the tables' owner |
| Privileges on a list of tables | The organization and its repositories with their slugs; code (`refs`, `packs`, `pushes`, `commits`, `branches`, `annotations`, `merge_requirements`, `settings_files`, `reviews`); `jobs`, `job_runs`, `job_run_steps`, `run_artifacts`; `delivery_targets`, `environments`, `environment_objects`, `deliveries`; `issues`, `issue_labels`, `labels`, `branch_issues`; `chat_threads`, `chat_messages`; `artifacts`, `artifact_versions`; and parts of `events`, `principals`, `grants` and `roles` |
| Every other table is closed | `secrets`, `credentials`, `memberships`, `invitations`, `model_providers`, `agents`, `agent_tasks` and their entries, `task_spend`, `organization_limits`, `review_settings`, `installation_settings`, `mirrors`, `preferences`, `conversations`, `audit_log`, `sessions`, `delivery_renders`, the tokens' tables and the counters: reading one fails, loudly. Each carries a policy `public` that admits nothing, so its catalog says the choice was made |
| Policy `public` on `organizations` and `repositories` | Shows the pinned organization only while it is public, and its public repositories alone |
| Policy `public` on every listed table with `repo_id` | Shows rows of public repositories alone: branches, commits, runs, deliveries, environments, issues, reviews, artifacts the owner made public |
| Policy `public` on listed child tables | Through the parent, whose own policy holds it: run steps, run artifacts, environment objects, artifact versions, issue labels, chat messages; labels that a public issue carries; chat threads on a branch or an issue the visitor reads, never a private conversation's |
| `events` | An issue's activity and the events of the chats the visitor reads, which their live updates follow; never the organization's own activity |
| `principals` | Who acted, by name, while the organization is public: its members, its jobs, targets and agents, and Cobranch's own principals. Never another organization's people, an API key or a mirror |
| `grants` and `roles` | Anonymous's grants at the organization while it is public and at its public repositories, and the roles they hold: what is public, so that a visitor's read says so. Never a grant to anyone else, nor another role |

- **Two columns make the policies cheap.** `organizations.public` and `repositories.public`, kept by triggers on
  `grants`, `organizations` and the installation setting, so a policy reads a boolean instead of joining grants to roles
  on every row. The grant stays the truth: a write to the column itself is overwritten with what the grants make it, and
  a test holds the columns to them step by step.
- **Who runs as `cobranch_public`.** Whoever answers a request marks it a visitor's (`auth.AsVisitor`) once it knows the
  caller holds nothing of their own in the organization. Every scope of that request's work in an organization (`In`,
  `Of`) then pins as `cobranch_public` instead of `cobranch_tenant`, through `pin_visitor`, and no store changes. The
  authorizer's own reads of grants, roles and the installation setting, which that role may make only in part, run as a
  member's work would (`Checking()`): it needs them to decide what a visitor may read, and answers only whether a
  permission is held. A member's request runs as `cobranch_tenant`, as today; `Everywhere` runs as the owner, as today,
  so finding an organization by its slug still comes first.
- **A visitor's work names its organization.** A visitor's `Deferred` transaction is refused, and a visitor's work never
  joins a member's transaction, nor a member's a visitor's: each would read rows the other may not.
- **A new table says whether visitors read it.** Its migration ends with `SELECT open_to_visitors('<table>');`, which
  opens the rows of public repositories, or the rows of a condition it names, or with
  `SELECT close_to_visitors('<table>');`. A test fails a table that does neither, and one opened without row-level
  security or with more than `SELECT`. A child table without `org_id` that visitors read gets row-level security here,
  with a policy `members` that keeps `cobranch_tenant` reaching every row as before.
- **What the database can't hold.** Logs, Git packs and artifact bodies kept in blob storage are outside any policy: for
  those the service's check is the only layer, so each has a test that a visitor is refused the private ones by ID.
- **Unreachable commits.** A commit that no live ref reaches (a deleted branch, a rewritten history) answers 404 to a
  visitor, by SHA too, in the API and over Git. A delivery of one shows a visitor no subject, and runs asked for by its
  SHA are none. The runs and deliveries themselves stay listed: their logs are what the publication check reads, and
  their SHAs say nothing of the commit.
- **Agents' work stays closed.** A branch shows a visitor no AI review, a run of a job that names an agent no task, an
  issue assigned to an agent no task, a message no task it came from or asked for, and an artifact no task that wrote
  it: tasks are agents' work, which `cobranch_public` doesn't read.
- **Failures name no secret, nor a cluster.** A run whose job may not read one of its secrets names the secret for the members who must grant it; a visitor reads its reason, and its job's annotation, with "one of the organization's secrets" or "one of a repository's secrets" in its place, and "its repository" where a grant reaches it. A delivery's reason says what its target's cluster answered, which may name the cluster, where it is and the secret that holds its kubeconfig: a visitor reads a delivery, and its target's annotation `delivery/<target>`, without it.

## Making something public

**Making a repository public: a check of what would be published comes first**

![Making a repository public: a check of what would be published comes first](public-access/publish.svg)

A report is stale once anything it scanned changed: a push, a new run, a new comment. Going private again needs no
check.

- **The publication check is part of the product.** It scans what would become public and reports where something looks
  like a secret: the repository's whole Git history on every ref, archived logs, issues and their comments, the shared
  chats and reviews, artifacts marked public, deliveries' messages and environment URLs.
- **Two kinds of search.** Patterns for well-known credentials, Cobranch's own prefixed tokens among them; and the exact
  values of the organization's and repository's stored secrets, plain, base64, hex and URL-encoded, which only Cobranch
  can search for because it holds their key. The values never leave the scan: a finding holds the place and the secret's
  name, never the value.
- **Findings are fixed or dismissed, each by a person,** and both are events in the audit trail. The switch stays off
  while one is open.
- **Preview as a visitor.** Someone who may publish sees the organization or repository as a visitor would once public:
  the same pages, through the same clamp, before anyone else can.
- **Who may publish.** An organization: `org.manage`. A repository: `repo.manage`, in a public organization. Both in
  Settings · General, behind a dialog that names what becomes public and takes the slug typed out.
- **Going private again** is immediate and needs no check. What was public may have been copied; the dialog says so.
- **Once public, new content is public as it is written.** Masking keeps a run's secrets out of its logs, as today.
  Each push to a public repository is scanned before it lands, and refused while it would publish what looks like a
  secret ([push scanning](push-scanning.md), [ENG-338](https://linear.app/arikkfir/issue/ENG-338)).

## API, Console and Git

| Where | What changes |
| --- | --- |
| REST | Operations marked `visitor` admit Anonymous; `GET /orgs/{org}` and a repository carry `visibility` (`private`, `internal`, `public`); `PUT …/visibility`; `POST`, `GET …/publication-checks`; `GET /installation` says whether public access is allowed, and where the installation's Console and Git server answer |
| GraphQL | `organization`, `repository` and the fields under them resolve for a visitor; `viewer` is null without a credential; subscriptions on public subjects open for visitors |
| Live updates | The long polls and subscriptions a member's page uses, for the same subjects, limited per address |
| Rate limits | Each REST and GraphQL server replica answers one visitor's address 300 requests a minute, 30 of them costly reads (a diff, a Markdown file's rendered change, blame, a tree's last commits, a run's logs), a minute's worth at once and then at that rate; past either it answers `429` (`rate.limited`) with `Retry-After`, or `RATE_LIMITED` with `retryAfterSeconds`. A GraphQL operation counts once, and each costly field in it once more; an IPv6 address counts by its /64. Members and previews aren't limited. The chart's `visitors` values change both, and name how many proxies in front of the servers append to `X-Forwarded-For` (D15). Git's clones and fetches aren't counted yet |
| Console | A signed-out shell: the public organization and repository pages with a Sign in button, a static organization row in place of the switcher when signed out (a signed-in non-member keeps their own), the pane only on a branch's and an issue's page, read-only on its shared chat with no composer and no private conversation, no settings, every action hidden; a Public badge beside the name; an artifact's access dialog sets its public audience, Everyone, and one everyone reads shows Public on its page and in the lists' Access column; the two switches, the check's report and the preview. Where the installation forbids public access, neither switch turns anything public, and an organization or repository still public shows Public, paused in its Settings: its grants stay, visitors find nothing until the installation allows it again, and Make private still works. Each screen is in Figma first |
| Git over HTTPS | Clone and fetch of a public repository need no credential; a push still asks for one. Git over SSH needs a key, as always, and a non-member's key reads what is public. A visitor's fetch speaks protocol v0 and gets only what a live branch or tag reaches (D14): a want of anything else asks a caller with no credential for one, so a member's client that fetched as nobody asks again as the member, and refuses a visitor with a credential as Git does, `not our ref` |
| Back-office | The installation setting, beside sign-up policy; the list of public organizations |

- **A signed-out visit to a private page** shows the sign-in page, as today: the Console can't tell private from
  missing, and doesn't try.
- **Crawlers.** The Console serves `robots.txt` allowing public pages. Pages built for search engines are out of scope.

## Data model

| Table | Change |
| --- | --- |
| `roles` | `org.view` added to every role holding `org.read`; built-in roles Visitor and Public reader; `issues.read` allowed in repository roles |
| `organizations`, `repositories` | `public boolean`, kept by a trigger |
| `artifacts` | `public_access` (`none`, `view`) |
| `installation_settings` | `public_access` (`forbidden`, `allowed`), `forbidden` by default |
| `publication_checks` | New: `id`, `org_id`, `repo_id` (none for an organization's), state, what it scanned and at which versions, its findings (place, kind, the secret's ID, a decision and who made it), `created_by`, `created_at`; policy `organization`, trigger `audit()` |
| PostgreSQL roles | `cobranch_public`, its privileges and policies, and `pin_visitor`; a migration that adds a table opens it to visitors or closes it, and a test fails one that doesn't say |

Migration numbers come from the registry when each slice starts.

## Decisions

| # | Proposal | Why | Rejected | Decision |
| --- | --- | --- | --- | --- |
| D1 | Public stays a label inferred from grants to Anonymous | One model for access, agreed on 2026-10-27; the Access page lists Anonymous like any principal; the authorizer needs no second rule | A `visibility` column that services check beside grants: two sources that drift | Agreed |
| D2 | An organization's grant to Anonymous never reaches its repositories | The owner's rule: a public organization's other repositories stay private. The principals design let an organization-wide role do it | Reader at the organization for Anonymous | Agreed |
| D3 | Anonymous is read-only, by a clamp in the authorizer | The principals design allowed Anonymous any repository role, `repo.push` included; nothing asks for that, and a mistaken grant must not open writes | Trusting each grant to be right | Agreed |
| D4 | Public access is an installation setting, off by default | An operator who never thinks about it exposes nothing. The principals design implied on, with a way to forbid | On by default | Agreed |
| D5 | `org.view`, apart from `org.read` | A visitor sees an organization's name, not its members and principals | Giving Anonymous `org.read` and hiding lists case by case | Agreed |
| D6 | A Guest no longer lists API keys | Listing them moves from `org.read` to `org.principals.manage`: the open question from the roles work, settled in slice 1 | Leaving it, since visitors never hold `org.read` | Agreed |
| D7 | A public audience per artifact | "Shared with the repository" was said to a team, not the world | Publishing every repository-audience artifact with its repository | Agreed |
| D8 | Rendered manifests stay private | A chart renders Secrets and credentials in environment variables; nobody asked to publish them | Masking `Secret` objects: other kinds carry credentials too | Agreed |
| D9 | A third database role, `SELECT` only | A visitor is the caller least known; the database should hold it hardest | Policies alone on `cobranch_tenant`: a visitor's query could still write, and still read any table | Agreed |
| D10 | A check before publishing, in the product | Every operator's organizations hold old logs and history written when they were private; only Cobranch can search for its own stored secret values | A warning dialog alone | Agreed |
| D11 | A request marks itself a visitor's; the stores' scopes stay | The scope a store names still says which organization, and the mark only which role pins it, so the API marks a visitor's requests and no store method changes; only the grants store's reads for the authorizer name `Checking()` | A visitor's twin of each scope, `InAsVisitor` beside `In`: a second call at every store method a visitor reaches | Decided |
| D12 | Visitors read the names of the organization's members alone | A public organization doesn't open the installation's directory of people; someone who acted and has since left shows unnamed | Every person on the installation, as members read them | Decided |
| D13 | Visitors read Anonymous's grants and the roles they hold | What is public is no secret: a visitor's read of an organization or a repository then says it is public as a member's does, and still runs as `cobranch_public`. The authorizer alone reads as a member's (`Checking()`), since it reads the caller's own grants and the installation setting and answers only yes or no | Every store read that touches grants run as a member's (`Checking()`): a read that returns rows would then step outside the third layer | Decided |
| D14 | A visitor reads a commit, tree or blob only while a live branch or tag reaches it | Archived branches aren't refs, and the publication check scans what live refs reach: a commit only an archived or deleted branch, or a rewritten history, still holds was never checked. Visitors still list archived branches; one whose head no live ref reaches answers 404 for its code, in the API and over Git, and the Console shows its code tabs empty. Pushes recorded every commit a branch ever held, and the API reads a commit, its annotations and reviews, and history along first parents from those records, so for a visitor it first asks the Git server whether a live ref reaches the commit. Git's own `uploadpack.allowReachableSHA1InWant` holds commits alone, in protocol v0 alone, and lets any tree or blob through by its name, so the Git server reads a visitor's wants itself before `upload-pack` runs and speaks v0 to visitors. A caller with no credential who wants what no ref reaches gets a challenge rather than a refusal, since Git sends its credential only once asked: an agent's fetch of an archived head by its SHA then asks again as the agent | Visitors read whatever the repository keeps, archived heads included: the check would have to scan every archived head, and a history rewritten to drop a secret would still serve it by its SHA | Decided |
| D15 | Visitors' limits are each replica's, in memory | They bound what one address asks of one server, which is what they protect, with nothing written per request and no store to run; an address gets as much of each replica | A shared counter in PostgreSQL or a cache: a write on every visitor's request, for a bound that is still each replica's capacity |

## Security and failure modes

| What goes wrong | What happens |
| --- | --- |
| An operation is opened to visitors by mistake | The authorizer answers 404; were that wrong too, `cobranch_public` shows no private row |
| A service forgets a check on a public repository's sibling | The policy shows the visitor public repositories alone |
| A query reaches for a table visitors don't read | PostgreSQL refuses it and the request fails with 500: found in tests, not in a leak |
| Someone grants Anonymous a stronger role | Refused when made; clamped to reading if it existed |
| An organization goes private while its repositories are public | They go private in the same transaction |
| A secret sits in old logs or history | The publication check finds its exact value; the switch stays off until it is fixed or dismissed |
| A secret is printed transformed, or was never stored in Cobranch | Patterns may miss it: the residual risk a person's reading covers, and why an installation publishing old data scouts it with outside scanners too |
| Visitors hammer costly reads | The per-address limits, costly reads' ten times tighter: `429` with `Retry-After` once an address has spent a minute's worth |
| A log object or pack is asked for by ID | The service's check is the only layer; each has a test |
| A visitor asks for a commit or a file by its SHA that only a deleted, archived or rewritten branch held | The API answers 404, and Git a challenge with no credential or `not our ref` with one (D14) |
| Public access must stop now | The installation setting, off: every visitor read answers 404 on the next request |

## Slices

**Seven slices; each merges and deploys alone, and nothing is reachable by a visitor until the third**

![Seven slices; each merges and deploys alone, and nothing is reachable by a visitor until the third](public-access/slices.svg)

Slices 4, 5 and 6 run in parallel once slice 3 is in.

One Linear project, [Public organizations and
repositories](https://linear.app/arikkfir/project/public-organizations-and-repositories-62b02f42d5fa), an issue per
slice.

| Slice | Issue | Done when | Pull requests |
| --- | --- | --- | --- |
| 1 · The model | [ENG-339](https://linear.app/arikkfir/issue/ENG-339) | An Owner can turn an organization and a repository public through the API where the installation allows it; the rules hold; the authorizer answers for Anonymous; a Guest no longer lists API keys. No visitor reaches anything yet | 2: the permission, roles and clamp; the setting, visibility API and Back-office |
| 2 · The database role | [ENG-340](https://linear.app/arikkfir/issue/ENG-340) | A visitor's scope runs as `cobranch_public`; tests show it reads public rows alone and writes nothing | 1 |
| 3 · The API's reads | [ENG-341](https://linear.app/arikkfir/issue/ENG-341) | With no credential, `curl` reads a public repository's branches, files, runs, logs, deliveries, environments, issues and public artifacts, and gets 404 for every private ID; a signed-in non-member holds exactly a visitor's permissions, and finds the access list, API keys, mirrors, spend and settings missing; the leak tests run in CI | 3, by area: organization and code; jobs, logs and delivery; issues and artifacts, with live updates and limits. The first two make visitors of callers with no credential alone, and a signed-in caller reads as themselves, as before; the third makes a signed-in non-member a visitor too, once every area reads as one. An installation allows public access only on a build with all three |
| 4 · The Console | [ENG-342](https://linear.app/arikkfir/issue/ENG-342) | A signed-out browser opens a public organization and repository, light and dark, as its Figma screens; an Owner flips the switches | 3: the signed-out shell and pages; the switches and badges; artifacts' public audience |
| 5 · Git over HTTPS | [ENG-343](https://linear.app/arikkfir/issue/ENG-343) | `git clone` of a public repository works with no credential; a private one still asks | 1 |
| 6 · The publication check | [ENG-344](https://linear.app/arikkfir/issue/ENG-344) | Turning public takes a clean report; a planted secret in a log, a commit and an issue is found; preview as a visitor works | 2: the scan and report; the gate, preview and Console |
| 7 · An installation goes public | [ENG-345](https://linear.app/arikkfir/issue/ENG-345) | One installation turns the setting on over the data it already holds, once it has scouted that data for secrets | Outside the product: that installation's own |

Each slice's design changes ship with it: this page becomes `docs/cobranch/designs/public-access.md`, and the
principals, tenant isolation, artifacts and issues designs are corrected by the slices that change them.

## Open questions

None: the owner answered them on 2026-11-29.

| # | Question | Answer |
| --- | --- | --- |
| 1 | Do visitors see reviews and branch chats? | Show them, read-only, with issue comments |
| 2 | May a signed-in person who isn't a member open an issue or comment? | No. Signed in but not a member of the organization or repository is a visitor, with a visitor's permissions and nothing more |
| 3 | Scanning pushes to public repositories before they land, and new logs as they are archived | A follow-up, once this is live: [push scanning](push-scanning.md), [ENG-338](https://linear.app/arikkfir/issue/ENG-338) |

Cobranch is a Kfirs project, created by Arik Kfir.

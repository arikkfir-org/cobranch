# The Cobranch publication check

> **Snapshot.** This design lives in its [publication check page](https://claude.ai/artifact/3j4gFyoshQhkDuNa5RwQBP),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-30, and synced
> again once Cobranch's shape settles.

**Status**: Being built 2026-11-30 · Gates [public mirrors](remote-mirrors.md#publishing-through-a-mirror) · Searches
[stored secrets](jobs.md#secrets) · Reused by [public access](public-access.md#making-something-public)

Before something private is published, Cobranch scans everything that would become public for what looks like a secret:
well-known credential patterns, and the exact values of the organization’s own stored secrets, which only Cobranch can
search for because it holds their key. A person fixes or dismisses each finding, and only a clean check lets the
publication go ahead.

## Scope

How Cobranch checks what something private would publish before it is published: a repository's whole Git history and
every row of it a visitor would read, its runs and their logs, its issues, chats and reviews, its deliveries and
environments, its artifacts marked public, or what an organization says of itself; through a mirror on a public remote,
and, with the [public access plan](public-access.md#making-something-public), when the repository or the organization
itself turns public. The check is a product feature of its own, in a package of its own, which the mirrors service calls
and making something public calls unchanged.

**Before something private is published, a check scans it, people decide each finding, and only a clean check lets it
through**

![Before something private is published, a check scans it, people decide each finding, and only a clean check lets it through](publication-check/overview.svg)

Clean means done, complete and with no open finding: a scan that found nothing is clean at once. Making something public
also needs it current: nothing it read changed since.

- **What would become public is scanned whole.** Every file version every ref reaches, every commit message and every
  annotated tag: a secret deleted ten commits ago is still published by a push of the history. And every row a visitor
  would read: a run's definition, the log kept of it, an issue's old title, a comment ([what a check
  reads](#what-a-check-reads)).
- **Two kinds of search.** Patterns for well-known credentials, Cobranch's own tokens among them; and the exact values
  of the organization's stored secrets, in the forms they are written in, which only Cobranch can search for because it
  holds their key ([what it looks for](#what-it-looks-for)).
- **A person decides every finding.** Fixed or dismissed, by someone who may publish the repository, and audited.
  Nothing is decided for them ([findings and decisions](#findings-and-decisions)).
- **Only a clean check lets it through.** Done, complete, and with no open finding. A public mirror waits for that;
  making something public waits, too, for a check that is current: one that read every source and read it as it is now
  ([current, and the switch](#current-and-the-switch)).
- **Out of scope:** rules a person writes. Each push to a public repository is scanned before it lands by [push
  scanning](push-scanning.md), a design of its own; rules are an [open question](#open-questions).

## What a check reads

A check names its sources, and reads only those: every check of a repository names them all, the history at one snapshot
of the repository taken when the scan starts, and the rows as the scan reaches them; a check of an organization's own
content names `organization` alone.

| Source | What it reads | Status |
| --- | --- | --- |
| `git` | Every file version the repository's refs reach, each blob once, with the oldest commit that brought it in and its path there, or, for a tree or a blob a tag names that no commit holds, the name Git gives it (`refs/tags/v1:config.yml`); every commit's message; every annotated tag's message, by its ref, and the message of each tag one names in turn; every ref's name, a branch's or a tag's, by the object it points at | Built |
| `repository` | What the repository says of itself: its slug, name and description; and its archived branches' names, which no ref holds but a visitor reads as a live branch's | Built |
| `annotations` | The annotations on its commits: their names, summaries and links | Built |
| `jobs` | Its runs, each with what triggered it, its job's definition then, why it ended and its steps' reasons; and the log kept of each of a run's containers, from the object store | Built |
| `issues` | The issues attached to it, their titles, descriptions and activity (what their events kept, their titles before among it); the labels they bear; the messages of their chats | Built |
| `reviews` | Its reviews' bodies, the messages of its branches' chats, their threads included, and its branches' descriptions | Built |
| `deliveries` | Its deliveries' triggers and reasons; its environments' branches, namespaces, revisions and objects, what a visitor's environment URL is made of | Built |
| `organization` | What an organization says of itself: its URL name (slug) and name, all a public organization shows of itself beside its repositories; the only source of an organization's own check | Built |
| `artifacts` | The artifacts its owners marked public, which a visitor of the public repository reads: their titles and summaries, and every version's body and note | Built |

- **One snapshot.** The scan reads the refs and packs as they were when it was claimed, as a mirror's sync does: a push
  during the scan changes nothing it reads, and the report records every ref and its commit.
- **Each blob once.** A file that stays the same over a thousand commits is read once; the finding counts how many
  versions of the file hold it.
- **Rows as a visitor reads them.** A row is read by its fields, and a finding names the row, the field and where in it:
  an issue's description, the log of a run's container, a comment on a branch. A JSON field, such as a run's definition,
  is read by its strings, unescaped, so a value it escapes is found as it is. A deleted message, a person's private
  conversation and a log whose run is gone show to nobody, and aren't read.
- **Rows are of their moment too.** They are read a page at a time, at no one snapshot: what changed after the scan
  began may or may not be in it, so the check records `scanned_at`, when it began to read, and what changed after is a
  newer check's.
- **Names, without the value.** A finding in a ref's name names the object the ref points at, and the commit when a
  branch names it, and one in an archived branch's name the branch by its ID: a finding never holds the name. The
  check's `refs`, the snapshot it scanned at, still lists every ref by its name, one that holds a secret included: it
  shows only to those who may publish, as the findings do, and never to a visitor.
- **Each artifact once.** What many versions of an artifact hold is one finding, which the oldest version holding it
  stands for, counting the versions, as a job's runs are; the report counts the artifacts read.
- **Skipped, and counted.** A binary file (a NUL byte in its first 8,000) and a file or a log over 16 MiB are skipped;
  the report says how many. A submodule pins another repository's commit and holds no file to read. A commit or an
  annotated tag over 16 MiB isn't skipped: no message is that large but one that hides something, so the check fails,
  naming it.
- **An organization's own check.** `repo_id` is empty for a check of an organization's own content: making an
  organization public waits for one, and each of its repositories made public waits for a check of its own. An
  organization has at most one unfinished check of its own, as a repository has.

## What it looks for

**Two searches in one pass: credential patterns, and the organization’s own secret values in the forms they are written
in**

![Two searches in one pass: credential patterns, and the organization’s own secret values in the forms they are written in](publication-check/search.svg)

A secret shorter than 8 bytes can’t be told from ordinary text: it isn’t searched, and the report counts it.

| Rule | Finds |
| --- | --- |
| `cobranch-token` | Cobranch's own secrets: sessions, API keys, personal tokens, and runs', tasks' and deliveries' tokens, checked by their checksum so a look-alike isn't one |
| `private-key` | A PEM private key of any kind |
| `aws-access-key-id` | An AWS access key's ID |
| `github-token`, `github-fine-grained-token` | GitHub's personal, OAuth, App and refresh tokens |
| `gitlab-token` | A GitLab personal token |
| `google-api-key` | A Google API key |
| `slack-token`, `slack-webhook` | Slack's tokens and webhook URLs |
| `stripe-secret-key` | Stripe's live secret and restricted keys |
| `anthropic-api-key`, `openai-api-key` | Language model providers' keys |
| `npm-token`, `pypi-token` | Package registries' tokens |
| `sendgrid-api-key`, `digitalocean-token`, `hashicorp-vault-token`, `azure-storage-key` | Those services' keys and tokens |

- **Each rule has keywords.** A rule's pattern runs only on text that holds one of its keywords, so most of a repository
  is passed over at once.
- **Every stored secret of the organization,** its repositories' included, whatever their scope: a secret a run of one
  repository uses can be pasted into another.
- **In the forms a value is written in:** as it is, in hex (lower and upper case), URL-encoded (as a query and as a
  path), and in base64 (standard and URL-safe, at each of the three alignments a value can start at inside a longer
  encoded text). One index searches for every form of every secret at once: it knows each form by the 8 bytes of it that
  the fewest others share, and compares a form whole only where a text holds those, so it holds the forms and a few
  hundred bytes for each, about twenty times the values: 87 MiB at the bounds below, measured with random values, which
  share no forms.
- **At most 10,000 secrets, holding 4 MiB.** An organization with more secrets, or whose secrets hold more as Cobranch
  keeps them (sealed, a few dozen bytes more than each value), fails its checks at once, saying so, before the worker
  opens any: their forms would hold too much of the worker's memory, and a check that searched for only some of them
  couldn't vouch for the rest. One query reads the count and the size with the values, and no value when they pass the
  bounds. 4 MiB is two thousand certificates or keys of 2 KiB.
- **Short secrets aren't searched.** A value shorter than 8 bytes can't be told from ordinary text; the report counts
  how many weren't searched, so a person knows to look.
- **Values stay in the scan.** The worker opens the secrets into memory for the scan alone. A finding names the secret
  by its ID and its name, and the API never answers a value.

## Findings and decisions

**A check’s life: pending until the worker claims it, then done or failed; a done one is clean once every finding is
decided**

![A check’s life: pending until the worker claims it, then done or failed; a done one is clean once every finding is decided](publication-check/states.svg)

A check that found more than 1,000 findings records the first 1,000 and is never clean: fix those, then start another.

- **One finding per place.** A rule or a secret found at a file's path is one finding however many versions of the file
  hold it, with the commit that first brought it in, its line there and how many versions hold it. A commit's message or
  a tag's is a place of its own. So is each of a row's fields, with one exception: what each run of a job holds, in a
  field or in the log of a container, is one finding, which its oldest run stands for, counting the runs, since a value
  in a job's definition is in every run of it.
- **At most 1,000.** A check that finds more records the first 1,000 and says it was truncated. A truncated check is
  never clean: fix what it found and start another.
- **Fixed or dismissed.** Fixed says the secret is gone from what would be published, or rotated so it no longer works.
  Dismissed says it isn't a secret, or isn't one that matters. Either may be taken back. Each decision records who made
  it and when, and is audited.
- **A decision is a precondition.** It names the finding's version in `If-Match`, so two people deciding at once can't
  overwrite each other unseen.
- **Clean** is done, not truncated, and no finding open. A check that found nothing is clean the moment it finishes.
- **A fix isn't verified by the decision.** Fixed is a person's word; a new check is what proves it. A rewrite of the
  history to remove a file is a new history, and a new check reads it.

## The scan

**A scan: the worker claims the check, reads one snapshot, walks the history once, reads every row and log, and records
every finding in one transaction**

![A scan: the worker claims the check, reads one snapshot, walks the history once, reads every row and log, and records every finding in one transaction](publication-check/scan.svg)

The workspace links the snapshot’s packs, as a mirror’s sync does: no second copy of the repository, and a push during
the scan changes nothing it reads.

- **The mirror worker scans,** beside its mirrors' syncs, one check at a time: it already reads repositories' packs and
  opens secrets, and it starts no pod until something is due where the operator autoscales it.
- **Claimed under a lease,** of 35 minutes for a scan that may take 30. A worker that dies mid-scan leaves the check to
  another once its lease runs out, and one that lost its lease records nothing. The scan it lost counts as a failed
  attempt: a check that stops its worker each time, as one that runs it out of memory would, fails after its third
  rather than stop every worker in turn.
- **Retried, then failed.** A scan that fails inside Cobranch is due again a minute later, then two; the third failure
  fails the check, and the operator's logs say why. A failure that trying again can't mend, such as an installation
  without a secrets key or a commit too large to read, fails the check at once, saying so. Starting another check is the
  way on.
- **Results in one transaction.** The check's counts, its findings and its state are written together, so a report is
  never half there.
- **Every source of its scope, whichever server started it.** The worker reads all a check of the repository, or of the
  organization's own content, reads, and the check names the sources it read: one that a server from before a source was
  added started, which a rolling upgrade keeps running beside new workers, names fewer, and that server would clear it
  having read only those.
- **Its version, which the database knows.** A check records the version of what its worker reads, and
  `publication_reader_version()` holds the version the installation's migrations reached, counted up with every change
  to what a worker reads. A finish below it, by a worker from before that an upgrade keeps running, fails the check
  instead, saying so: no server, of either version, takes it for complete, nor does a public mirror. The migration that
  counts it up makes every check from before stale, so no server from before clears one during the upgrade either.
- **Followed live.** Every change to a check or a finding notifies its organization's followers, as every Console page
  is: a person reading a check sees it finish, and sees others' decisions.

## Who asks for one

| Caller | How | What waits |
| --- | --- | --- |
| A mirror on a public remote | The mirrors service calls `Begin` when a public mirror is added, or a mirror turns public, having checked that its caller may publish the repository, in the transaction that writes the mirror; maintenance starts one for a public mirror that a server from before the checks added ([public mirrors](remote-mirrors.md#publishing-through-a-mirror)) | The mirror's syncs, while the repository's newest check isn't clean |
| A person | Start, in the API or the Console: to see where a repository stands before publishing it | Nothing |
| Making a repository or an organization public | Its Make public dialog shows the newest check of what it would publish, and starts one; the API refuses to publish unless that check clears it ([current, and the switch](#current-and-the-switch)) | The switch to public, until the newest check is clean and current |

- **One unfinished check per repository,** and per organization's own content. Starting one while another is unfinished
  answers that one, so a person and a mirror asking at once share a scan. Every check reads every source for that
  reason: a mirror's check is the repository's check, so a public mirror waits for a finding in an issue too, which a
  person decides as they would before making the repository public.
- **A check is of a moment.** It reads the history as it was; a push afterwards isn't in it. A caller that publishes as
  it lands, as a mirror does, waits for the check before its first push, and for any newer check someone starts: what is
  pushed after a clean one is published as it lands, as for a public repository.

## Current, and the switch

**A change to what a check read marks it stale as it commits, and only a clean and current check turns on Make public**

![A change to what a check read marks it stale as it commits, and only a clean and current check turns on Make public](publication-check/current.svg)

Reading whether a check is stale costs one row; content nobody checked has no row, so its writes cost nothing.

Making something public publishes at once all it holds, so it waits for more than a clean check: one that is
**current**, which the API calls `cleared`.

| A check clears the switch when it is | Because |
| --- | --- |
| Clean | Done, not truncated, every finding fixed or dismissed |
| Complete | It names every source of its scope, and the worker that scanned it read all of them: one that a server from before a source was added started, a maintenance run from before checks read every source, or a worker from before checks read what they read now, read only part |
| Timed | It records `scanned_at`; one from before checks recorded it can't say what it read as of when |
| Not stale | Nothing it read changed after its scan began |

- **Staleness is kept as changes commit.** A constraint trigger on each table a check reads, deferred to the end of the
  transaction and fired only by the columns a check reads, records in `publication_changes` when the scope's content
  last changed: one row per repository and per organization's own content, and only once something of it was checked, so
  content nobody checks costs nothing. An artifact counts only while it is marked public, or as it is marked public or
  no longer: its owners' drafts change nothing a visitor reads. An archived branch counts by its name, as it is
  archived, restored or deleted for good; a live branch's name is its ref's. A check is stale when that time is after
  its `scanned_at`; reading it costs one row.
- **A deletion counts, and so does a stored secret.** A row deleted is a change to what a check read, as an update is;
  one deleted with what it belongs to (a run's steps, an environment's objects, an issue's activity, a chat's messages)
  is counted by that, and a deleted repository's checks go with it. A stored secret added, deleted or given another
  value marks every check of its organization: a check searches for every stored secret's value, so one stored after a
  scan may already sit in what the scan read.
- **Followed live.** A row of `publication_changes` notifies its organization's followers, as a check's own rows do: a
  report and a Make public dialog that show a check learn at once that it went stale, though nothing of the check itself
  changed. Both follow the list of checks too, so a check started elsewhere shows at once.
- **The Make public dialog says where it stands.** Its banner is the newest check of what it would publish, and its
  action stays off until that check clears it: none yet (Start check), running, failed (Check again), findings to decide
  or too many (Open report, the report on Settings · Publication), changed since (Check again), or clean.
- **The API decides, not the dialog.** Turning an organization or a repository public asks for the newest check of what
  it would publish as it turns, and refuses with `409` (`visibility.check_required`) while that check doesn't clear it,
  whatever the dialog showed ([ENG-339](https://linear.app/arikkfir/issue/ENG-339)'s switches, through the port
  `orgs.Checks`; without one, nothing turns public). One already public isn't asked again, and turning private never is:
  the check gates the turn, not each change after it.
- **A run's logs are kept before its steps.** A log lands in the object store, which no trigger sees; keeping the run's
  steps after it marks the change, so a check that began before goes stale and one that begins after finds the log.

## Preview as a visitor

**A preview: the person’s own permission lets them in, then their read runs as a visitor’s, with one scope read as
public**

![A preview: the person’s own permission lets them in, then their read runs as a visitor’s, with one scope read as public](publication-check/preview.svg)

The database’s half is built in pull request 8, and the header and the Console’s tab in pull request 9. The scope read
as public is the transaction’s alone: a visitor’s request without the header, or anyone else’s, reads it private.

Someone who may publish sees the organization or the repository as a visitor will once it is public, before anyone else
can: the same pages, served by the same path a visitor's request takes, with one scope read as public for their requests
alone. Built in two pull requests: in pull request 8 the database reads a previewed scope as public, with migration
`00100_public_preview.sql`, and in pull request 9 the API's header and the Console's tab ask for it.

- **Who.** Whoever may turn it public, where it can turn public: `org.manage` for an organization, and `repo.manage` for
  a repository in a public organization, on an installation that allows public access, as `orgs.Service.Preview` and
  `repos.Service.Preview` decide before anything reads as public. Anyone else asking for a preview gets `403`
  (`preview.forbidden`), or `404` in an organization they can't see, and nothing reads as public. The database holds the
  same line on its own: a previewed organization being deleted, or on an installation that forbids public access, and a
  previewed repository of a private organization, read as they are.
- **One scope.** A preview reads as public the organization, or one repository of a public organization, and what
  turning it public would publish with it, nothing else: the organization's other private repositories stay hidden, and
  what is public already shows as it does. An organization's preview reads its repositories on which Anonymous holds
  Public reader already, which turn public with it; through Cobranch's API there are none, since turning an organization
  private takes every role Anonymous holds on its repositories.
- **The visitor's own path.** The request runs as a visitor's (`auth.Previewing`, which is `auth.AsVisitor` with the
  scope), through the same marks (`x-visitor`, `@visitor`), the same role `cobranch_public` and its policies, and the
  same rule that a commit no live ref reaches answers `404`. The scope the transaction reads as public is the only
  difference: the store pins it with `pin_preview` beside `pin_visitor`, and every visitor policy that admits what is
  public admits what `previewed_organization()` and `previewed_repositories()` name too. The API's reads of files and
  history ask the Git server's internal call for the same preview, by the scope's IDs beside the person's token: the Git
  server checks who may preview as the API does, then serves them as a visitor's, held to what live refs reach. The
  preview then shows what the server will serve, not what the Console guesses, and a page that would leak once public
  leaks in the preview first.
- **The grants Make public writes.** `anonymous_grants()` lists Anonymous's grants with those turning the scope public
  would write: Visitor at the organization, or Public reader on the repository, the only roles Anonymous may hold there
  (constraint `grants_anonymous`). The authorizer's reads of what is public and the policy on `roles` read it, so a
  preview and a publication can't hold different permissions. A request that reads as a visitor holds nothing of its
  own, whoever makes it, so the person previewing holds what a visitor would, not what they hold themselves.
- **Read-only.** A preview is a visitor's: it reaches what visitors may read, and nothing else. Any other operation that
  asks for one, a write or a read only members make, answers `403` (`preview.read_only`; in GraphQL `FORBIDDEN` with
  that reason), whatever the person may do as themselves, and the pin's role may only `SELECT` whatever the code does.
  What takes no credential at all, such as the version, runs as it would.
- **Never shared.** Every answer is `Cache-Control: private, no-cache` already; a preview's also says
  `Vary: Cobranch-Preview`, so neither the browser nor a proxy answers a member's page with it.
- **The Console.** Preview as a visitor, in the Make public dialog and on Settings · Publication where the installation
  allows public access, opens the scope's page in a new tab: the signed-out shell a visitor sees, under a banner that
  says nothing there is public yet, with Exit preview. The tab keeps its scope for itself, from the `?preview` of the
  page it opened on, reads as signed out, and asks every read for the preview; a page outside the scope, or Exit
  preview, leaves it, and the tab reads as the person again. Pages follow live as a visitor's do. An organization's
  preview shows only the repositories that would turn public with it, none through Cobranch's API. In Figma: Repository
  · Preview and Organization · Preview, light and dark, and Preview as a visitor in every Make public dialog and on
  every Settings · Publication.
- **Not over Git, and not a check.** A clone isn't previewed: Git serves what the Files and History pages show, under
  the same rule for commits. Nor are the addresses the browser fetches by itself, a file's raw contents in an image or a
  download, which carry no header: they answer the person as themselves, for what the previewed page already showed. A
  preview shows what a visitor would read and changes nothing the gate asks: the switch still waits for a clean and
  current check.

## Permissions and API

Every operation on a repository's checks takes `repo.manage`, the permission that publishing a repository takes, and on
an organization's own, `org.manage`: a report says where secrets sit, so it is for those who may publish it alone. An
organization the caller can't see answers `404`, as everywhere.

| Operation | Route | Answers |
| --- | --- | --- |
| Start | `POST /v1/orgs/{org}/repos/{repo}/publication-checks` | `202` with the check and its `Location`; the unfinished one if there is one |
| List | `GET …/publication-checks` | A page of the repository's checks, newest first, with `Link: rel="next"`; `waitSeconds` waits for a change |
| Read | `GET …/publication-checks/{id}` | The check and its findings, with `stale` and `cleared`, its `ETag` changed by the scan's end, each decision and what it read changing; `waitSeconds` waits for a change |
| Decide | `PATCH …/publication-checks/{id}/findings/{finding}` | `application/merge-patch+json`, `{"decision": "fixed"}`, `"dismissed"` or `null` to take it back; `If-Match` required |

An organization's own checks are the same routes under `/v1/orgs/{org}/publication-checks`.

A preview is no route of its own: header `Cobranch-Preview: {org}` or `{org}/{repo}` on any read a visitor may make, in
REST and GraphQL alike, asks for the scope it names to read as public. A scope of neither shape answers `400`
(`preview.invalid`; in GraphQL `BAD_USER_INPUT`), and CORS lets the Console send the header across origins.

GraphQL has the same: `repository.publicationChecks` and `organization.publicationChecks`, a page newest first, and
`repository.publicationCheck` and `organization.publicationCheck`, each check with its `findings`, `stale` and
`cleared`; `startPublicationCheck`; and `decidePublicationFinding`, whose `input.decision` is `FIXED`, `DISMISSED` or
`null`, with `expectedVersion` to refuse a decision made meanwhile; both mutations take an organization's checks without
`repositoryID`. No subscription: a page follows a check with REST's `waitSeconds`, as every Console page does.

## Data model

| Table | What it holds |
| --- | --- |
| `publication_checks` | `id`, `org_id`, `repo_id`, `state` (`pending`, `scanning`, `done`, `failed`) and its `reason`, `sources`, the `refs` it scanned at, `scanned_at`, the counts of files read and skipped, commits, tags, of each kind of row read and of logs skipped, and secrets searched and too short to, `truncated`, `reader_version` (the version of what its worker reads, counted up with every change to it, as `publication_reader_version()` is; a finish below that fails), `due_at`, `lease_until`, `attempts`, `created_by`, `created_at`, `started_at`, `finished_at`, `version`; `repo_id` empty for an organization's own check; at most one unfinished per repository, and per organization's own content; policy `organization`, trigger `audit()` on creation and deletion |
| `publication_findings` | `id`, `org_id`, `check_id`, `kind` (`pattern`, `secret`), its `rule` or its `secret_id` and `secret_name`, `object_kind` (`file`, `commit`, `tag`, `ref`, or a row's: `organization`, `repository`, `branch`, `annotation`, `run`, `log`, `issue`, `label`, `comment`, `review`, `delivery`, `environment`, `artifact`), `object_sha` for an object of the history or what a ref points at, or `object_id` for a row, never both, `object_number` (a run's, an issue's, a delivery's or an artifact's version's), `field`, `commit_sha`, `path`, `line`, `occurrence_count`, `decision` (`fixed`, `dismissed`), `decided_by`, `decided_at`, `version`; policy `organization`, trigger `audit()` on each decision |
| `publication_changes` | `org_id`, `repo_id` (empty for the organization's own content), `changed_at`: when what a check of that scope reads last changed, kept by constraint triggers and notifying as it changes; one row per scope; policy `organization`, closed to visitors; Cobranch's bookkeeping, not audited |

Migrations `00088_publication_checks.sql`, `00097_publication_rows.sql`, `00098_publication_gate.sql`,
`00099_publication_artifacts_and_names.sql` and, for the preview, `00100_public_preview.sql`, which adds no table:
functions `pin_preview`, `previewed_organization()`, `previewed_repositories()` and `anonymous_grants()`, and the
visitor policies that read them. A check goes with its repository, and its findings with the check. A deleted secret
leaves its findings, without the link, and a deleted row its: `object_id` is no reference, so a finding outlives the
comment someone deleted to fix it.

## Security and failure modes

| What goes wrong | What happens |
| --- | --- |
| A secret sits in an old commit | The scan reads every version the refs reach: it is found, at the commit that brought it in |
| A secret is printed transformed, or was never stored in Cobranch | A pattern may find it; one no rule knows is the residual risk a person's reading covers |
| A stored secret is shorter than 8 bytes | It isn't searched, and the report counts it |
| The worker dies mid-scan | Its lease runs out and another worker claims the check, counting the scan it lost as a failed attempt; the third fails the check |
| The scan keeps failing | The third attempt fails the check, with its reason |
| Someone without `repo.manage` reads a check | `403` in an organization they see, `404` in one they don't |
| A report leaks a secret | It can't: a finding holds the place and the secret's name, never the value |
| The installation has no secrets key but the organization has secrets | The check fails at once, saying so: it can't search for values it can't open, and trying again won't help |
| A commit or a tag is larger than 16 MiB | The check fails at once, naming it: the worker reads no message whole that it can't hold, and a check can't vouch for what it didn't read |
| The organization has more than 10,000 secrets, or they hold more than 4 MiB | The check fails at once, saying how many there are and how much they hold, before any is opened: their forms would take too much of the worker's memory |
| A tag names a tree or a blob that no commit holds | The scan reads its files too, by `<ref>:<path>`, or by the ref for a blob |
| Adding a public mirror, or turning one public, fails | No check starts: the mirror's write and the check's start are one transaction, so a refused write holds none of the repository's other public mirrors, and a check that can't start writes no mirror |
| A server from before the checks adds a public mirror while they roll out | The mirror waits, and the next maintenance run, within the hour, starts a check of its repository: one never checked, or whose newest check finished before the mirror was added. It locks the repository as every start does, so a check someone starts meanwhile is made before or after it, and it starts none where one did |
| A secret sits in a log, an issue's old title or a deleted branch's chat | A log is read from the object store, an issue's activity holds its old titles, and a deleted branch's chat goes with the branch: each is read while a visitor could read it |
| A comment changes while the scan reads | It may or may not be in the check: the check is of `scanned_at`, and a newer check reads the change |
| A run's log is larger than 16 MiB | It is skipped and counted, as a large file is: the report says how many |
| What a check read changes after its scan began | The check goes stale as the change commits: making something public waits for a newer check, and the dialog says so at once |
| A secret is stored after a scan, or given another value | Every check of the organization goes stale: the scan never searched for that value |
| A change commits as the switch turns it public | It is published as a change just after the turn would be: the check vouches for what was there as it turned, and a public repository publishes each change as it lands |
| A change commits in the instant between its trigger and its commit, as a scan begins | The trigger times the change a moment before it is seen: a scan that began in between may miss it and stay current. The window is the trigger's own run at commit, far shorter than any scan's first read; a newer check reads the change |
| A run's log lands while a scan reads | A run's logs are kept before its steps, and keeping its steps marks the change: a check that began before goes stale, and one that begins after finds the log |
| A server from before the gate made a check, or maintenance one of the history alone | The check names fewer sources than its scope's: it isn't complete, so it doesn't clear making anything public, and the dialog asks for a newer one |
| A public mirror's repository changes after a clean check | The mirror keeps syncing, publishing each push as it lands as a public repository would: it waits for a clean check, not a current one (D11) |
| A worker from before a change to what checks read finishes a check, as an upgrade rolls out | The database fails the check as it finishes, below the version it knows: no server of either version clears it and no public mirror publishes on it; Check again once the upgrade is done |
| A server from before a change to what checks read starts a check, or reads one, as an upgrade rolls out | A current worker reads every source of the scope, whatever the check names, so the check vouches for all of it; every check from before went stale as the upgrade migrated, so the old server clears none of them |
| A source is added to what a check reads | Every check from before names fewer sources: it no longer clears making something public (D13), though a public mirror's clean check still holds; Check again reads them all |
| Two people decide one finding at once | The second gets `412` and reads it again |
| A finding is dismissed by mistake | It can be opened again; the audit trail says who dismissed it |
| Someone who may not publish asks for a preview | `403`, or `404` in an organization they can't see; nothing reads as public |
| A preview's answer is cached and shown to a member, or a member's to the preview | It can't be: every answer is `private, no-cache`, and a preview's varies by `Cobranch-Preview` |
| A preview tries to write, or to read what only members read | `403` (`preview.read_only`): the API refuses any operation visitors don't reach, and the pin's role may only `SELECT` |
| A preview reads a commit no live ref reaches, such as an archived branch's head | `404`, as for a visitor: the Git server serves a preview's reads as a visitor's |
| A previewing tab opens a page outside its scope | It leaves the preview: the tab forgets the scope and reads as the person again |
| A preview's work would join a member's transaction, or a visitor's | The store refuses it: a transaction runs one scope, and a preview's is no other's |
| A preview names a scope that can't turn public | It reads as a visitor reads: the database admits a previewed organization only while it isn't being deleted and the installation allows public access, and a previewed repository only in a public organization |

## Decisions

| # | Proposal | Why | Rejected | Decision |
| --- | --- | --- | --- | --- |
| D1 | The mirror worker scans | It already reads packs and opens secrets, and scales to zero; the scan needs nothing more | A workload of its own: one more Deployment for an occasional job. The Git server: it faces clients | Agreed |
| D2 | The git CLI, over a workspace of the snapshot's packs | The same Git the server and the mirrors run; streams any history at constant memory | A Go Git library: another implementation of packs to trust, slower over large histories | Agreed |
| D3 | A scanner in Cobranch's own code | The stored values are searched only inside Cobranch, and its own tokens' checksums are its own; no dependency or binary to ship | gitleaks or trufflehog: neither can search for values only Cobranch holds without being handed them, and each ships thousands of rules to keep | Agreed |
| D4 | Findings in a table of their own | Each decision is a row's change: versioned, audited, followed live | A JSON column on the check: a decision would rewrite the report and its audit trail with it | Agreed |
| D5 | The whole history every time | A check is of a moment and must be complete; histories scan in minutes | An incremental scan from the last check: a rewritten history, or a new secret, would need the whole scan anyway | Agreed, revisited if scans grow long |
| D6 | One finding per place | A secret kept in a file for a year is one decision, not hundreds | One per occurrence: unreadable reports and 1,000 reached at once | Agreed |
| D7 | `repo.manage` for every operation | A report maps where secrets sit; publishing takes it | `repo.read` to read reports: a reader would learn where to look | Agreed |
| D8 | Every check reads every source, a mirror's too | One unfinished check per repository, which a mirror and a person share; a mirror's check then also vouches for making the repository public | A mirror's check of the history alone: two checks of one repository, each clean of a different thing, and a person who reads one taking it for the other | Built, [ENG-344](https://linear.app/arikkfir/issue/ENG-344) |
| D9 | A job's runs are one finding | A value in a job's definition is in every run of it: one decision, not one per run | One per run: a report of a hundred runs, each the same | Built |
| D10 | A finding names its row by ID, number and field, never by a reference | A finding outlives the row someone deleted to fix it, and its trail says where it was | A foreign key: deleting the comment would delete the finding and its decision | Built |
| D11 | Making something public waits for a current check; a public mirror for a clean one | Making something public publishes at once all it holds, so it needs a check of what is there now; a mirror publishes each push as it lands, as a public repository does, so what changes after its clean check is published as it would be anyway | A current check for mirrors too: every comment would pause every public mirror until a newer check | Built |
| D12 | Staleness kept by deferred triggers, a row per scope | Reading it costs a row; a change is timed as it commits, so a transaction open across a scan's start still makes the check stale; deleted rows count too | Comparing each source's last change at read: most rows keep no time of change, a deletion leaves none, and each read would query every source | Built |
| D13 | A check clears only if it names every source of its scope | A check that read part of what would be published can't vouch for the rest, whatever it found | Clearing any clean check: a check of the history alone, from before every source, would publish issues and logs nobody read | Built |
| D14 | A preview runs the visitor's own path, with its scope read as public for that request | It then shows what the server will serve, through the same marks, role and policies, so a leak shows in the preview before it is public | The Console hiding what a visitor wouldn't see: it would preview the Console's guess, not the server's answer. Turning it public, unlisted, for a moment: that publishes it. A role of its own: a second set of policies to keep equal to the visitor's | Built, pull requests 8 and 9 |
| D15 | The scope in a request header, `Cobranch-Preview` | REST and GraphQL both carry it, and the Console's links stay the pages' own | A path prefix: every route twice, and GraphQL has no path. A cookie: every tab of the browser would preview, and Git would receive it too | Built, pull request 9 |

## Slices

**Built in nine pull requests: the check, the mirrors that wait for it, every source, the switch that waits for it too,
then the preview**

![Built in nine pull requests: the check, the mirrors that wait for it, every source, the switch that waits for it too, then the preview](publication-check/slices.svg)

Pull requests 1 to 4 are slice 5 of remote mirrors, [ENG-331](https://linear.app/arikkfir/issue/ENG-331); 5 to 9 are
[ENG-344](https://linear.app/arikkfir/issue/ENG-344)’s, for public access, which reuses the check and adds what making
something public needs.

| Pull request | Done when |
| --- | --- |
| 1 · The check | A person starts a check through the REST API, then GraphQL in a pull request after it; a planted key, token and stored secret, in a file, an old commit and a tag, are each found once; decisions take `If-Match`; nothing publishes |
| 2 · Public mirrors wait | A mirror on a public remote syncs only while its repository's newest check is clean; adding one takes `repo.manage` |
| 3 · The Console | The report and its decisions, and the mirror's wait, match their Figma screens, light and dark, and follow live |
| 4 · Turned public on GitHub | A GitHub remote turned public pauses its mirror before the next push and is set back to private |
| 5 · Every source ([ENG-344](https://linear.app/arikkfir/issue/ENG-344)) | A secret planted in a commit, a log and an issue, plain and in base64, is found in each; a value in a job's definition is one finding for all its runs; the report names the row and its field, never the value |
| 6 · Current, and the gate | An organization's own content is checked; a change to what a check read makes it stale at once; the Make public dialog shows the newest check and enables its action only while that check is clean and current, and the API refuses to make something public that its newest check doesn't clear; Settings · Publication of an organization; each matches its Figma screen, light and dark |
| 7 · Artifacts and names | Artifacts marked public are read, with every version, and so are refs' names and archived branches' names |
| 8 · Preview in the database | A transaction that previews a scope reads it, and only it, as a visitor will once it is public, with the permissions turning it public would grant, and writes nothing; who may preview is decided |
| 9 · Preview | A person who may publish sees the organization or the repository as a visitor would, before it is public, through the visitor's own path; anyone else is refused; the Console's preview matches its Figma screen, light and dark |

## Open questions

| # | Question | Recommendation |
| --- | --- | --- |
| Q1 | Scan each push to a public repository or mirror before it lands? | A push to a public repository is, before it lands: [push scanning](push-scanning.md). A private repository with a public mirror is that design's question 2 |
| Q2 | Let an organization add rules of its own, or allow paths? | Not yet: dismissing a finding covers a false one, and its trail says why |
| Q3 | Scan incrementally from the last clean check? | Only if whole scans grow long; D5 |
| Q4 | Preview a repository before its organization is public, both read as public? | No: a repository can't turn public before its organization, so its preview is offered where its Make public is |

Cobranch is a Kfirs project, created by Arik Kfir.

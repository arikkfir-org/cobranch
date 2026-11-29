# The Cobranch publication check

> **Snapshot.** This design lives in its [publication check page](https://claude.ai/artifact/3j4gFyoshQhkDuNa5RwQBP),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-28, and synced
> again once Cobranch's shape settles.

**Status**: Being built 2026-11-28 · Gates [public mirrors](remote-mirrors.md#publishing-through-a-mirror) · Searches
[stored secrets](jobs.md#secrets) · Reused by [public
access](https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9#publishing)

Before something private is published, Cobranch scans everything that would become public for what looks like a secret:
well-known credential patterns, and the exact values of the organization’s own stored secrets, which only Cobranch can
search for because it holds their key. A person fixes or dismisses each finding, and only a clean check lets the
publication go ahead.

## Scope

How Cobranch checks what something private would publish before it is published: a repository's whole Git history first,
through a mirror on a public remote, and later everything the [public access
plan](https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9#publishing) makes public. The check is a product feature of its
own, in a package of its own, which the mirrors service calls today and making a repository public will call unchanged.

**Before something private is published, a check scans it, people decide each finding, and only a clean check lets it
through**

![Before something private is published, a check scans it, people decide each finding, and only a clean check lets it through](publication-check/overview.svg)

Clean means done, complete and with no open finding: a scan that found nothing is clean at once.

- **What would become public is scanned whole.** Every file version every ref reaches, every commit message and every
  annotated tag: a secret deleted ten commits ago is still published by a push of the history ([what a check
  reads](#what-a-check-reads)).
- **Two kinds of search.** Patterns for well-known credentials, Cobranch's own tokens among them; and the exact values
  of the organization's stored secrets, in the forms they are written in, which only Cobranch can search for because it
  holds their key ([what it looks for](#what-it-looks-for)).
- **A person decides every finding.** Fixed or dismissed, by someone who may publish the repository, and audited.
  Nothing is decided for them ([findings and decisions](#findings-and-decisions)).
- **Only a clean check lets it through.** Done, complete, and with no open finding. A caller that waits for the check
  waits for that ([who asks for one](#who-asks-for-one)).
- **Out of scope:** scanning each push before it lands, rules a person writes, and the sources other than Git; each is
  an [open question](#open-questions).

## What a check reads

A check names its sources, and reads only those, at one snapshot of the repository taken when the scan starts.

| Source | What it reads | Status |
| --- | --- | --- |
| `git` | Every file version the repository's refs reach, each blob once, with the oldest commit that brought it in and its path there, or, for a tree or a blob a tag names that no commit holds, the name Git gives it (`refs/tags/v1:config.yml`); every commit's message; every annotated tag's message, by its ref, and the message of each tag one names in turn | Built |
| Archived logs, runs and annotations | What the public access plan publishes of jobs | Later, with that plan |
| Issues, comments, chats and reviews | The same, for conversation | Later |
| Artifacts marked public, deliveries' messages and environment URLs | The same | Later |

- **One snapshot.** The scan reads the refs and packs as they were when it was claimed, as a mirror's sync does: a push
  during the scan changes nothing it reads, and the report records every ref and its commit.
- **Each blob once.** A file that stays the same over a thousand commits is read once; the finding counts how many
  versions of the file hold it.
- **Skipped, and counted.** A binary file (a NUL byte in its first 8,000) and a file over 16 MiB are skipped; the report
  says how many. A submodule pins another repository's commit and holds no file to read. A commit or an annotated tag
  over 16 MiB isn't skipped: no message is that large but one that hides something, so the check fails, naming it.
- **A repository's check alone, for now.** `repo_id` is empty for a check of an organization's own content, which no
  source reads yet.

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
  encoded text). One index searches for every form of every secret at once: it knows each form by the 8 bytes of it
  that the fewest others share, and compares a form whole only where a text holds those, so it holds the forms and a few
  hundred bytes for each, about twenty times the values: 87 MiB at the bounds below, measured with random values, which
  share no forms.
- **At most 10,000 secrets, holding 4 MiB.** An organization with more secrets, or whose secrets hold more as Cobranch
  keeps them (sealed, a few dozen bytes more than each value), fails its checks at once, saying so, before the worker
  opens any: their forms would hold too much of the worker's memory, and a check that searched for only some of them
  couldn't vouch for the rest. One query reads the count and the size with the values, and no value when they pass
  the bounds. 4 MiB is two thousand certificates or keys of 2 KiB.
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
  a tag's is a place of its own.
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

**A scan: the worker claims the check, reads one snapshot, walks the history once and records every finding in one
transaction**

![A scan: the worker claims the check, reads one snapshot, walks the history once and records every finding in one transaction](publication-check/scan.svg)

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
  without a secrets key or a commit too large to read, fails the check at once, saying so. Starting another check is
  the way on.
- **Results in one transaction.** The check's counts, its findings and its state are written together, so a report is
  never half there.
- **Followed live.** Every change to a check or a finding notifies its organization's followers, as every Console page
  is: a person reading a check sees it finish, and sees others' decisions.

## Who asks for one

| Caller | How | What waits |
| --- | --- | --- |
| A mirror on a public remote | The mirrors service calls `Begin` when a public mirror is added, or a mirror turns public, having checked that its caller may publish the repository, in the transaction that writes the mirror; maintenance starts one for a public mirror that a server from before the checks added ([public mirrors](remote-mirrors.md#publishing-through-a-mirror)) | The mirror's syncs, while the repository's newest check isn't clean |
| A person | Start, in the API or the Console: to see where a repository stands before publishing it | Nothing |
| Making a repository public | The public access plan calls the same service, with more sources | The switch to public |

- **One unfinished check per repository.** Starting one while another is unfinished answers that one, so a person and a
  mirror asking at once share a scan.
- **A check is of a moment.** It reads the history as it was; a push afterwards isn't in it. A caller that publishes as
  it lands, as a mirror does, waits for the check before its first push, and for any newer check someone starts: what is
  pushed after a clean one is published as it lands, as for a public repository.

## Permissions and API

Every operation takes `repo.manage`, the permission that publishing a repository takes: a report says where secrets sit
in a history, so it is for those who may publish it alone. An organization the caller can't see answers `404`, as
everywhere.

| Operation | Route | Answers |
| --- | --- | --- |
| Start | `POST /v1/orgs/{org}/repos/{repo}/publication-checks` | `202` with the check and its `Location`; the unfinished one if there is one |
| List | `GET …/publication-checks` | A page of the repository's checks, newest first, with `Link: rel="next"` |
| Read | `GET …/publication-checks/{id}` | The check and its findings, its `ETag` changed by the scan's end and each decision; `waitSeconds` waits for a change |
| Decide | `PATCH …/publication-checks/{id}/findings/{finding}` | `application/merge-patch+json`, `{"decision": "fixed"}`, `"dismissed"` or `null` to take it back; `If-Match` required |

GraphQL has the same: `repository.publicationChecks`, a page newest first, and `repository.publicationCheck`, each check
with its `findings`; `startPublicationCheck`; and `decidePublicationFinding`, whose `input.decision` is `FIXED`,
`DISMISSED` or `null`, with `expectedVersion` to refuse a decision made meanwhile. No subscription: a page follows a
check with REST's `waitSeconds`, as every Console page does.

## Data model

| Table | What it holds |
| --- | --- |
| `publication_checks` | `id`, `org_id`, `repo_id`, `state` (`pending`, `scanning`, `done`, `failed`) and its `reason`, `sources`, the `refs` it scanned at, the counts of files read and skipped, commits, tags, and secrets searched and too short to, `truncated`, `due_at`, `lease_until`, `attempts`, `created_by`, `created_at`, `started_at`, `finished_at`, `version`; at most one unfinished per repository; policy `organization`, trigger `audit()` on creation and deletion |
| `publication_findings` | `id`, `org_id`, `check_id`, `kind` (`pattern`, `secret`), its `rule` or its `secret_id` and `secret_name`, `object_kind` (`file`, `commit`, `tag`), `object_sha`, `commit_sha`, `path`, `line`, `occurrence_count`, `decision` (`fixed`, `dismissed`), `decided_by`, `decided_at`, `version`; policy `organization`, trigger `audit()` on each decision |

Migration `00088_publication_checks.sql`. A check goes with its repository, and its findings with the check. A deleted
secret leaves its findings, without the link.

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
| Two people decide one finding at once | The second gets `412` and reads it again |
| A finding is dismissed by mistake | It can be opened again; the audit trail says who dismissed it |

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

## Slices

**Built in four pull requests: the check first, then the mirrors that wait for it**

![Built in four pull requests: the check first, then the mirrors that wait for it](publication-check/slices.svg)

Slice 5 of remote mirrors, [ENG-331](https://linear.app/arikkfir/issue/ENG-331); the public access plan reuses the check
unchanged.

| Pull request | Done when |
| --- | --- |
| 1 · The check | A person starts a check through the REST API, then GraphQL in a pull request after it; a planted key, token and stored secret, in a file, an old commit and a tag, are each found once; decisions take `If-Match`; nothing publishes |
| 2 · Public mirrors wait | A mirror on a public remote syncs only while its repository's newest check is clean; adding one takes `repo.manage` |
| 3 · The Console | The report and its decisions, and the mirror's wait, match their Figma screens, light and dark, and follow live |
| 4 · Turned public on GitHub | A GitHub remote turned public pauses its mirror before the next push and is set back to private |

## Open questions

| # | Question | Recommendation |
| --- | --- | --- |
| Q1 | Scan each push to a public repository or mirror before it lands? | A follow-up, as the public access plan says: the Git server's push path would scan what the push adds |
| Q2 | Let an organization add rules of its own, or allow paths? | Not yet: dismissing a finding covers a false one, and its trail says why |
| Q3 | Scan incrementally from the last clean check? | Only if whole scans grow long; D5 |

Cobranch is a Kfirs project, created by Arik Kfir.

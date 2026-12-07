# Cobranch push scanning

> **Snapshot.** This design lives in its [push scanning page](https://claude.ai/artifact/9jJDQLSMi4GSE7Pm6KCpEg), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-06, and synced again
> once Cobranch's shape settles.

**Status**: Proposed 2026-12-06 · slices 1 and 3 built · Reuses the [publication check](publication-check.md)’s scanner ·
Follows [public access](public-access.md) · [ENG-338](https://linear.app/arikkfir/issue/ENG-338) · three slices

Once a repository is public, whatever is written to it is public the moment it lands. The publication check reads only
what exists when a repository turns public. This design puts the same search in the path of every push to a public
repository, which is refused before it lands when it would publish a secret, and on every run log as it is archived,
where a finding is shown to the people who manage the repository.

## The push path

**A push to a public repository is scanned before it lands, and refused when it would publish a secret**

![A push to a public repository is scanned before it lands, and refused when it would publish a secret](push-scanning/overview.svg)

Public is the repository’s own visibility: it is scanned even before the installation lets visitors in (D9).

- **In the Git server, before the push is recorded.** The server's `pre-receive` hook already holds a push's objects in
  quarantine while it checks refs and limits. The scan runs there, after those checks and before the pack is stored, so
  a refused push leaves nothing behind.
- **The publication check's scanner, unchanged.** The same [rules and stored-secret
  search](publication-check.md#what-it-looks-for): credential patterns, and the values of every stored secret of the
  organization in the forms they are written in.
- **Only public repositories, whether or not visitors are let in yet.** A repository is scanned while it is public, even
  on an installation that doesn't allow public access yet: a push made then would otherwise be published unscanned the
  moment access is allowed. A private repository's pushes are not scanned: its whole content is checked when it turns
  public, as today.
- **One finding refuses the whole push,** as one refused ref does today.
- **It fails closed.** A scan that can't finish (the organization's secrets can't be opened, a commit is too large to
  read, git fails) refuses the push with a message that says so.

## What a push adds

**What a push adds: the objects no live ref reaches yet, and the names it writes**

![What a push adds: the objects no live ref reaches yet, and the names it writes](push-scanning/adds.svg)

A commit that deletes a secret does not unpublish it: the scan reads every new commit of the push, not only its tip.

- **New objects only.** `git rev-list --objects <new tips> --not --all` over the quarantine names what the push brings;
  the server reads those with one `git cat-file --batch`, as it reads the push's commits today.
- **Archived branches' code counts as new.** An archived branch is not a ref, and [code only it holds was never
  checked](public-access.md#decisions). A push that brings such objects back has them scanned, and so does the restore
  of an archived branch, which is refused with the same findings.
- **Merges add nothing to scan.** A merge made in the Console or the API joins what each side's push already brought,
  under a message Cobranch writes ("Merge branch 'feature'") from a branch name scanned when the branch was created.
- **The same limits as the check:** binary files and files over 16 MiB are skipped; a commit or tag message over 16 MiB
  refuses the push.

## Refused, allowed, pushed again

**A refused push, an allowance, and the push again**

![A refused push, an allowance, and the push again](push-scanning/refused.svg)

An allowance names one rule or stored secret in one object. The same token pasted into another file is a new finding.

What the client sees:

```
remote: Cobranch refused this push: the repository is public, and the push would publish what looks like 2 secrets:
remote:   github-token in config/deploy.yml, line 14, of commit a1b2c3d4e5f6
remote:   the value of secret DEPLOY_KEY in scripts/release.sh, line 3, of commit 9f8e7d6c5b4a
remote: Rewrite the commits that hold them, since a later commit that deletes one still publishes it, or rename the branch or tag whose name holds one, then push again.
```

With slice 2, the message ends with the address of the repository's Publication page, where someone who manages it can
allow a finding that is no secret.

- **Where, never what.** A finding names its rule or stored secret, the path and line, and the commit that brought it
  in. The value is in no message, row or log, and neither is a branch or tag name that holds one: it is named by the
  commit or tag it points at.
- **At most 20 findings are listed,** with a count of the rest.
- **A refusal is kept,** from slice 2: who pushed, which refs, and its findings, in tables closed to visitors and read
  with `repo.manage`.
- **An allowance is one row:** this rule or stored secret, in this object, in this repository, by whom, when and why. It
  is written by a person who holds `repo.manage`, the permission that already decides the publication check's findings,
  and the `audit()` trigger records it.
- **No new permission.** `repo.bypass` keeps its one meaning: pushing past merge requirements.

## Run logs

**A run’s log is scanned as it is archived, and a finding is shown to the people who manage the repository**

![A run’s log is scanned as it is archived, and a finding is shown to the people who manage the repository](push-scanning/logs.svg)

A log is already written when it is scanned, so this reports and does not refuse. Whether a visitor reads the log
meanwhile is question 3.

- **In the controller, where logs are archived.** It already holds the secrets' key and masks the run's own secrets; the
  scan reads the masked log, so it finds credentials the run printed that Cobranch doesn't store, and stored secrets the
  run wasn't given.
- **Reported, not refused.** The finding appears on the repository's Settings · Publication page, and as a banner on the
  run's page for people who hold `repo.manage`. Cobranch sends no email; nothing new is added to notify.
- **Decided like a check's finding:** fixed or dismissed, with a reason, audited.
- **Kept in `log_findings`,** closed to visitors: one row for each rule or stored secret in one container's log of a
  run, with the line of its first match, never the value. A run's logs are searched once, when they are archived.
- **Read and decided in the API:** `GET /v1/orgs/{org}/repos/{repo}/log-findings`, newest first, or one run's with
  `?run=`, and `PATCH …/log-findings/{finding}` with `If-Match`; in GraphQL, `Repository.logFindings` and
  `decideLogFinding`. Fixed and dismissed take a reason of at most 1,000 characters; reopening takes none.

## Where it shows

| Place | What | Who |
| --- | --- | --- |
| The pusher's terminal | The refusal, with each finding's place | The pusher |
| Settings · Publication, new section "Since it turned public" | Refused pushes and log findings, newest first, each with Allow or Fixed / Dismiss | `repo.manage` |
| A run's page | A banner naming the finding in its log | `repo.manage` |
| REST and GraphQL | The same list and decisions, beside the publication check's | `repo.manage` |

The section and the banner are drawn in the [design system](design-system.md)'s Figma file first, from the Publication
page's existing finding rows: [Since it turned public](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=392-78601), [Mark a log finding
fixed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=392-79068), [Nothing found](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=393-80407) and [Run · Secrets found in its
logs](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=392-79535), each with its Dark mode beside it. Until slice 2, the section lists log findings only.

## Decisions

| # | Decision | Why | Rejected |
| --- | --- | --- | --- |
| D1 | Scan in the Git server's hook, synchronously | Only there can a push be refused before it lands | A worker after the push: the secret is public while it waits |
| D2 | Scan what the push adds, not the repository | A push's cost follows its size, not the repository's | A whole check per push |
| D3 | Reuse `publication.Scanner` and its rules | One list of rules, one set of limits, one meaning of "secret" | A second scanner, or a vendor's tool in the image |
| D4 | The Git server opens the organization's stored secrets | The values can be searched for only by a workload that holds the key; the chart gives the Git server the key the API server, controller and mirror worker already have | Patterns alone: a stored database password has no pattern |
| D5 | Allow in the Console, by a manager, per finding | The pusher is often an agent or an API key; letting a secret through is a person's decision with a reason | See question 1 |
| D6 | An allowance names an object and a rule | It lets through exactly what the person looked at | Allowing a whole push, or a rule for the repository |
| D7 | Fail closed | A scan that didn't run vouches for nothing | Accepting when the scan can't run |
| D8 | Logs are reported after the fact | A log exists before it can be scanned, and a visitor may already follow it live | Holding every log of a public repository until scanned |
| D9 | Public means the repository's own visibility | A push made while the installation's switch is off is published, unscanned, the moment it turns on | Scanning only while visitors are let in |
| D10 | The Git server builds the scanner for each push | 1,000 stored secrets build in about 4 ms ([measured](#measured-before-it-merges)) | A cache per organization: every organization's secrets' values held in memory, and a change to them to follow |
| D11 | No time bound of the scan's own | 100 MiB of new text scans in about 1 s; the push's size limit and the client's timeout bound it | A chart value, one more setting nobody tunes |

## Failure modes

| What | Then |
| --- | --- |
| The organization holds more secrets than a scan opens (10,000, or 4 MiB) | Pushes to its public repositories are refused, saying so, as its checks fail today |
| The organization stores secrets, and the Git server has no secrets key | Its public repositories' pushes are refused, saying so |
| A commit or tag message over 16 MiB | The push is refused, naming the object |
| git or the database fails during the scan | The push is refused with "Cobranch could not scan the push for secrets; nothing changed, so try again"; the error is logged |
| A push brings back a file version that only old history held, such as a revert of its deletion | It may be read as new and scanned again: a finding the publication check let through refuses the push until slice 2 allows it |
| A stored secret shorter than 8 bytes | Not searched, as in the check |
| A secret is stored after a push that held it | Not found by this design; the next publication check finds it |
| The Git server restarts mid-scan | The push fails as any interrupted push does; nothing was recorded |
| The log scan fails | The log is archived as today, and the failure is logged; the run is not failed |

## Measured before it merges

A push waits for its scan. Slice 1 measured what the scan adds, reading what a push adds from a repository the git CLI
wrote and searching it, on 4 vCPUs:

| Push | No stored secrets | 1,000 stored secrets |
| --- | --- | --- |
| One small file | 8 ms | 11 ms |
| 1,000 files of 2 KiB | 125 ms | 136 ms |
| 100 MiB of text in 100 files | 0.95 s | 1.3 s |

Building the scanner of 1,000 stored secrets takes about 4 ms and 3.6 MB per push, so the Git server builds it for each
push and keeps none (D10). A file is read whole, up to 16 MiB, one at a time.

## Slices

**Three slices, each live on its own**

![Three slices, each live on its own](push-scanning/slices.svg)

Between slices 1 and 2 a false finding has one way through: rewrite the commit. Slice 2 follows at once.

| # | Slice | Done when |
| --- | --- | --- |
| 1 | The Git server refuses a push that would publish a secret | A push to a public repository holding a known credential or a stored secret's value is refused with each place named; restoring an archived branch is held to the same; a private repository's pushes are untouched |
| 2 | A manager allows a refused finding | Refused pushes are kept with their findings; on Settings · Publication a person with `repo.manage` sees them and allows a finding with a reason, and the refusal's message links there; the push then lands; `audit_log` holds the allowance; REST and GraphQL offer the same |
| 3 | Run logs are scanned as they are archived | A run of a public repository that prints a credential leaves a finding on Settings · Publication and a banner on its page, decided as a check's finding is |

Slices 2 and 3 include their Figma frames. The snapshots of this page, the [publication check](publication-check.md) and
[public access](public-access.md) are synced into the repository with slice 1.

## Out of scope

- Issues, comments, reviews and chats written after a repository turns public.
  [ENG-338](https://linear.app/arikkfir/issue/ENG-338) asks for pushes and logs.
- Rules a person writes, and allowing by path.
- Email or any other notification outside the Console.
- Rate limits on visitors' Git traffic ([ENG-346](https://linear.app/arikkfir/issue/ENG-346)).

## Open questions

| # | Question | Recommendation |
| --- | --- | --- |
| 1 | How is a refused push let through? | In the Console, by a person with `repo.manage`, per finding (D5). The alternative is a push option, `git push -o cobranch.allow=<finding>`, honoured when the pusher holds the permission: no screen to build, but the pusher approves their own push |
| 2 | Is a private repository with a public mirror scanned too? | Yes: its pushes are published by the mirror's next sync, and the predicate is one more condition |
| 3 | Does a visitor read a log while its finding is open? | No: hide that log from visitors until the finding is decided. [ENG-338](https://linear.app/arikkfir/issue/ENG-338) asks only for the report, so this is an addition to say yes or no to |
| 4 | Are stored secrets' values searched in pushes, or patterns alone? | Values too (D4), as slice 1 built: the Git server holds the secrets' key for it |

Cobranch is a Kfirs project, created by Arik Kfir.

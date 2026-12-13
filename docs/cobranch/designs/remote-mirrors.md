# Cobranch remote mirrors

> **Snapshot.** This design lives in its [remote mirrors page](https://claude.ai/artifact/A9S5Jo6DbpDBUe7HByEkWo),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-28, and synced
> again once Cobranch's shape settles.

**Status**: Agreed 2026-11-28 · Pushes what [Git hosting](git-hosting.md#a-push) keeps · Credentials are
[secrets](jobs.md#secrets) · Public mirrors wait for the [publication check](publication-check.md)

A repository can keep exact copies of itself on other Git hosts, GitHub or any remote Git speaks to. Cobranch pushes
every change within seconds, deletions and force-moves included, checks the remote against itself on a schedule, and
undoes anything written there by someone else. Where a host adapter can, the remote is configured so that only Cobranch
may write to it at all.

## Scope

How a Cobranch repository keeps exact copies of itself on other Git hosts, such as GitHub, while Cobranch stays the only
place anyone changes it. A mirror is one-way: Cobranch pushes, the remote is read, and every write that doesn't come
from Cobranch is refused by the remote where its host can be told to, and undone by Cobranch where it can't. The plan is
agreed and being built slice by slice ([slices](#slices)); the screens are Figma's.

**One way only: people change the repository in Cobranch, and Cobranch alone writes its mirrors**

![One way only: people change the repository in Cobranch, and Cobranch alone writes its mirrors](remote-mirrors/overview.svg)

A mirror never writes back: pull mirrors and two-way sync are out of scope.

- **Cobranch is the source of truth.** People push, merge, tag and delete in Cobranch alone. A mirror holds what the
  repository holds, a few seconds later.
- **Exact parity, the whole repository.** Every branch and tag, created, moved, force-moved or deleted, with the same
  objects: the same SHAs and the same signatures ([what parity means](#what-parity-means)).
- **Read-only, held by the remote.** Where a host adapter can, Cobranch configures the remote so that it refuses every
  write but Cobranch's own, and checks that it still does. Where none can, Cobranch says so and repairs what others
  write ([read-only and access](#read-only-and-access)).
- **Any Git host, through Git itself.** A mirror is a URL and a credential, pushed to with plain Git over HTTPS or SSH.
  Host adapters, GitHub first, are optional: they add protection and access, never the sync
  ([hosts](#hosts-and-adapters)).
- **Out of scope:** pull mirrors (importing a repository kept elsewhere), and two-way sync. Both are out of scope
  ([settled questions](#settled-questions)).

## What parity means

| In the repository | On every mirror |
| --- | --- |
| Branches, `refs/heads/*`, `cobranch/` ones included | The same names at the same commits; a deleted branch is deleted |
| Tags, `refs/tags/*`, lightweight and annotated | The same names at the same objects; a moved tag is moved, a deleted one deleted |
| A force-moved branch or tag | Force-moved on the mirror too |
| Objects | Identical: commits, trees, blobs and tag objects keep their SHAs and signatures |
| `HEAD`, which always names `main` | `main` is the remote's default branch, set by a host adapter; plain Git cannot set it |
| Object format, SHA-1 or SHA-256 | Must match: a mirror whose remote uses the other format is refused when it is added |

- **Every ref the remote holds is Cobranch's,** except the namespaces the remote's host keeps for itself, which its
  adapter names: GitHub's `refs/pull/*`, for example. A plain Git remote reserves none, so a ref someone else created
  there is deleted.
- **Notes and other namespaces.** Cobranch keeps branches and tags only, and refuses `refs/notes/*` and every other
  namespace ([accepted pushes](git-hosting.md#which-pushes-are-accepted)). So a mirror holds none, and one found on the
  remote is drift. Should Cobranch ever keep notes, a mirror carries them with no change here: the mirrored set is
  whatever Cobranch keeps.
- **Parity is checked, not assumed.** After every push Cobranch lists the remote's refs again and compares them with
  what it pushed; only a match counts as In sync.
- **Eventual, never partial.** A mirror always takes the repository's latest refs whole, so it may skip states between
  two syncs, but it never shows a mix of two.

## A sync

**A sync: the push marks the mirrors wanted, and the mirror worker pushes the latest refs, checked by listing**

![A sync: the push marks the mirrors wanted, and the mirror worker pushes the latest refs, checked by listing](remote-mirrors/sync.svg)

The worker reads packs the way the Git server does for a fetch: no second copy of the repository, and nothing waits on
the push worker.

- **The push itself marks the mirrors,** in the transaction where the Git server records it and the refs move ([a
  push](git-hosting.md#a-push)). Merges, branch deletions and settings commits are recorded on the same road, so nothing
  moves a ref without marking every mirror of the repository. Nothing waits for the push worker, which may lag or be
  scaled to zero.
- **A generation, not a queue.** That transaction marks each mirror of the repository one generation behind: a mirror
  counts the changes to the refs it wants and those its last sync carried. However many pushes land during a sync, the
  next sync takes the latest refs once; a sync that finishes behind the wanted generation is claimed again at once. A
  mirror syncs once at a time, and a burst of pushes within two seconds is one sync.
- **A workload of its own, the mirror worker,** claims a mirror under a lease, as the controller claims deliveries, so
  one that dies mid-sync loses nothing. It may run any number of replicas, none while no mirror is due, as the push
  worker does ([why not the controller or the Git server](#decisions)).
- **No second copy of the repository.** The worker builds a throwaway repository from one snapshot of the refs and
  packs, its packs linked from a cache on scratch disk, exactly as the Git server does for a fetch ([a
  fetch](git-hosting.md#a-fetch)): every ref is consistent, and nothing is fetched or stored twice.
- **The plan is a list of ref commands** over every ref but those in its host's reserved namespaces:
  `<sha>:<ref>` for each create or move and `:<ref>` for each delete, every one with `--force-with-lease` at the value
  it listed, all in one `git push --atomic` where the remote supports it. The lease is what lets a ref move backwards,
  and nothing else does: a `+` on a ref would push over whatever the remote holds.
- **Nothing written by someone else is overwritten blind.** A ref that changed on the remote since the listing fails its
  lease and, the push being atomic, the whole push; the sync records that as drift, with the foreign SHA, and the next
  attempt repairs it ([drift](#drift-and-repair)).

## Push-on-update and the reconciler

**Four triggers, one sync: each marks the mirror due, and the mirror worker claims it once**

![Four triggers, one sync: each marks the mirror due, and the mirror worker claims it once](remote-mirrors/triggers.svg)

A reconcile that finds nothing to push and nothing drifted only stamps the mirror as checked.

Both, because each covers what the other can't.

| Trigger | Why | When |
| --- | --- | --- |
| A push, merge or deletion | Latency: a mirror follows within seconds | Every change to the repository's refs |
| The reconciler | Drift: someone wrote to the remote, its protection was removed, or a sync's result was lost | Every 15 minutes per mirror by default, spread so that mirrors don't sync at once |
| Sync now | A person asks, after fixing a credential or the remote | `POST …/mirrors/{id}/syncs` or the Console |
| A changed mirror or secret | A new URL, credential or adapter setting | On the change, in its transaction |

- **One road.** Every trigger marks the mirror due and the mirror worker runs the same sync. A reconcile that finds
  nothing to push and nothing drifted only stamps the mirror as checked.
- **The reconciler also checks the host.** With an adapter, each reconcile reads the remote's protections, default
  branch and visibility, and restores any that changed ([read-only](#read-only-and-access)). So does every other sync
  that ends in sync but a push's while the protection is Enforced, which leaves it to the reconciler rather than call
  the host on every push.

## Drift and repair

**A mirror’s life: in sync until Cobranch changes or someone else does**

![A mirror’s life: in sync until Cobranch changes or someone else does](remote-mirrors/states.svg)

Every sync that finds drift is an event naming the refs, what Cobranch expected of each and what it found, and whether it was repaired or paused on.

| Drift | Found by | Repair |
| --- | --- | --- |
| A ref moved or created by someone else | A failed lease, or the reconciler's listing | Force it back, or delete it; record the foreign SHA |
| A ref deleted by someone else | The listing | Push it again |
| A protection removed or loosened | The adapter's inspection | Apply it again |
| The default branch changed | The adapter's inspection | Set it to `main` again |
| A private remote made public | A private GitHub mirror's read of its repository's privacy before each push | Pause the mirror without pushing, and set the repository back to private ([publishing through a mirror](#publishing-through-a-mirror)) |
| The remote's history rewritten by its host (a repository restored from backup, say) | The listing | The same as a foreign write |

- **Repair is the default,** because a mirror that keeps someone else's commits is not a mirror. Each repair is an
  event, `mirror.drifted`, naming the refs (the first twenty; the mirror's history keeps them all), what Cobranch expected
  of each and what it found; the Console lists them. The foreign commit itself is not kept: whether its SHA can still be
  fetched from the remote is up to its host.
- **What counts as drift.** Each sync compares its listing with what the last one left on the remote (`remote_refs`): a
  ref the remote holds elsewhere, holds without the mirror having put it there, or lost. A ref already where the
  repository has it is no drift, so a sync whose result was lost isn't taken for someone else's write, and neither is
  what a push that failed halfway did write.
- **Pause on drift instead,** per mirror, for a remote whose owner wants to look first: the mirror stops syncing and
  waits for Sync now. It turns `waiting`, with the repair as its plan, exactly as a first sync onto a remote that holds
  history does ([rollout](#rollout)): Sync now confirms that plan, and what else is written to the
  remote meanwhile leaves it waiting again.
  Only that confirmation pushes the repair: a waiting mirror keeps what its last sync left, not what the remote holds
  now, so one made active another way, paused and resumed or given a new credential, finds the same drift and waits
  again.
- **Drift is the alarm.** On a remote whose adapter enforces read-only, drift should never happen; one there means the
  remote's protection failed or was bypassed, and it raises the mirror's alert
  ([failures](#security-and-failure-modes)).

## Read-only and access

**Who may write where: Cobranch decides who changes the repository, the remote lets only Cobranch write**

![Who may write where: Cobranch decides who changes the repository, the remote lets only Cobranch write](remote-mirrors/boundary.svg)

Protection is a mirror’s second status: Enforced, Unverified on a plain remote, or Broken until the adapter restores it.

**Protection** is a mirror's second status, beside its sync state:

| Protection | Meaning |
| --- | --- |
| Enforced | A host adapter configured the remote so that only Cobranch's credential may create, move or delete refs, and its last inspection found it so |
| Unverified | A plain Git remote: Cobranch can't configure or inspect it, so it relies on the reconciler to repair what others write |
| Broken | The adapter found the protection missing or loosened since its last inspection found it whole, and set it back; or the host refuses it, saying why. It alerts until an inspection finds the protection whole |

What the GitHub adapter applies, through the installation's GitHub App, installed on the remote ([connecting
GitHub](#connecting-github)):

| On the remote | Set to |
| --- | --- |
| Rulesets on branches and on tags, every ref (`~ALL`), active | Restrict creations, updates and deletions; the App alone in the bypass list, always. Nobody else, repository admins included, pushes |
| Default branch | `main` |
| Visibility | What the mirror says, public or private ([publishing](#publishing-through-a-mirror)) |
| GitHub Actions | Off: a mirror's workflows would otherwise run on GitHub for every sync |
| Issues, wiki, projects | Off, so nobody files work where Cobranch won't see it; the description says where the repository lives. Pull requests can still be opened from forks where GitHub doesn't let a repository turn them off; none can be merged |
| Description and homepage | "Mirror of `<the repository's Cobranch URL>`; changes go there" |

- **Access to the remote stays the remote's,** in this plan: who may read a private mirror is managed on its host.
  The rulesets refuse every write but the App's, whoever holds write or admin access, collaborators and deploy keys
  included, so the second writer the adapter looks for is in the rulesets' bypass list: anyone there but the App
  loosens them, and is removed. Syncing a repository's readers to the host's collaborators is out of scope ([settled
  questions](#settled-questions)).
- **What counts as loosened** is what keeps the remote read-only and private: a ruleset deleted, disabled, narrowed to
  fewer refs, missing a rule, letting updates through from forks or anyone else through, and a private mirror's
  repository made public. The default branch, Actions, issues, the wiki, projects, the description and the homepage are
  set back on each inspection without turning Protection Broken: they don't let anyone write. What the first inspection
  of a mirror sets is no breach either.
- **Plain Git remotes can't be made read-only by Cobranch.** The Console says so where the mirror is added and on its
  row. An operator who needs it configures the remote by hand and keeps Cobranch's credential its only writer.
- **What installing grants.** The App's permissions are the same wherever it is installed, Administration write among
  them, which can change any setting of a repository it is installed on and delete it. So the install page asks for
  chosen repositories, never all of them, and Cobranch touches only a repository that a mirror names.
- **The limits of Enforced.** The repository's admins and its organization's owners can still edit or delete the
  rulesets: GitHub offers nothing above them. Enforced means the last inspection found the rules whole; the reconciler
  finds a removed one within its interval, restores it and alerts.
- **No secret changes hands.** The remote's owner installs the App and nothing more: no token, key or password is pasted
  into Cobranch, and uninstalling the App on GitHub ends Cobranch's access at once.

## Hosts and adapters

**The domain syncs through plain Git; a host adapter, when there is one, adds protection**

![The domain syncs through plain Git; a host adapter, when there is one, adds protection](remote-mirrors/adapters.svg)

Nothing in a sync depends on a host adapter: a GitHub URL can be mirrored as plain Git, Unverified.

| Port | What it does | Implemented by |
| --- | --- | --- |
| `Remote` | Lists a remote's refs and pushes ref commands to it, over HTTPS or SSH | Plain Git: built in, used by every mirror |
| `Host` (optional) | Detects its host from a URL; inspects and applies protections, default branch, visibility and features; names reserved ref namespaces and the host's limits; mints short-lived push credentials | GitHub, the only one for now |

- **The domain knows no host.** `mirrors.Service` plans, syncs and records through the ports; a host is an adapter
  beside the plain Git one, as other clusters are beside this one in [delivery](delivery.md#other-clusters). Nothing in
  a mirror's sync depends on a host adapter being there.
- **The host is chosen when the mirror is added,** detected from its URL and confirmed by the person adding it: a GitHub
  URL may still be mirrored as plain Git.
- **Limits.** An adapter names its host's limits, which a sync respects: GitHub refuses a file over 100 MiB, so a sync
  that would send one fails before it sends anything, naming the file, and a push over 2 GiB, so a sync that sends more
  than half of that (a first sync of a large repository) pushes its history in steps first, along each branch's first
  parents, each step within half the limit, or a single commit up to the whole limit, to `refs/cobranch/mirror-step`,
  which the sync's last push deletes. Both measure what a push sends beyond what the remote holds, so a tag at a commit
  it has sends nothing. A sync that fails partway may leave that ref; the next deletes it, never taking it for drift or
  for something a first sync overwrites. Steps that would outlast the sync's lease stop there, and the next sync carries
  on from the last step sent. A commit that alone sends more than the limit can't be mirrored there, and its sync says
  so.

## Credentials

A plain Git mirror's credential is a [secret](jobs.md#secrets) of its organization or its repository, named by ID, so
that one credential serves many repositories. A GitHub mirror has none: it uses the installation's GitHub App.

| Kind | The secret holds | How Cobranch uses it |
| --- | --- | --- |
| HTTPS token | A token or a password; the user name is the mirror's own setting, `git` unless it says | Sent from git's environment, never on its command line. A remote behind a private certificate authority has its CA certificate stored on the mirror |
| SSH key | A private key | Written to a file only the sync reads, on a memory-backed disk, deleted after; the remote's host key is pinned on the mirror when it is added, and a changed one fails the sync |
| GitHub App | Nothing: the App's key is the installation's, set by its operator | Mints an installation token for the one repository, for an hour, for each sync and inspection |

- **Each mirror is a principal,** kind `mirror`, owned by its repository and never signing in, as a delivery target is
  ([who delivers](delivery.md#who-delivers)). A plain Git mirror's principal holds one thing: Secret reader on its
  credential; a GitHub mirror's holds nothing. Granting it follows the rule secrets already have, `org.grants.manage`
  and `secrets.read` on the secret: when the person adding the mirror holds both, the grant is made in the same
  transaction; otherwise the mirror is added and waits, saying so, until someone who does grants it.
- **Aiming a mirror takes the right to grant its credential.** A change of where the credential goes, the mirror's
  remote, its user name, its secret, its host key or its CA certificate, would otherwise let anyone with
  `repo.mirrors.manage` send a secret they can't read to a server of their own. So such a change keeps the principal's
  grant only when the person making it could grant it; otherwise the grant is taken in the same transaction and the
  mirror waits again. The mirror also syncs from nothing, onto its new remote.
- **Nothing returns a credential.** The API and the Console show which secret a mirror uses, never its value. A sync's
  error never quotes the remote's URL with credentials in it; the URL a mirror stores holds none: a password in it is
  refused, as is any user on an HTTPS remote, and the user an SSH remote names moves to the mirror's user name.

## Connecting GitHub

**Connecting GitHub: the person installs the installation’s App and pastes nothing**

![Connecting GitHub: the person installs the installation’s App and pastes nothing](remote-mirrors/connect.svg)

The App is the Cobranch installation’s own: its operator registers it once, and cobranch.app’s is Cobranch’s.

- **One App per Cobranch installation, public on GitHub.** Its operator registers it once, with "Request user
  authorization (OAuth) during installation" on and the Console's `/connect/github` as its first callback URL, and
  gives Cobranch its ID, slug, private key and OAuth client (its client ID and secret), in the Back-office;
  cobranch.app's is Cobranch's own. People who mirror only install it. An
  installation whose operator set none still mirrors to GitHub as plain Git, Unverified.
- **Not one App for every installation.** A GitHub App is its private key, and whoever holds the key acts on every
  repository the App is installed on. A key shipped inside an open-source product would be everyone's, so each
  installation has its own App and can reach only what was installed for it.
- **Installing proves who you are.** Add mirror first asks how the repository would mirror to the URL
  (`mirror-connection`), which names the GitHub repository and the page to send the person to: the App's installation
  page where no installation covers the repository, its authorization page where one does, each carrying the Console's
  `state`. GitHub sends the person back with a code, which only the App's OAuth client turns into who they are on
  GitHub, once; Cobranch then forgets the person's token. The mirror is added with that code, and only when that GitHub
  account administers the repository and an installation of the App covers it, which Cobranch asks GitHub for as the
  App. Nobody names an installation: an installation ID typed or guessed by someone else links nothing.
- **The Console keeps the mirror while the person is on GitHub.** Add mirror keeps the mirror it adds (its URL, what
  it does with drift, and who reads the remote, private unless the person may publish the repository and picks public) in the tab's
  session storage, under a random `state`, and GitHub sends the person back to the
  callback URL, `/connect/github`, which adds the mirror with that state's code and returns to the repository's mirrors.
  The Console names no `redirect_uri`, so GitHub sends the person to the App's first callback URL. A state the tab
  didn't hand out finds no mirror, so a link someone else made, with their code, adds nothing; nor does a code without
  its tab, as after an installation started on GitHub's own pages. A refusal says why on that page, with another try on
  GitHub where one may help.
- **A GitHub mirror names its repository by GitHub's number,** which a rename keeps, and its URL is fixed: aiming it
  elsewhere is refused (`mirror.github_fixed`); a person deletes it and adds another. Its user name is
  `x-access-token`, and each sync pushes with an installation token for that repository alone, minted for the sync.
- **An App installation belongs to the Cobranch organization that linked it,** and a GitHub repository is the mirror of
  one Cobranch repository at a time. Without both rules, one organization on a shared installation could aim a mirror at
  a GitHub repository that another connected, and overwrite it. The first GitHub mirror through an installation links
  it to its organization, another organization's is refused (`mirror.github_installation_taken`), as is a second mirror
  on the same GitHub repository (`mirror.github_repository_taken`), and the installation is let go with its last
  mirror, for any organization to link again.
- **GitHub's refusals are named.** Without a code the mirror is refused as unauthorized (`mirror.github_unauthorized`),
  by an account that doesn't administer the repository (`mirror.github_not_admin`), where no installation covers it
  (`mirror.github_not_installed`), while the installation has no App (`mirror.github_unavailable`), and when GitHub
  refuses the App, or is down, with GitHub's reason (`mirror.github_refused`, 502). Calls to GitHub retry within
  GitHub's rate limits: the servers wait up to 10 seconds for them, the mirror worker a minute.
- **The App's permissions:** Contents and Workflows read and write (pushing a change to `.github/workflows` takes the
  second), Administration read and write (rulesets, default branch, visibility, features), Metadata read. It subscribes
  to no webhooks: the reconciler finds an uninstalled or suspended App at its next check.

## Who may do what

| Permission | Allows | New |
| --- | --- | --- |
| `repo.mirrors.manage` | Add, change, pause, sync and delete a repository's mirrors | Yes, in Maintainer and the Owner's reach |
| `repo.manage` | Also needed for a mirror whose remote is public: publishing, as making the repository public is | |
| `org.grants.manage` and `secrets.read` on the credential | Let a plain Git mirror use its credential, when it is added or later | |
| `installation.manage` | Set the installation's GitHub App | |
| `repo.read` | See the repository's mirrors: their remotes, states, protection and drift, never their credentials | |

- **A visitor** of a [public repository](https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9#surfaces) sees its public
  mirrors' URLs, nothing else of them.
- **The installation can forbid mirrors,** or limit them to listed hosts, in the Back-office, beside public access, from
  slice 4, where the Back-office gets its mirrors settings. Allowed by default, since reading a repository already lets
  anyone push it elsewhere; an operator who wants no copies outside forbids them.
- **Limits:** a repository keeps at most 5 mirrors, each on a remote of its own, unless the installation's
  administrator set another number, 50 at most, in the Back-office's Settings.

## Publishing through a mirror

A mirror on a public remote publishes the repository, whatever its visibility in Cobranch.

**A mirror on a public remote publishes the repository, so it waits for the publication check**

![A mirror on a public remote publishes the repository, so it waits for the publication check](remote-mirrors/publish.svg)

An adapter reads a remote’s visibility; for a plain Git remote the person adding it says, and the Console asks plainly.

- **The mirror says whether its remote is public.** An adapter reads and sets it; for a plain Git remote, the person
  adding the mirror says, and Cobranch can't check, so the Console asks plainly. A GitHub repository that is public when
  its mirror is added makes the mirror public, and refuses one asked for as private: its first sync would publish the
  repository before the adapter could make the remote private, by whoever may only manage mirrors.
- **A public mirror waits for a clean [publication check](publication-check.md)**: the scan of the whole history, and
  of everything else the repository would show a visitor (its runs and their logs, issues, reviews, deliveries and
  environments), for credential patterns and the organization's stored secret values, whose findings a person with
  `repo.manage` fixes or dismisses, and which the [public access plan](https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9#publishing) uses too.
  Adding a public mirror, or turning a mirror public, takes `repo.manage` and starts the check; the mirror syncs only
  while the repository's newest check is clean, which it says (`publicationCleared`). A check that failed, or found
  more than it records, gives way to the next one someone starts, and one started later holds the mirror until it is
  clean too.
  The mirror's write and the check's start are one transaction, so a write the store refuses holds no other public mirror. A public mirror that a server from before the checks added while they rolled out gets its check from maintenance, within the hour, reading every source as one a person starts does.
- **Once public, every push is published as it lands,** as for a public repository in Cobranch. The host's own scanning,
  GitHub's push protection for one, may refuse a sync that carries a secret: the mirror fails, naming the host's reason,
  and the secret is already in Cobranch, where it must be rotated.
- **A remote that turns public by itself** (someone changed it on the host) pauses the mirror before its next push, and
  the adapter sets it back to private. Each sync of a private GitHub mirror reads whether GitHub still has the
  repository private, with a token that reads only its metadata, once it has listed the remote and before it pushes.
  One made public pushes nothing: the adapter sets it private again and reads it once more, and the mirror pauses, its
  sync failed with a reason that says whether the repository is private again, or that GitHub couldn't say, and tells the organization. Whoever
  manages the mirror checks what the repository showed while public, and resumes it, or makes the mirror public, which
  then waits for the check. A plain Git remote's visibility is the person's word: Cobranch can't read it.

## Network and safety

- **Only the mirror worker connects to remotes,** and only outside the ranges runs may not reach, unless the operator allowed them,
  as the controller does for [other clusters](delivery.md#other-clusters). Git dials through the same guard: HTTPS
  through a local proxy that checks each address it connects to, SSH through a proxy command that does the same, so a
  name that resolves into the installation's network is refused.
- **Git is held to what a mirror needs:** HTTPS and SSH only (`protocol.allow=never` for the rest), no redirects to
  another host, no credential helpers, no hooks, no system or user configuration.
- **A remote can't harm the worker.** The sync only lists and pushes, so a remote sends no objects; listing and pushing
  each have a timeout, and a sync's scratch space is capped.
- **Host API calls** go to the host's own API, never to an address a person names: GitHub's, from the REST and GraphQL
  servers when a GitHub mirror is connected and added, and from the mirror worker for its tokens, with retries that
  honour GitHub's rate limits. The worker's guard is for remotes; GitHub's API needs none.
- **The worker holds little.** It reads refs, packs and mirrors, opens the secrets mirrors' principals may read and,
  for a [publication check](publication-check.md), every secret of the check's organization, which it searches for in
  memory alone, and has no rights in the cluster. The operator's network policy lets it, and nothing else that holds repositories,
  reach Git hosts outside.

## API and Console

| Where | What |
| --- | --- |
| REST | `GET …/repos/{repo}/mirror-connection?url=&state=`, how the repository would mirror to a URL: its host, the GitHub repository, whether the App is installed on it and the page of GitHub's that installs or authorizes it, with an `ETag`; `GET`, `POST …/repos/{repo}/mirrors`, a GitHub mirror with `host: github` and the `githubCode` GitHub sent the person back with; `GET`, `PATCH`, `DELETE …/mirrors/{id}` with `If-Match`; `GET …/mirrors/{id}/plan`, what a waiting mirror's first sync would create, move and delete on the remote, as the worker last found it, changing nothing; `POST …/mirrors/{id}/syncs` (202, the mirror's `Location`), Sync now, which for a waiting mirror takes `planID`, the plan it confirms; `GET …/mirrors/{id}/syncs`, a page of the mirror's history, newest first, each sync with its trigger, result, reason, the refs it created, moved and deleted, and the drift it found, the next page by `Link` |
| GraphQL | `repository.mirrorConnection(url, state)`, `repository.mirrors` and `repository.mirror`, each with its `plan` and a page of its `syncs`, and the mutations that add, change, sync and delete one. No subscription: a page follows the list with REST's `wait`, as every Console page does |
| Live updates | Changes to mirrors and their syncs notify `cobranch_changes`, so Settings · Mirrors and the repository's header follow them as the other Settings pages do |
| Events | `mirror.synced`, for a sync that pushed; `mirror.drifted`; `mirror.failed`, once when a mirror starts failing, not for each retry, nor for a removal's, and for each pause of a mirror whose private remote turned public; `mirror.removed`, once a mirror being deleted goes, whether its remote was released or archived and otherwise why not; each by the mirror's own principal, in the audit trail; the organization's activity (`GET /v1/orgs/{org}/activity`, GraphQL `activity`, the Console's Activity page) lists a drift and a failure, as kinds `mirror_drifted` and `mirror_failed` with the mirror's remote, and leaves out the syncs that only pushed |
| Metrics | From the mirror worker: `cobranch.mirror.syncs` by result and trigger, `cobranch.mirror.drift`, `cobranch.mirror.count` by where the mirrors stand, `deleting` among them (a public one that waits for its publication check stands `checking`), and `cobranch.mirror.lag`, how long the one furthest behind has been (`behind_since`), leaving out mirrors that wait for their plan or a publication check, are paused or are being deleted. None names a mirror: its history does. `cobranch.mirror.protection.count` counts them by Protection, but those being deleted; a removal counts in neither it nor `cobranch.mirror.syncs`. An operator alerts on a mirror failing for 15 minutes, and on one Broken at all ([monitoring](monitoring.md)) |
| Chart | Workload `mirror-worker`, with `urls.git`: `mirrorWorker.replicas` (two, or null for an autoscaler), `mirrorWorker.cache.size` and `mirrorWorker.storage.sizeLimit`, its packs' cache and disk, as the Git server's; `mirrorWorker.pushTimeout`; `mirrorWorker.allowedCIDRs`, ranges of `jobs.egress.except` a private Git host may be in; `mirrorWorker.reconcileInterval`, how often each mirror is checked (15 minutes) |
| Console | Settings · Mirrors, which everyone who reads the repository opens: each mirror's remote, host, status, protection and when it was last in sync, its history with the drift each sync found, and for a waiting one its plan to review and confirm; an active public one whose repository's newest publication check isn't clean reads Checking, says so under its remote and links to the check, on Settings · Publication ([publication check](publication-check.md)), for whoever manages the repository; Add mirror (URL, who it signs in as, an SSH remote's host key, the secret, what it does with drift, and for whoever manages the repository who reads the remote; on GitHub, through the App's installation), Sync now (not while a mirror waits for its check), Pause, Resume and Delete for whoever manages mirrors. The repository's heading counts its mirrors and links to them. The page and the heading follow the list. A CA certificate is set through the API. Each screen is in Figma first |

## Data model

| Table | Change |
| --- | --- |
| `mirrors` | New: `id`, `org_id`, `repo_id`, `principal_id`, `url`, `host` (`git`, `github`), `username`, `secret_id` (none for GitHub), `github_installation_id` and `github_repository_id` (GitHub's number for the repository, which no other mirror names), `ssh_host_key`, `visibility` (`private`, `public`), `on_drift` (`repair`, `pause`), `ca_certificate`, `state` (`waiting` for its first sync, or the repair of one that pauses on drift, to be confirmed, `active`, `paused`, `deleting`), `plan`, `plan_id` and `confirmed_plan_id` (what a waiting mirror would do, what of the remote that overwrites, and the plan someone confirmed), `wanted_generation`, `synced_generation`, `due_at`, `due_trigger` (what made it due: `push`, `reconcile`, `request`, `change`), `lease_until`, `attempts`, `sync` (pending, syncing, in sync, failed) and `protection` (enforced, unverified, broken) with their reasons, `remote_refs` (what the last sync left on the remote, by ref), `behind_since` (when it fell behind its repository), `checked_at`, `version`; policy `organization`, trigger `audit()` without `remote_refs` |
| `mirror_syncs` | New, a row for each sync that pushed, found drift, failed or left the mirror waiting, none for a check that found the remote as it should be: `id`, `org_id`, `mirror_id`, `trigger`, `generation`, `started_at` and `finished_at`, `created_count`, `moved_count` and `deleted_count`, `drift` (ref, expected, found), `result` (`synced`, `failed`, `waiting`) and `reason`; kept 30 days; policy `organization` |
| `principals` | Kind `mirror` |
| `roles` | `repo.mirrors.manage`, in Maintainer |
| `installation_settings` | `mirrors` (`forbidden`, `allowed`), `mirror_hosts`, its allowed hosts, empty for any, and `mirrors_per_repository`, 5 when unset and 50 at most; the GitHub App's `github_app_id`, `github_app_slug` and `github_app_private_key`, and its OAuth client's `github_app_client_id` and `github_app_client_secret`, the key and the secret sealed as identity providers' secrets are and kept out of the audit log. An administrator sets them in the Back-office's Settings ([back-office](back-office.md#installation-settings)). While mirrors are forbidden, none is added, resumed or asked to sync (`mirror.forbidden`) and the mirror worker claims none; a remote on a host that isn't listed is refused when a mirror is added or aimed anew (`mirror.host_refused`), and mirrors already on it keep syncing |
| `github_installations` | New: the App installation's `id`, as GitHub numbers it, the GitHub account it is on (`account_id`, `account_login`, `account_type`), the `org_id` that linked it, `linked_by` and `linked_at`; linked by the first GitHub mirror through it and let go with the last (trigger `release_github_installation` on `mirrors`); policy `organization`, triggers `audit()` and `notify_changes` |

Migration numbers come from the registry when each slice starts.

## Decisions

| # | Proposal | Why | Rejected | Decision |
| --- | --- | --- | --- | --- |
| D1 | A sync on every push and a reconciler | Seconds of lag, and drift repaired even when nothing changes in Cobranch | Push alone: never sees foreign writes. Reconciler alone: minutes of lag | Agreed |
| D2 | Plain Git pushes, host adapters optional | Any host works on day one; the product names no vendor in its sync | An API per host: N integrations before the first mirror | Agreed |
| D3 | Mirrors are data in repository settings, not `/cobranch.yaml` (Q1) | A mirror is the repository's relation to the outside, as its access and secrets are: it applies to every branch, changes at once, and points a credential at a remote, which a commit shouldn't redirect | `/cobranch.yaml` on `main`, as delivery targets: a merge could aim a mirror's credential at another remote and force-push over it | Agreed |
| D4 | A mirror worker of its own, reading packs as the Git server does | No second copy of any repository and no fetch; scales to zero; the one workload with egress to Git hosts, and no rights in the cluster | The controller: it runs no Git on repositories today, would keep a second copy of each on its disk, and long pushes would sit in the loops that run jobs and deliveries. The Git server: it faces clients and would gain egress and the secrets key. A pod per sync: no cache, so a full copy each time | Agreed |
| D5 | The push's own transaction marks the mirrors | Refs move when the Git server records a push; the generation is exact and a sleeping push worker delays nothing | The push worker's transaction: later, and absent while it is scaled to zero | Agreed |
| D6 | Repair drift by default, recording what it overwrote | A mirror that keeps foreign commits isn't one; the event keeps the trace | Pausing on every drift: a mirror on a plain remote would stop at the first stray push | Agreed |
| D7 | Every ref is Cobranch's but the host's reserved namespaces | Exact parity, deletions included, without fighting refs the host owns | Mirroring branches and tags and ignoring the rest: a stray ref would stay forever | Agreed |
| D8 | `--force-with-lease` on every ref | A foreign write between listing and pushing is seen and recorded, never overwritten blind | `git push --mirror`: overwrites without saying what it lost | Agreed |
| D9 | GitHub through the installation's own public App, rulesets with the App as the only bypass | Nobody pastes a secret; short-lived tokens; the one actor GitHub lets a ruleset exempt alone, so nobody else pushes | An App per organization, its key kept as a secret: every user registers an App and handles a key. One App for all installations: its key would ship with the product. A personal token: tied to a person and too broad. A deploy key: rulesets exempt every deploy key at once | Agreed |
| D10 | The first sync onto a remote that holds refs needs a confirmed plan | A mistyped URL would otherwise delete another repository's branches and tags | Overwriting at once, with a warning in the Console alone: the API would still do it | Agreed |
| D11 | A public mirror goes through the publication check | It publishes the whole history, exactly as making the repository public does; its check is the repository's, which reads every source a visitor would, so it also vouches for making the repository public ([D8](publication-check.md#decisions)) | Trusting the person adding it | Agreed |

## Security and failure modes

| What goes wrong | What happens |
| --- | --- |
| Someone pushes to a protected GitHub mirror | GitHub refuses it: only the App bypasses the rulesets |
| Someone pushes to a plain Git mirror | The next sync or reconcile forces it back and records the foreign SHA |
| An admin deletes the rulesets | Protection turns Broken at the next reconcile, the rulesets are applied again, and the alert fires |
| The credential is revoked or expires | The mirror fails, naming the remote's answer; it retries with backoff and waits for Sync now after its attempts run out |
| The remote is unreachable | The same, with the address; nothing in Cobranch waits on a mirror |
| The repository holds a file the host refuses | The first sync fails naming the file and the host's limit |
| GitHub's push protection finds a secret | The sync fails with GitHub's reason; the secret is in Cobranch and is rotated there |
| A mirror's URL resolves into the installation's network | The guard refuses the connection; the sync fails saying so |
| The remote turns public by itself | A private GitHub mirror pauses before pushing again, and the adapter sets the repository back to private; a reason that says so stays on the mirror, pushes to its repository included, until someone resumes it |
| The remote's plan has no rulesets (GitHub, a private repository on a free plan) | Protection stays Broken, saying why; the mirror still syncs and repairs, as a plain remote does |
| `main` is deleted in Cobranch | GitHub refuses to delete its default branch: the mirror fails, naming it, until `main` exists again |
| The App is uninstalled or suspended on GitHub | The mirror fails at its next sync or check, saying so, and waits for the App to be installed again |
| Someone links an App installation they don't administer | Refused: the link takes the GitHub account that came back from the install, and that account must administer the repository |
| The mirror worker dies mid-sync | The lease expires and another claims the mirror; the remote holds the old refs or the new, never a mix, where the push was atomic |
| A push lands during a sync | The sync finishes behind the wanted generation and is claimed again at once |
| The repository is deleted | A repository goes on its own ([deleting one](git-hosting.md#deleting-one)) or with its organization ([deleting an organization](sign-in-and-organizations.md#deleting-one)). Its GitHub mirrors turn `deleting` in either deletion's transaction: the worker drops each one's rulesets, has its repository say "Archived mirror of …, which was deleted." and archives it, read-only for everyone, then deletes the row. Its plain mirrors sync no more and keep what they hold. The purge waits for the GitHub mirrors, a day at most |
| A mirror is deleted | A plain Git mirror is deleted at once, with its principal and its grants: Cobranch applied nothing to its remote, which keeps what it holds. A mirror with a host adapter turns `deleting`, syncs and changes no more (`409 mirror.deleting`), and still holds its GitHub repository against another mirror; the worker has its adapter drop its rulesets, and the description and homepage it set while the repository still says them, so the remote's owner can use the repository again, and then deletes the row. The default branch and the features and Actions it turned off stay as they are. A sync in flight keeps its lease, so the removal runs after it. The worker claims a mirror being deleted even while the installation forbids mirrors |
| The removal can't reach the remote | No GitHub App, or one no longer installed there: the mirror goes at once, its repository keeping the rulesets for its owner to delete. Any other failure retries with backoff, and after 10 attempts, about an hour and a half, the mirror goes all the same. Either way `mirror.removed`, by the mirror's own principal, says why the repository keeps them |
| A mirror is added with the wrong URL | A remote that already holds refs is never touched until someone confirms the plan |

## Slices

**Five slices; the first mirrors any Git remote, each later one adds to it and deploys alone**

![Five slices; the first mirrors any Git remote, each later one adds to it and deploys alone](remote-mirrors/slices.svg)

Slices 3 and 4 run in parallel once slice 2 is in.

One Linear project, "Remote mirrors", an issue per slice: [ENG-327](https://linear.app/arikkfir/issue/ENG-327) to
[ENG-331](https://linear.app/arikkfir/issue/ENG-331).

| Slice | Done when | Pull requests |
| --- | --- | --- |
| 1 · Mirrors and their sync | A Maintainer adds a mirror on a plain HTTPS or SSH remote through the API; every create, move, force-move and delete of a branch or tag reaches it within seconds, verified by listing; a push during a sync is picked up; a remote that holds refs waits for its plan to be confirmed; the guard refuses a private address | 4: the model, permission, principal and REST API; GraphQL; the mirror worker and its chart; the sync |
| 2 · The reconciler and drift | A ref written on the remote by someone else is forced back within the interval, its foreign SHA recorded; pause on drift works; syncs' history, events, metrics and the alert are in | 1 |
| 3 · The Console | Settings · Mirrors and Add mirror match their Figma screens, light and dark; the header links the mirror; states follow live | 2: the list and history; adding, Sync now and Pause |
| 4 · GitHub | An operator sets the installation's GitHub App, and forbids mirrors or limits their hosts and their number; a Maintainer installs it on a repository from Add mirror and the mirror gets its rulesets, default branch, visibility and features; a push from anyone else is refused; deleting a ruleset is repaired; an installation someone else made links nothing; a large repository's first sync pushes in steps; deleting a mirror lets its repository go, and deleting its organization archives it | 6: the App setting and the mirror policy; connecting GitHub, its installations and tokens; GitHub's limits; protections and their inspection; deleting and archiving; Add mirror on GitHub in the Console |
| 5 · Public mirrors | A public mirror waits for a clean publication check; a remote turning public pauses its mirror | 4: the [publication check](publication-check.md#slices); public mirrors wait for it; the Console; a GitHub remote turned public |

Tests run the sync against real Git remotes started by the test, over HTTPS and SSH, and the GitHub adapter against a
fake of GitHub's API; nothing in CI reaches a real host.

Each slice's design changes ship with it: this page becomes `docs/cobranch/designs/remote-mirrors.md`, and the Git
hosting, principals, jobs (secrets) and architecture designs are corrected by the slices that change them.

## Rollout

- **For an operator,** mirrors arrive allowed, and the chart adds the mirror worker, which starts no pod until a mirror
  is due where the operator autoscales it. An operator who wants no copies outside forbids them in the Back-office
  first; one whose workloads reach the internet only through rules of their own lets the mirror worker reach the hosts
  they allow.
- **For a mirror on GitHub,** the operator registers the installation's GitHub App once, with the permissions under
  [connecting GitHub](#connecting-github), and sets it in the Back-office. From then on a person adds a mirror, installs
  the App on the repository when GitHub asks, and comes back: the first sync pushes the whole repository, and from then
  on every change.
- **For a remote that already holds history,** the mirror waits. Its plan lists every ref the first sync would move or
  delete; someone with `repo.mirrors.manage` confirms it, in the Console or through the API, and only then does the
  first sync make the remote the repository. An empty remote syncs at once.
- **A confirmation names what it overwrites.** A plan's ID is a hash of the refs it would move or delete, each at what
  the remote holds. The first sync carries a confirmed plan out only while its own plan has that ID: what the repository
  gains meanwhile changes nothing, and a remote that changed there leaves the mirror waiting again, with the new plan.
  The worker computes the plan, since nothing else reaches a remote, so the API answers it as of the worker's last
  listing.

## Settled questions

The owner answered these on 2026-11-28; none is open.

| # | Question | Answer |
| --- | --- | --- |
| Q1 | Mirrors as data in the database, though the architecture keeps repository settings in `/cobranch.yaml`? | Yes, for mirrors. How repository settings divide between `/cobranch.yaml` and the database in general is to be revisited on its own |
| Q2 | Grant a private mirror's readers read access on the host? | Out of scope: the host's own access, reported by the adapter |
| Q3 | Which hosts? | GitHub and plain Git only, for now |
| Q4 | Keep the commits a repair overwrites? | No: the event and the SHA are enough |
| Q5 | Pull mirrors, importing a repository kept elsewhere? | Out of scope |
| Q6 | Archive a deleted repository's GitHub mirrors? | Yes, saying so in the delete dialog |

Cobranch is a Kfirs project, created by Arik Kfir.

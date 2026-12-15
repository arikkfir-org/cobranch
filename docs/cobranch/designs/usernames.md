# Cobranch usernames

> **Snapshot.** This design lives in its [usernames page](https://claude.ai/artifact/S16PfDfxNee4EQCX5joov7), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-14, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-14 · Builds on [principals](principals-and-permissions.md#principal-kinds) and [review
agents](review-agents.md#what-a-merge-needs) · Two slices: usernames, then reviewers by username

Every person and every agent has a username, unique across the installation in one namespace. A branch’s required
reviewers are a plain list of usernames, people and agents alike.

## Scope

A person in Cobranch has a display name and emails, and an agent has a name unique only inside its organization, so
nothing names either one shortly and without doubt. The owner, 2026-12-14: every person and every agent gets a username
from one namespace, and a branch's required reviewers are simply usernames, whichever they are.

**One namespace: a username is a person or an agent, never both**

![One namespace: a username is a person or an agent, never both](usernames/overview.svg)

Whoever a username names, a file that lists it means exactly that one.

- **In scope:** usernames for people and for every agent, an organization's and a repository's, taking one at sign-up
  and at an agent's creation, usernames for everyone who exists, and `requires.reviews.reviewers` and reviewers' `agent`
  reading usernames ([review agents](review-agents.md#what-a-merge-needs)).
- **Out of scope:** `@username` mentions in conversation, and profile pages at a username's address; both can build on
  this later.

## A username

- **One namespace for the installation.** A username belongs to one principal, a person or an agent, whatever its
  organization: people belong to several organizations, so a name that means one person in one and an agent in another
  would be read wrongly.
- **Shape:** 1 to 39 characters, lower-case letters, digits and single hyphens, starting and ending with a letter or
  digit. Compared in lower case. A short list of reserved words (`admin`, `cobranch`, `system`, `anonymous`, `me` and
  the like) is never given out.
- **People are given one at sign-up** (sign-up has no step of its own: the provider's callback creates the person):
  their email's name, shaped to fit, numbered when taken. The welcome page a new person lands on asks them to keep it or
  pick another, checked as they type it. A person a push made for a commit's email, who never signed in, takes one when
  they first sign in.
- **Agents take one at creation.** Creating an organization agent asks for its username (left out, it is the name shaped
  to fit, prefixed with the organization's slug when taken), and a repository agent's is its name in `main`'s file,
  which must have a username's shape; either is refused if a person or another agent anywhere holds it. An organization
  agent's display name stays free text.
- **Changing it** is allowed, for a person in their profile and for an agent in its settings, by whoever may edit it.
  The old username is free again at once: files and settings that named it must be changed with it, and each place that
  reads a username says when one no longer resolves.
- **Shown** on the card that hovering or focusing a principal opens. Every person and agent shows as its avatar (a
  profile picture or an agent's image once they exist, until then a person or bot glyph) and its name, the whole a link
  to its page (a person's is their username's address, `/@username`, [ENG-414](https://linear.app/arikkfir/issue/ENG-414)). Every API that
  returns a principal returns its `username`.

## Everyone who exists

| Who | Gets |
| --- | --- |
| A person who has signed in | The name part of their email, a verified one first, shaped to fit, with a number added when taken; their display name's when the email's has nothing that fits. They change it in their profile. A person who never signed in takes one when they do |
| A repository agent | Its name in its file, shaped to fit. These are given first, since files state them. Where two repositories' agents share a name, the older keeps it, and the other's file must rename its agent: until then that agent doesn't resolve, and its repository says so |
| An organization agent | Its name, shaped to fit (`AI reviewer` becomes `ai-reviewer`), prefixed with its organization's slug when taken (`acme-ai-reviewer`) |
| A deleted or suspended principal | Keeps its username until it is deleted |

## Reviewers are usernames

```yaml
branches:
  main:
    requires:
      reviews:
        approvals: 2
        reviewers: [security, dana]    # usernames: an agent's and a person's
```

- **`requires.reviews.reviewers`** lists usernames. Each one's approval of the head is required, a person's as an
  agent's, and each one's Changes requested blocks.
- **Every required reviewer blocks until they approve;** only the status shown while waiting differs. A required agent
  still reviewing shows Processing, since its review is running and ends by itself; a required person who hasn't
  approved shows Blocked, naming them, since someone has to act.
- **A reviewer's `agent`,** in the organization's reviewers and in `main`'s `reviewers`, is the agent's username, with
  no order of lookup: a username names one agent. A person can't be an automatic reviewer: a reviewer entry starts a
  review task, which only an agent runs.
- **A username that resolves to nobody,** or to someone who can't approve in this repository, blocks, saying which.
- **Repository agents own usernames too.** The name an agent has under `agents` in `main`'s `/cobranch.yaml` is its
  username, from the same namespace: a push into `main` that adds an agent under a username someone else holds is
  refused, naming the line, and removing the agent from the file frees it. So a name means the same principal
  everywhere, in a file or out of it.

## The Console and APIs

- **The welcome page** a new person lands on (a sign-up that would return to the Console's home returns there) asks
  for the username, with the one sign-up gave, checking it as it is typed.
- **Profile and agent settings** show and change it. **Creating an agent** asks for it.
- **REST:** `username` on every principal; `GET /v1/usernames/{username}` answers whether it is taken, to a signed-in
  caller, without saying by whom; `PATCH /v1/me` and the agent's `PATCH` change it, 409 when taken.
- **Figma first** for the screens it touches.

## Rollout

1. **Usernames** ([ENG-412](https://linear.app/arikkfir/issue/ENG-412)): the column, the migration that gives everyone
   one, sign-up, agent creation, profile and agent settings, the APIs, the Console.
2. **Reviewers by username:** `requires.reviews.reviewers` takes people
   ([ENG-410](https://linear.app/arikkfir/issue/ENG-410)), and reviewers' `agent` reads usernames. Files and
   organization reviewers that name an agent by its old name keep working where that name's username is the migration's;
   the others block, saying so.

## Risks

- **The good names go first.** On an installation with many organizations, one agent holds `security`, and the others
  take `acme-security`. That is the price of one namespace.
- **A freed username can be taken by someone else,** who then is the one a stale file names. Files are checked at the
  push into `main`, and a required reviewer must be able to approve in the repository, which limits what a stranger
  gains.
- **Agent names in files get stricter.** An agent's name under `agents` must now have a username's shape: a `main` file
  naming one with `_`, `.`, `/` or capitals is refused at its next push into `main`, naming the line, until it is
  renamed. The migration gave such an agent the shaped name already, and the renamed file keeps the same agent.
- **Usernames are public** to everyone who can see the principal, as display names are.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| One installation-wide namespace of usernames for people and agents | The owner, 2026-12-14 | Agreed 2026-12-14 |
| `requires.reviews.reviewers` is a list of usernames, people or agents | The owner, 2026-12-14 | Agreed 2026-12-14 |
| Existing people and agents get a username by migration, changeable after | Nobody is locked out or asked at their next sign-in | Agreed 2026-12-14 |
| A username can change, and the old one is free at once | Simple; no table of former names. Rejected: holding old names for a time | Agreed 2026-12-14 |
| Repository agents own usernames like every other agent; their name in `main`'s file is their username | The owner, 2026-12-14: simple and consistent; one name, one principal, everywhere | Agreed 2026-12-14 |
| Sign-up gives a person the suggested username, and the welcome page asks them for theirs | Sign-up has no step before the account exists, and a new step there is a new flow; the welcome page is the first a new person sees | My call while building [ENG-412](https://linear.app/arikkfir/issue/ENG-412), 2026-12-14 |
| Waiting for a required person shows Blocked, naming them; waiting for a running agent review shows Processing | Nothing is running while a person is awaited | Agreed 2026-12-14 |
| Mentions and profile addresses are a follow-up slice ([ENG-413](https://linear.app/arikkfir/issue/ENG-413)) | The owner, 2026-12-14: spun off, in parallel | Agreed 2026-12-14 |

## Open questions

None.

Cobranch is a Kfirs project, created by Arik Kfir.

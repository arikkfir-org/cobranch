# The Cobranch homepage

> **Snapshot.** This design lives in its [homepage page](https://claude.ai/artifact/11fgTCHwdwRzHZi1zungTm), linked with
> Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-06, and synced again once
> Cobranch's shape settles.

**Status**: Agreed 2026-12-06 · Builds on [public access](public-access.md) · Reads through [the
authorizer](principals-and-permissions.md) · Two slices

The root of an installation becomes a page for everyone, signed in or not: the repositories you belong to first, then
the public ones, each group with the most recently pushed on top. Today the root sends a member to one organization and
asks everyone else to sign in, so a public repository is found only by someone who already knows its address.

## Who sees what

**One page at the root for everyone: what you belong to first, then what is public**

![One page at the root for everyone: what you belong to first, then what is public](homepage/viewers.svg)

A signed-in person who is not a member reads exactly what a visitor reads, as everywhere else in Cobranch.

- **One address, three viewers.** The root shows the same page to everyone; what differs is the first block and which
  repositories fill it.
- **Members first.** "Your repositories" lists every repository you read through a grant of your own: one in an
  organization you belong to, or one you were added to alone.
- **Then what is public.** Public repositories of public organizations that hold at least one push, without those
  already listed as yours.
- **Never more than a visitor reads.** A row shows the organization and repository names, the description, the
  visibility tag and the latest push. No spend, no settings, no members, no counts of private things.
- **Public access off.** A signed-out visitor is asked to sign in, as today; a member sees only "Your repositories".

## The order

**The order: yours before public, and within each, the most recently pushed first**

![The order: yours before public, and within each, the most recently pushed first](homepage/ranking.svg)

No stars, follows or tuned scores: the order is one a person can predict, and it needs nothing Cobranch does not already
store.

| Rule | Why |
| --- | --- |
| Yours before public | What you work on is what you most likely came for |
| Newest push first, within each group | Active projects are the ones worth opening; it is a fact Cobranch already stores |
| Then by organization slug and repository slug | A stable order for repositories pushed to at one moment, and for your own never pushed to |

## The screen

**The screen: a list, not a dashboard**

![The screen: a list, not a dashboard](homepage/screen.svg)

A sketch of the layout; the Figma screens are the source for how it looks.

- **Signed out:** one line saying what Cobranch is, under the top bar's Sign in. No marketing page: cobranch.dev is
  that.
- **Signed in, member of nothing:** the links to create or ask to join an organization (today's welcome page, which
  stays at `/new`), above the public repositories.
- **Nothing to show:** an empty state per group; a signed-out visitor of an installation with nothing public is asked to
  sign in.
- **12 rows per group**, then Show more.
- **A row** names the repository as `organization/repository`, each part a link to its page, over its description, with
  its visibility tag and its last push.
- **The shell** is every page's: a member keeps the sidebar of the organization they opened last, a viewer in none has
  the link to create or join one there, and a signed-out visitor has the mark alone.
- **In Figma:** Home · Visitor, Home · Member, Home · Member of nothing and Home · Empty, light and dark, on the [design
  system](design-system.md)'s Screens page.
- **Getting here:** the Cobranch mark, at the top of the sidebar, opens the root. A member who opens the root lands here
  rather than in the organization they last used; the organization switcher is unchanged.

## The read

**One read: the Console asks for the home list, and the API answers both groups**

![One read: the Console asks for the home list, and the API answers both groups](homepage/read.svg)

A signed-out request counts against the visitor limits like any other; the page answers nothing where public access is
off.

- **`GET /v1/home`**, open to visitors, answers `yours` and `public`: lists of
  `{organization: {slug, name}, repository: {slug, name, description, visibility}, pushedAt}`, each with an opaque
  cursor (`?yoursAfter=`, `?publicAfter=`). GraphQL gets the same as `home`.
- **Yours** goes through the authorizer, organization by organization, as the repositories list does today: no new way
  to read grants.
- **Public** is the one read that spans organizations. It selects only rows whose organization and repository are both
  public, and only the columns above, so it reads nothing a visitor could not read by opening each organization in turn.
- **Limits:** a signed-out request draws from the visitor's per-address limit like any other request.
- **As the other reads:** it answers an `ETag` and takes `If-None-Match`; a value that isn't a cursor of that group is
  400 `cursor.invalid`; a cursor isn't signed, since it only names where a page starts among rows the viewer reads
  anyway. REST also answers `Link`: each group's next page, `rel="next"`, titled `yours` or `public`.
- **API keys:** a key gets an empty `yours`, which follows a person's memberships, and the public group.

## Decisions

| # | Decision | Rejected |
| --- | --- | --- |
| H1 | The root is the home for everyone | A separate `/explore`: two pages where one does, and the root would still dead-end for visitors |
| H2 | Order by membership, then latest push | Stars, follows, trending or personal scores: each needs new data and new features nobody asked for |
| H3 | Repositories only | Organizations, people, activity feeds, search (search is its own discussion) |
| H4 | One endpoint for the page | Having the Console call every organization: a visitor has no list of organizations to start from |
| H5 | Paging, 12 per group | An endless list: the page must stay cheap for an anonymous request |
| H6 | The public group leaves out repositories never pushed to (a repository can't be archived, only its branches) | Showing them last: an empty project is no recommendation. Your own still show under yours, empty or not |

## Security and failure modes

| What could go wrong | What holds it |
| --- | --- |
| The public read returns a private repository | Its one query keeps to rows whose `repositories.public` and `organizations.public` are both true, of organizations not being deleted, and selects only the row's columns; tests on PostgreSQL and through both APIs fail a row or a field more |
| A `public` column is stale | The triggers of [public access](public-access.md#three-layers) keep both columns with the grants and the installation's setting, in the transaction that changes them |
| Public access is turned off | Both columns turn false, so the public group is empty on the next request; a signed-out request gets 401, and a member still gets their own |
| A member sees another's private repository | Yours asks the authorizer per organization for what the viewer's own grants read; a visitor has no grants of their own |
| An anonymous caller reads the list in a loop | The visitor's per-address limit, as for every visitor's read |
| A hand-written cursor | It only names where a page starts among rows the viewer reads anyway, so it isn't signed; a value that isn't a cursor of its group is refused |

## Rollout

No migration and no setting. The endpoint ships first and nothing calls it until the Console's page does; each slice is
reverted by reverting its pull request. No manual step.

## Slices

| Slice | What it delivers |
| --- | --- |
| 1 · The home list | `GET /v1/home` and GraphQL `home`, with the cross-organization public read, tests that a visitor and a non-member get only public rows, and that a member's private repositories show only to them |
| 2 · The home page | The Figma screens (visitor, member, member of nothing, empty; light and dark), then the Console page at the root, the top bar's link to it, and the router no longer sending a member to an organization |

## Open questions

None: the owner decided the one there was, as H6.

Cobranch is a Kfirs project, created by Arik Kfir.

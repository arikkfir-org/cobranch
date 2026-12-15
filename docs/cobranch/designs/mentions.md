# Cobranch mentions and profile addresses

> **Snapshot.** This design lives in its [mentions page](https://claude.ai/artifact/DgBkWwBznGp5MC6a28hK51), linked with
> Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-15, and synced again once
> Cobranch's shape settles.

**Status**: Agreed 2026-12-15 · Builds on [usernames](usernames.md) ·
[ENG-413](https://linear.app/arikkfir/issue/ENG-413), with [ENG-414](https://linear.app/arikkfir/issue/ENG-414)

Writing @username in a message, comment, review or description names that person or agent, shown as they are everywhere
in the Console. Every username has an address, /@username: an agent’s page, or a person’s.

## Scope

Usernames are live ([usernames](usernames.md)): every person and every agent has one, and the Console shows each as its
avatar and name, linked, with a card. [ENG-413](https://linear.app/arikkfir/issue/ENG-413) asks for the rest: writing
`@username` names that person or agent, and a username has an address that shows who holds it.

**Write @dana; read Dana, linked to their address**

![Write @dana; read Dana, linked to their address](mentions/overview.svg)

The text keeps @dana; what readers see follows the username as it is when they read.

- **In scope:** mentions in the messages and comments of every chat, in reviews and in the descriptions of issues and
  branches; the `@` menu where those are written; the address `/@username`, which for a person is their page
  ([ENG-414](https://linear.app/arikkfir/issue/ENG-414)), and every person's avatar and name linking to it.
- **Out of scope:** telling a mentioned person (Cobranch has no notifications yet; that is a slice of its own); mentions
  in a repository's files and in artifacts, which are documents, as on GitHub. A mention asks no agent: asking stays
  explicit, as [conversations](conversations.md) has it.

## A mention

- **Written** as `@` and a username at the start of a word, in any case (`@Dana` is `@dana`): not inside a word
  (`dana@example.com` is an email), a link, inline code or a code block.
- **Names** a member of the text's organization or one of its agents, an organization's or a repository's. Any other
  username stays as written, so a text never says who holds a name outside the organization, nor whether anyone does.
- **Shows** as every person and agent shows in the Console: its avatar and name, a link to its address, opening its card
  on hover or focus. The stored text keeps `@dana`, which the API returns as written; the rendered HTML carries the
  mention.
- **Resolved when read.** A rename shows at once; an old `@name` then names whoever in the organization holds it now, or
  nobody.
- **Read by everyone who reads the text,** visitors to a public repository included: they already read the names of the
  organization's members and agents ([public access](public-access.md#who-sees-what)).
- **Can't be forged.** The server finds mentions in the text of the HTML it has already sanitized, outside links and
  code, so a writer's own HTML can't make something look like one.

**A mention is found after sanitizing, and names only the organization’s people and agents**

![A mention is found after sanitizing, and names only the organization’s people and agents](mentions/render.svg)

A username held outside the organization, or by nobody, reads the same: as written.

## Writing one

- **The `@` menu.** Typing `@` at the start of a word, in a chat's composer, a reply, a review or a description, opens a
  menu of the organization's people and agents, narrowed as the username or name is typed. Picking one writes
  `@username `.
- **In a chat, picking an agent also asks it,** as `@` does today, when the writer may ask agents (`agents.assign`);
  picking a person writes the mention alone. Ask stays beside the composer.
- **Typing it out works too:** the menu only helps; what is written is what counts.

## A username's address

**Following /@dana**

![Following /@dana](mentions/address.svg)

The viewer sees the holder when they read an organization it belongs to, or it is them.

- **`/@username`** in the Console, such as `/@dana`. No organization's slug holds `@`, so the address takes no path from
  them.
- **An agent's** address opens its page in its organization.
- **A person's** address is their page ([ENG-414](https://linear.app/arikkfir/issue/ENG-414)): their avatar, name and
  username, and the organizations the viewer reads that they are a member of. Every person's avatar and name in the
  Console link there, as an agent's link to its page.
- **Who it shows to:** a signed-in viewer sees who holds a username when they read an organization the holder belongs to
  (a person as a member, an agent as its own), and always sees themselves. Anyone else, and a username nobody holds,
  gets the same answer, "No one goes by @name here", so the address never says that a name is held. A visitor is asked
  to sign in, as on every page outside a public organization.
- **API:** REST `GET /v1/principals/{username}` answers the holder as the address shows it (ID, kind, username, display
  name, and the organizations it belongs to that the viewer reads: a person's memberships, an agent's own), or 404
  `principal.not_found`; GraphQL `Query.principal(username)`; MCP tool `get_principal`.

## Rollout

1. **Backend:** mentions in the renderer, the organization's lookup of usernames, `GET /v1/principals/{username}`,
   GraphQL and MCP. Part of [ENG-413](https://linear.app/arikkfir/issue/ENG-413).
2. **Console,** Figma first, light and dark: mentions drawn in rendered text, the `@` menu, the address and a person's
   page, people's avatars and names linking to it. Closes [ENG-413](https://linear.app/arikkfir/issue/ENG-413) and
   [ENG-414](https://linear.app/arikkfir/issue/ENG-414).

No migration beyond one lookup function; nothing to set up.

## Risks

- **A rename breaks old mentions.** They name nobody, or whoever in the organization takes the name next. GitHub has the
  same; the alternative, storing who was meant at write time, needs a table and a rule for edits.
- **Rendering reads the organization's people.** One small query per rendered text that has a `@` candidate, by its
  usernames; a text without one costs nothing.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| A mention shows as people and agents do everywhere: avatar and name, linked, with its card | The owner's rule, 2026-12-14: always avatar and name | Agreed 2026-12-15 |
| A mention names only the text's organization's members and agents | Usernames are installation-wide; a text must not say who holds a name elsewhere | Agreed 2026-12-15 |
| Resolved when read, not stored | No table; renames show at once. Rejected: storing who was meant at write time | Agreed 2026-12-15 |
| Mentions tell nobody | Cobranch has no notifications; telling people is its own slice | Agreed 2026-12-15 |
| A person's address is their page, which closes [ENG-414](https://linear.app/arikkfir/issue/ENG-414) too | The address must show who a person is, which is the page [ENG-414](https://linear.app/arikkfir/issue/ENG-414) asks for: one page, not two | Agreed 2026-12-15 |
| The address is `/@username` | No organization slug holds `@`; one path for people and agents. Rejected: `/users/dana`, a reserved slug and a second path for agents | Agreed 2026-12-15 |

## Open questions

None.

Cobranch is a Kfirs project, created by Arik Kfir.

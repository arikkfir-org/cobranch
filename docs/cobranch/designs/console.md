# The Cobranch Console’s files

> **Snapshot.** This design lives in its [Console page](https://claude.ai/artifact/YDmfu6vfypwS1HfsVi1CSh), linked with
> Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-11-05, and synced again once
> Cobranch's shape settles.

**Status**: Proposed 2026-11-05 · [ENG-246](https://linear.app/arikkfir/issue/ENG-246) ·
[ENG-252](https://linear.app/arikkfir/issue/ENG-252) · [ENG-255](https://linear.app/arikkfir/issue/ENG-255) ·
[ENG-258](https://linear.app/arikkfir/issue/ENG-258) · [ENG-282](https://linear.app/arikkfir/issue/ENG-282) · [ENG-285](https://linear.app/arikkfir/issue/ENG-285) · [ENG-342](https://linear.app/arikkfir/issue/ENG-342) · Restructures the Console of [the
architecture](architecture.md#components), [code browsing](code-browsing.md) and every page since · Served as before:
Caddy, no build step · Built by [ENG-246](https://linear.app/arikkfir/issue/ENG-246), its first load sped up by
[ENG-252](https://linear.app/arikkfir/issue/ENG-252), its app shell drawn by
[ENG-255](https://linear.app/arikkfir/issue/ENG-255), a repository’s tabs by
[ENG-258](https://linear.app/arikkfir/issue/ENG-258), its live pages by [ENG-282](https://linear.app/arikkfir/issue/ENG-282) and the slices after it

The Console was one 3,700-line index.html: its styles, router and every page in one file, which every slice that touched
a page changed, so their pull requests conflicted and fell out of the merge queue. It becomes a shell and native ES
modules, one per page, which the Console finds by their files’ names rather than through a list, each with its
stylesheet beside it. A slice that adds a page adds files; two such slices merge in either order. Nothing the Console
does changes. Every page then draws in one app shell, the design system’s frame, from what its module exports: its place
in the sidebar, its breadcrumbs and its conversation.

## Scope

How the Console's code is laid out in files, so slices that build pages in parallel stop conflicting
([ENG-246](https://linear.app/arikkfir/issue/ENG-246)), and how a load asks for them all at once
([ENG-252](https://linear.app/arikkfir/issue/ENG-252)). Since 2026-11-02 01:40Z five approved, green pull requests fell
out of the merge queue on conflicts in `web/console/public/index.html`, the one file that held the Console's styles,
router and every page. This design splits that file without changing what the Console does: same routes, same pages,
same look, same page views. Only how a load asks for its files changes: the page names them all, so they are asked for
at once.

It also sets out the app shell every page draws in ([ENG-255](https://linear.app/arikkfir/issue/ENG-255)), the frame of
the design system's Figma file: a sidebar of the organization's places, a top bar with the breadcrumbs, the conversation
toggle and the user menu, a content area that scrolls on its own, and one conversation pane whose subject follows the
page. Each page module says what the shell shows for it, so the shell holds no list of pages either.

**A shell, shared modules, and a module per page that the Console finds by its file’s name**

![A shell, shared modules, and a module per page that the Console finds by its file’s name](console/files.svg)

Native ES modules, as browsers load them: no bundler, no build step, and the image still copies `public/` as it is,
beside Mermaid's own built modules, which it takes from npm at the version `package-lock.json` pins and serves under
`assets/vendor/mermaid/` ([Mermaid diagrams](mermaid-diagrams.md)); the script of the frame Mermaid runs in is in
`frames/`, which the shell doesn't list, so no page loads it, or Mermaid, before a diagram asks. A
new page is a new file in `pages/org/` or `pages/repo/`, with its stylesheet beside it when it has styles of its own.

| Path under `web/console/public/` | Holds |
| --- | --- |
| `index.html` | The shell: a `<div id="app">`, the configuration and every file's name, which Caddy writes in, and a bootstrap that asks for every file and the viewer at once, imports its release's `console.js`, and loads again when it fails |
| `assets/console.js` | `start`: the configuration, the viewer, their organizations, every page's module and stylesheet, then the first route |
| `assets/console.css` | What every page shares: its elements and layout, on the design system's tokens (`tokens.css`, generated from its Figma file), in its typefaces (`fonts.css`, the files in `fonts/`) |
| `assets/components.css` | The design system's components, one class for each, which pages compose |
| `assets/lib/` | The router, the app shell (`layout.js`, `sidebar.js`, `pane.js`, `menu.js`, `shell.css`), the frames of an organization and a repository, the shared state, the API client, and the parts several pages draw (code, diffs, chats, reviews, runs, issues' badges, dialogs), each with its stylesheet when it has one |
| `assets/pages/` | The Console's own pages: `sign-in.js`, `welcome.js`, `authorize.js` (the consent page an app sends a person to, at `/authorize/<request>`) and `home.js` (the root, for everyone: the [homepage](homepage.md)), which the router names, and every other module with a default export, which draws in the app shell at `/<part>` (`settings.js`: Account and Preferences; `help.js`; `connect.js`: `/connect/github`, where GitHub sends whoever added a mirror on GitHub back) |
| `assets/pages/org/` | An organization's pages, `<part>.js` for `/acme/<part>/…`; `index.js` its home |
| `assets/pages/repo/` | A repository's pages, `<part>.js` for `/acme/website/<part>/…`; `index.js` its branches |

## A load

**A load: the shell with its configuration and files’ names, every file of its release at once with the viewer, then the
route**

![A load: the shell with its configuration and files’ names, every file of its release at once with the viewer, then the route](console/boot.svg)

Before a signed-in viewer’s first page draws, three requests wait on each other: the shell, then every file with the
viewer, then the viewer’s organizations. The single page waited for four (itself, config.json, the viewer, their
organizations), and the modules before [ENG-252](https://linear.app/arikkfir/issue/ENG-252) for about ten, each round of
imports found only once the round before arrived. A load takes every file from one release: a server serves only its own
release’s, so a load that reaches another fails whole and starts again, instead of running two releases’ modules
together. One that still fails shows “The Console couldn’t load” instead of half a Console. Navigating within the
Console loads no more modules: every page’s is already in.

- **The shell comes with what the Console would ask for first.** Caddy writes into it, as JSON, what `config.json` holds
  and the names of the files in `assets/`, `lib/`, `pages/`, `pages/org/`, `pages/repo/`, each tabbed page's directory
  (`pages/org/settings/`, `pages/org/agents/`, `pages/repo/settings/`) and `fonts/` (its `templates`,
  at request time: no build step). The shell then asks for every module (`modulepreload`), stylesheet (`preload`) and
  the Latin part of each typeface (`preload` as a font, the part every page draws with), and for the viewer from the
  REST API, all at once, before it imports `console.js`: no import waits for the module that names it to
  arrive. Measured at 200 ms of added latency over HTTP/2, a signed-out load drew in 0.76 s, against 2.2 s for the
  modules before and 0.89 s for the single page; a repository's page as its owner in 1.19 s, against 2.41 s and 1.29 s.
  At 500 ms, 1.7 s against 5.2 s and 2.1 s.
- **The root comes from the configuration.** An operator may mount the Console at a prefix, which its route strips:
  `consoleURL`'s path is then the root every module and link starts from, as the pages' links already did.
- **So does the release.** The configuration names the release of the server that answered (`COBRANCH_RELEASE`, which
  the chart sets to the image's tag), and the shell imports `assets/@<release>/console.js`; every module and stylesheet
  resolves from there, so one load takes them all under that path. A server serves only its own release's: while a
  rollout runs two releases behind one Service, a request that reaches the other release's server answers 404 instead of
  a file that doesn't fit the rest. The shell then loads the Console again, after 1 s, 3 s and 9 s, and after the third
  says the Console couldn't load. A failed try moves the browser to a path it never asked for (`@<release>~1/`, then
  `~2/`), which its later loads keep, so a path that failed, and whatever a browser cached for it, is never asked for
  again. A rollout surges one server at a time, so a load rarely meets both releases, and one that does starts over
  whole.
- **Every page's module loads at the start,** not when first opened. The frames need every page's `nav` and `allowed` to
  draw the nav and the tabs, and a session then runs one release's modules throughout: a release can't land between two
  pages of one visit. The cost is about sixty small requests on every load, over one connection, all asked for at once,
  which later loads answer with 304s.
- **Caching: `Cache-Control: no-cache` on every file,** the shell included. A browser checks each file again before it
  uses it, so a release reaches it on its next load, every module at once. The release's path keeps a load to one
  release; it doesn't let browsers keep files longer, which would need content-hashed names and a build step to rewrite
  every import.
- **Under `/assets/`,** which `orgs.ReservedSlugs` already keeps from every organization. A file missing there answers
  404, never the shell, so a missing module fails loudly instead of loading HTML as JavaScript.

## Finding pages

**The router: a path’s parts pick its page, from the modules the directories hold**

![The router: a path’s parts pick its page, from the modules the directories hold](console/routing.svg)

A third part that names no module draws nothing new: the repository’s root, as an unknown tab always did. The Console’s
own paths are the organization slugs no organization may take. A visitor, signed out or a member of other organizations only, holds `org.view` alone at a public organization, so a page that reads more of it says so in its `allowed`; signed out, an organization that answers 401 or 404 shows sign-in, since the browser may be a member’s.

- **No list of pages.** Caddy writes the names of the files in `pages/org/` and `pages/repo/` into the shell, and
  `lib/assets.js` imports each `.js` there; a file's name is the route's part that opens it. A new page is a new file,
  and nothing else in the Console changes. No directory is listed over HTTP.
- **Rejected: a registry module,** one import a line: two slices that add pages insert at the same place, the end, and
  conflict, the failure this design removes. **Rejected: importing `pages/org/<part>.js` on demand:** most second parts
  are repositories, each of which would cost a 404 first, and the nav must know every page before any is opened.
  **Rejected: a manifest written when the image builds:** a build step the Console doesn't have. **Rejected: asking
  Caddy for each directory's listing** (`file_server browse`, as [ENG-246](https://linear.app/arikkfir/issue/ENG-246)
  first did): the listings waited for `console.js` and its imports, and the pages for the listings, about ten requests
  in a row before the first page drew.
- **The Console's own pages are files too.** A module of `pages/` with a default export draws in the app shell at
  `/<part>`, as an organization's page does at `/acme/<part>`: Settings and Help so far. Only sign-in, welcome and authorize stay
  named in the router, since they draw outside the shell, and the home, since it has the root and no part of its own. Their paths are among the slugs no organization may take,
  which a test holds. A username's address, `/@username` ([ENG-413](https://linear.app/arikkfir/issue/ENG-413)), is named
  there too: it draws a person's page in the shell (`pages/person.js`, without a default export) and claims no slug,
  since none starts with `@`.
- **Visitors reach an organization’s pages** ([ENG-342](https://linear.app/arikkfir/issue/ENG-342)). A viewer without `org.read` at an organization visits it, signed out or not: its Repositories are their home and the only place in the sidebar, nothing that writes draws, and signed out, Sign in replaces the avatar, returning to the page, and a static row the organization switcher. Signed out, every path that names an organization goes on to it, and the organization’s answer decides: a public one draws, and 401 or 404 shows sign-in. A visitor reads code only while a live branch reaches it, so an archived branch whose head none reaches shows its Files changed empty, saying its changes aren’t public, where the API answers its diff 404; a commit the visitor can't read shows as its SHA alone, unlinked, in that branch's Environment tab and on a run's page, and a link that reaches its page anyway, as the Jobs table's may, finds No public commit there rather than No commit.
- **A page's tabs are files too.** A page whose views are tabs keeps them in a directory of its own name:
  `pages/org/settings/` holds Settings' General (`index.js`, at `/acme/settings`), Members, Roles, API keys,
  Agents, Secrets, Webhooks, Publication, Models and Usage, each at `/acme/settings/<file>`, `pages/org/agents/` the Agents page's Agents,
  Activity and Quotas, and `pages/repo/settings/` a repository's Settings' General, Access, Secrets, Mirrors, Webhooks and Publication, at
  `/acme/website/settings` and `/acme/website/settings/<file>`. The shell names each such directory, one entry in `index.html` (a new tabbed page adds its own), and Caddy writes its files'
  names in beside the others; `lib/tabs.js` draws the tab bar from the modules' `tab` (`{ label, order }`),
  `allowed` and `count`, and keeps it hidden until its counts were read once (or 5 s at most, when a read stalls), so it draws once, with them in place;
  later bars draw at once with the counts read last, and read them again. A slice that adds a tab adds a file there, and no organization slug: the old addresses of
  Members, Roles, API keys and Secrets (`/acme/members`) stay files of `pages/org/` that open their tab, as a
  repository's Access and Secrets (`/acme/website/access`) do of `pages/repo/`.
  **Rejected: each tab a page `under` Settings** (`pages/org/members.js`): every new tab would take an organization
  slug, and a tab named like a page of the organization, such as Agents, would clash with it (`/acme/agents`).

## The app shell

**The app shell: each part of the frame drawn from what the page’s module exports**

![The app shell: each part of the frame drawn from what the page’s module exports](console/shell.svg)

The shell names no page: a new page that exports `nav` takes its place in the sidebar, or a tab of the page it is
`under`, and one that exports `subject` gives the pane its conversation. Below 1100px the pane opens over the content;
at a phone’s width the sidebar goes off-canvas. Wider, the viewer may fold the sidebar to its rail of icons, and the browser keeps that in `cobranch.sidebar`. A section's `nav.workingTone` names the tone of its Working dot on the rail (Agents' is `ai`; the rest default to `info`). Each repository in the sidebar shows a small icon after its status dot: a globe when it is public, a building when internal, a lock when private. A repository's leading icon is the one its organization's default model picked from its README, or the folder glyph until one is picked ([repository icons](repository-icons.md)).

- **Everything in the shell comes from the page modules.** The sidebar lists the organization's pages whose `nav` places
  them there, in `nav.order`; a page whose `nav` names another page it is `under` is a tab of that page, and Settings draws its tabs from its own directory; `place: "foot"` puts Settings at the sidebar's foot. A page
  with `nav.items` is a section, which shows five sub items: those the viewer opened last in this browser, as the
  section's items have them now, then its own newest. A page that shows one of them (an issue, an agent)
  puts it first. A section whose `nav` names a `windowItemCount` shows its items in their own order instead, that many
  around the one the page shows, which it highlights in place, with a More... row at either end beyond which there
  are more: Repositories shows its repositories in alphabetical order, 10 at a time. Until every section has its items, a page
  load keeps the sidebar's places hidden (5 s at most, when a read stalls), so they draw once, as they are, never one set of items and then another.
- **Moving between pages draws once** (`lib/swap.js`): the page shown stays until the next one has drawn into its main element (5 s at most), then the next one, heading and all, takes its place at once, so neither moving between pages nor between a page's tabs shows the content blank, or a tab bar the two share gone and back. Every count beside a tab (Settings' and Agents' tabs, a repository's, a branch's and an archived branch's) draws through `countTabs` (`lib/tabs.js`): at once as it was read last, and on a first read with its bar or heading hidden until the counts arrive (5 s at most), as a repository's mirror tag does; a commit's page draws once its jobs are counted.
- **A move to another page shows it was taken** (`lib/progress.js`, Figma `App/Page progress`): while the next page loads, a 2px line on `action/primary/bg` grows from the left along the top of the window toward 90% of its width, and goes the moment the next page shows; the page shown stays as it is meanwhile. It starts with every move inside the Console (a link, a tab, Back) and shows only after 100 ms, so a page that shows sooner draws none; the Console's first load has the browser's own. With reduced motion it shows whole, without growing.
- **A branch's name comes with Copy branch name** (`copyBranchName` in `lib/code.js`, Figma's Ghost Small Icon button with icon/copy, [ENG-448](https://linear.app/arikkfir/issue/ENG-448)). The button sits right after the name and copies it. It shows wherever a page shows a branch as a name: the branch's and the archived branch's page titles and the last of their breadcrumbs, Branch and Archived branch rows (a repository's branches, Needs your attention, an issue's branches), a Commit row, a commit's, a run's and a delivery's meta line, an environment's card and row, the rows of a repository's Environments card, the Branch column of the issues and Jobs tables, and a task's or an artifact's Branch fact. It does not show in sentences, menus, the ref picker or a blamed run. In a row or a meta line it is as tall as the line's text, so the line doesn't grow.
- **The top bar** draws the page's `crumbs` after the organization's (and the repository's), the last one in mono; then
  the pane's toggle and the avatar menu: Account, Theme (Light, Dark, System), Preferences and Log out. ⌘J on a Mac, Ctrl+J elsewhere, opens and closes the pane on any page that has one, from its own composer too (`lib/shortcuts.js`), and the toggle's title says so.
- **⌘Enter sends what a text area holds** (`sendForm` in `lib/shortcuts.js`, [ENG-575](https://linear.app/arikkfir/issue/ENG-575)): ⌘Enter on a Mac, Ctrl+Enter elsewhere, in any text area of a form submits the form as its submit button would, through `requestSubmit` with that button, so the form's checks and its handler run; one listener on the window answers for every page. Enter alone still breaks a line. The key does nothing while the button is disabled (the form is sending), while a required text area holds only blanks, or where the text area answers it first: the chat's composer and its replies send on Enter, ⌘Enter too, and an open @ menu picks with it. Once a text area takes the focus, the button says the key in its title and `aria-keyshortcuts`, unless it has a title of its own.
- **The pane** shows the page's `subject`: the branch's chat on a branch and its commits, files, changes, runs and
  environments; an issue's comments on the issue; on an agent's page and its tasks' pages, the viewer's conversation with the agent;
  otherwise the viewer's own conversation about the repository or the organization, private to them. A
  thread on lines of a file shows them above its messages, with Resolved beside them, or Outdated once the branch no longer shows them as they were (it has no `position`, or one that says `changed`, [reviews](reviews.md#where-a-threads-lines-are-now)); a resolved thread
  folds into one row until Show opens it; a deleted branch's conversation stays, read-only; and while the pane can't
  follow, a banner says it is reconnecting. A subject is an object or a promise of one, so a file's page can ask which
  branch its ref is first. Following, the pane changes subject as the viewer moves; Pinned, it keeps the one it shows.
  A viewer who may assign tasks asks an agent from the composer or a reply, with Ask or by typing @, and an artifact an
  agent generates shows as a card under the message that names it ([conversations](conversations.md#the-console)).
  A visitor’s pane shows only the subjects of the pages that say visitors see them, a branch’s chat and an issue’s comments, read-only: no composer, no mode menu, no agents to ask, and a note on who writes there; empty, a branch’s chat says what shows there rather than asking them to start a thread.
- **Narrow screens:** below 1100px the pane opens over the content instead of beside it, with a close button of its own;
  at a phone's width the sidebar goes off-canvas behind a menu button and opens over a scrim, and a page's header stacks
  its actions under its title.
- **Rejected: a page draws its own heading and chat,** as before: every page repeated the frame, and the chat moved with
  every page's layout. **Rejected: the shell names the sections** (Issues, Repositories, Agents): the list every new
  section would edit.

## A page's module

**What a page module exports: its page, and what its frame needs before drawing it**

![What a page module exports: its page, and what its frame needs before drawing it](console/contract.svg)

An organization’s page exports the same, but `under` and `accepts`: its route is `/acme/<part>/…`, and its module reads
the rest of the path itself. Every export but `default` is optional. A tab's module (`pages/org/settings/<tab>.js`)
exports `default`, `tab`, `allowed`, `count` and `view`; its `default` draws into the page's main element and fills
`actions`, the heading's slot for the tab's own buttons.

| Export | Of | Means | Without it |
| --- | --- | --- | --- |
| `default(ctx)` | Both | Draws the page: an organization's into the frame's main element, a repository's as the sections under its tabs | Required |
| `nav` | Both | `{ label, order }`: its link in the sidebar or the repository's tabs, sorted by `order`. An organization's page adds `icon`; `items({ org, can })`, its section's sub items (`{ items, count, whole }`); `windowItemCount`, how many of them its section shows around the one the page shows, in their own order; `under`, the page whose tab it is, with `tab` the parent's own tab's label and `description` the heading's line; and `place: "foot"` | No link; opened from other pages |
| `crumbs` | Both | Its breadcrumbs after the organization's and the repository's: a list of `{ label, href }`, or a function of what the page shows that returns one | Only the organization's and the repository's |
| `subject(ctx)` | Both | The conversation the pane shows: `{ key, title, scope, chat, … }`, or a promise of one | The organization's, or the repository's |
| `heading` | Both | A repository's: whether the repository's heading and tabs draw above it, or a function of the rest of the path. An organization's: a function of `{ org, can, sub, rest, root }` that returns the page's heading, its tab bar included, whose actions slot the page's tab fills | A repository's draw; an organization's page has the heading of its tabs, or none |
| `tab` | Tab | `{ label, order }`: its tab in its page's tab bar | Not a tab |
| `count(ctx)` | Tab | A promise of the number its tab shows | No number |
| `allowed(can, …)` | Both | Whether the viewer may open it, from the permissions they hold there: an organization's page is given the part of the path after its own too (`allowed(can, sub)`), a repository's the permissions held at its organization (`allowed(can, orgCan)`). A visitor holds `org.view` alone at the organization, so a page that reads more of it asks for `org.read` | Anyone who reads the organization or repository, a visitor included |
| `visitorsSeeSubject` | Both | Whether a visitor's pane shows its `subject`, read-only: a branch's chat, an issue's comments | A visitor has no pane |
| `view` | Both | The name its page views report, or a function of the rest of the path that returns one | `organization.<part>` or `repository.<part>` |
| `under` | Repository | The tab it lights, as a file lights Files (`"tree"`) and a commit Branches (`""`) | Its own tab |
| `count(ctx)` | Repository | The number its tab shows beside its label, or a promise of one: Branches counts the branches besides main | No number |
| `accepts(rest)` | Repository | Which rests of the path it shows; any other sends the viewer to the repository's root | Every rest |

## Styles

**One cascade on every load: the stylesheets are linked in a fixed order**

![One cascade on every load: the stylesheets are linked in a fixed order](console/styles.svg)

Every stylesheet styles the whole Console, as the one `<style>` did: a page’s rules name its own classes, so they don’t
reach another page’s elements.

- **A stylesheet beside the module it styles,** of the same name, linked by `lib/assets.js` before the first page draws,
  so no page shows unstyled. `console.css` keeps what more than one page uses.
- **One cascade:** the fixed order, and rules that name their own classes, keep every load the same. The split was
  checked against the single file by comparing every element's computed style on 99 pages, as five demo users, in light
  and dark and at a phone's width: all the same.

## Adding a page

**What a slice that adds a page writes: new files, and one line where a list must name it**

![What a slice that adds a page writes: new files, and one line where a list must name it](console/adding.svg)

Two slices that add pages touch no file in common, but those lists; one entry a line, they conflict only when both
insert between the same two lines.

- **The reserved slugs stay in Go,** where the REST API refuses a repository named like a page, one a line; a test reads
  `pages/org/` and fails until the two agree. A new slug still needs its migration, as the pages `secrets` and `agents`
  did, to move the repositories that had it.
- **A Console page of its own,** a module of `pages/` with a default export, needs its path among `orgs.ReservedSlugs`;
  a test fails until it is.
- **Page views' names are the API's to accept:** the REST API counts only the names `api/openapi.yaml` lists
  ([monitoring](monitoring.md)), so a page that reports its own name adds it there.

## Live pages

**A page follows the lists it shows, and draws itself again once one changes, here or elsewhere**

```mermaid
sequenceDiagram
    participant Page as Console page
    participant REST as REST server
    participant PG as PostgreSQL
    Page->>REST: GET each list it shows
    REST-->>Page: 200, each list and its ETag
    Page->>REST: each again, ?waitSeconds=15, If-None-Match: its ETag
    REST->>REST: watch the organization on its LISTEN cobranch_changes, then read the list
    Note over PG: elsewhere: another member, an agent or the API changes a row the list shows
    PG-->>REST: NOTIFY naming the row's organization
    REST->>PG: read the list again
    REST-->>Page: 200, the new list and its ETag (or 304 after 15 s without a change)
    Page->>Page: draw again, keeping the filter, then follow anew
```

The project [The Console shows changes as they happen](https://linear.app/arikkfir/project/the-console-shows-changes-as-they-happen-7d571b3040c9)
makes every page live, a group of pages a slice. The organization switcher was first
([live organization lists](sign-in-and-organizations.md#live-organization-lists)), then Settings · Models
([live settings](agents.md#live-settings)), whose pieces every page reuses:

- **One channel.** Triggers notify `cobranch_changes` with the IDs a row belongs to as its transaction commits:
  `notify_changes(columns...)` names the columns that hold them, the organization's (`org_id`) for every table, and
  the repository's (`repo_id`) too for those a repository's pages show (00071, 00074); an environment's object, which
  carries neither, names its environment's (00074); a grant names the organization of what it is on, and a repository
  grant the repository too, and a branch's link to an issue its branch's repository too (00076). A repository's pages
  watch the repository alone. A slice adds its tables'
  triggers in its own migration. Every REST server listens once, and wakes the requests that follow those IDs.
- **A list waits on its ETag.** A list a page follows carries a strong ETag and, with `If-None-Match` and `waitSeconds` (at
  most 15 seconds), answers once it differs, or 304 (`rest/lists.go`: `readList`). Each ask reads the list first, so a
  change no trigger names, a person's new display name, shows within one wait. Each read checks the viewer's
  permission again, so a viewer who loses it stops following.
- **A page follows with `followLists`** (`lib/live.js`): one follower a page, abandoned once the Console draws another
  page or the page draws itself again; a tab out of sight stops asking until it shows. It starts a task after it is
  called, once the draw has put the page's elements in place, so a part a page awaits (an issue list) may follow what
  it read before it shows. `keepingFilter` keeps what the viewer typed in the page's filter, and its focus, across the
  draw, and `drawAgain` tries a draw that fails again, leaving the page as it was meanwhile.
- **One draw a burst.** A push changes a repository's lists several times within a moment: the branch, then each change of its status. A follower tells its page of a change a quarter of a second after it (`changeSettled` in `lib/listchange.js`), and the one draw then reads every list as it is ([ENG-546](https://linear.app/arikkfir/issue/ENG-546)). Measured in Chrome on a list that changes three times within 100 ms: three draws before, one after.
- **A draw keeps what the viewer did to the page.** A page draws itself again whole, with new elements, and the shell puts them in place of those shown in one step (`replaceKeeping` in `lib/keepstate.js`, which `frame` in `lib/layout.js` makes every page's `main.replaceChildren`). It carries over what the new elements would lose: a part's scroll, the page's scroll, the focus, and a frame of the same document (a rendered README, a description), which stays in the page where the browser can move it without loading it again (`moveBefore`) and loads again elsewhere. Elements pair across the two draws by `data-key` or `id` where they have one, and otherwise by name, class and place, as long as both draws hold as many of that name and class: where one was added or removed, a row of a list or a banner above a section, place no longer tells which is which, so those pair with none and what they held is lost, not given to another. No page sets `data-key` today; a list whose rows hold something worth keeping across a row added gives them one. An element a page marks `data-keep` stays as a frame does. Measured in Chrome over three draws of a page with a scrolled list, a frame and a focused button: before, the frame loaded again three times and the list's scroll and the focus were lost three times; after, none.
- **Why not keep the old elements that look the same.** Each draw's handlers know the elements and the data of that draw: a filter holds its rows, a list's follower asks whether its own table is still in the page, a button saves with the version it was drawn with. A page of some old elements and some new would filter, follow or save the wrong ones, so only a frame, which holds no handler of the draw's, stays.
- **A start that fails shows once it has failed for ten minutes** ([ENG-493](https://linear.app/arikkfir/issue/ENG-493), [a start that fails](jobs.md#a-start-that-fails)). `cantStart` in `lib/format.js` says whether a run, a delivery or a root is stalled, and `cantStartText` what its warning says: the step that failed, how many tries since when, and the next try; or, of a running run's or root's pod the cluster hasn't started ([a pod the cluster doesn't start](jobs.md#a-pod-the-cluster-doesnt-start)), what it waits for, since when, and when it fails if it still waits. A run's page and a delivery's page show it as a Banner Warning under their line, a delivery's naming each root that can't start; the Jobs table shows Badge/Quiet Warning Can't start in place of Pending, an environment's card the same badge and the step after its queued delivery, and a branch's Jobs row `Can't start yet: …`. Before ten minutes only the run's own line says why it is queued, as it says any other reason, or what its pod waits for beside when it started.
- **A page's own reads go on beside its lists.** A run's page and a delivery's page hold the run's or the delivery's
  stream open (`lib/stream.js`, [live logs](live-logs.md)). Each adds each new line to its log, and closes the stream
  while the tab is hidden. A task's page, and an agent's run's page while its task works, hold the task's transcript
  stream open the same way. They add each new step in place, and draw again only the steps that changed, as a tool's
  call once it answers (`lib/livetranscript.js`).
  That follower is the page's own, kept apart from the one of its lists (`follows` in
  `lib/state.js` keeps one of each kind): the shell following a repository's lists anew, its mirrors' in the heading
  among them, leaves it reading, and the Console drawing another page stops both.
- **A page of one thing sees it go.** An issue's page follows with `gone`: the issue deleted (404) draws the page
  again, which says there is no such issue. The server's follower stops quietly once its read finds the issue gone
  (`live.ErrGone`), and a wait whose follower stopped answers what a read answers then, here a 404.
- **The sidebar follows across pages.** A section's `nav.items` answers the lists its items came from with their ETags,
  and the sidebar waits on them (`watchLists`) whatever page shows, drawing the section's count and items again once
  one changes, until it draws another organization.
- **A draw never loses input.** A page whose editor is open with what the viewer may still change, Roles' editable role
  and Agents' editor, doesn't follow until it closes; Settings · API keys keeps a secret just made on screen across a
  draw. `drawAgain` waits while a dialog or a menu is open, while the viewer writes in one of the page's fields other
  than its filter, or while such a field holds text the viewer hasn't saved (its value differs from the `defaultValue`
  the page drew it with, so a page draws a field's value as its default), and draws once they are done.
- **A repository's pages follow through the shell.** A page of a repository names the lists it read with
  `ctx.follow(path, tag)`, and the shell (`lib/repository.js`) follows them, draws the page's sections again once one
  changes, with the tabs' counts, and shows the route anew once the repository is gone. A list a page names once drawn
  (its filter typed, which reads its first page anew) takes the place of the one it named at that path, and the shell
  follows them anew. A page that shows the first page of a longer list stops following once the viewer reads further,
  which a draw would drop. A page that shows only some of a list names it with `ctx.follow(path, tag, same)`, and
  the shell asks past a change for which `same(data)` answers true, counting the tabs again and drawing nothing
  else: a branch's files follow the repository's branches, and draw again only once their own branch moves
  (`lib/listchange.js`), so a push to another branch, and each change of its status after, leaves the page as it is
  ([ENG-545](https://linear.app/arikkfir/issue/ENG-545)). Settings · General follows the repository itself, and the shell
  shows the route anew once anything that page follows changes, its heading with it.

| Page | Follows | Woken by changes to |
| --- | --- | --- |
| Settings · Models | Model providers, models | `model_providers`, the default model of `organizations`, `agents`, `secrets` |
| Settings · Agents | Agents | `agents`, `grants` |
| Settings · Members | Members; invitations and requests to join, for a viewer who manages members | `memberships`, `grants`, `invitations`, `join_requests` |
| Settings · Roles | Roles, with how many hold each | `roles`, `grants` |
| Settings · API keys | API keys, with their roles and secrets | `principals`, `grants`, `credentials` |
| Settings · Secrets, and a repository's | The secrets, and who reads each | `secrets`, `grants` |
| Settings · Webhooks, and a repository's | The webhooks, and each one's newest delivery | `webhooks`, `webhook_deliveries` |
| A repository's Settings · Mirrors | Its mirrors, where each stands, and each one's plan and history | `mirrors`, `mirror_syncs`, `publication_checks` and `publication_findings` (a public one's wait) |
| Settings · Publication, and a repository's | The newest publication check of the organization's own content, or of the repository, where it stands and what it read, and its findings | `publication_checks`, `publication_findings`, `publication_changes` (what the check read changed since, so it went stale) |
| Settings · Usage | Repositories, Git data and run artifacts against the limits | `repositories`, `packs`, `run_artifacts`, `organization_limits` |
| Overview | Its figures over the period | `memberships`, `repositories`, `agents`, `branches`, `pushes`, `issues`, `agent_tasks`, `task_spend`, `icon_spend`, `job_runs` |
| Activity | Branches that need the viewer, repositories, agents and their tasks at work, what happened | `branches`, `annotations`, `reviews`, `pushes`, `repositories`, `agents`, `agent_tasks`, `deliveries`, `mirrors` (a mirror that drifted or began to fail) |
| Repositories, and the sidebar's | Repositories, each with its branches, main's status, last push and whether a job run or delivery of its runs (its dot pulses), and its icon | `repositories`, `branches`, `annotations`, `pushes`, `grants`, `job_runs`, `deliveries`, `repository_icons` |
| Agents, a repository's Agents, an agent's page, Agents · Activity, and the sidebar's agents | Agents, and their tasks | `agents`, `agent_tasks`, `task_spend`, `grants` |
| Artifacts, and the sidebar's | Artifacts the viewer may list or read | `artifacts`, `grants` |
| Issues, a repository's Issues, and the sidebar's | The first page of issues the filters match, with the tabs' counts | `issues` (a label renamed touches its issues), `agent_tasks`, `branches`, `branch_issues` |
| An issue's page | The issue, its activity and its linked branches; its comments follow in the conversation pane | `issues`, `branch_issues` (a branch linked or unlinked), `agent_tasks` (a task's progress), `branches` |
| A repository's Branches | Its branches, in the API's order | `branches`, `annotations`, `reviews`, `pushes` (each naming the repository too) |
| A branch's page | The branch, with its head's annotations and reviews and the issue it works on; on Jobs, its runs | `branches`, `annotations`, `reviews`, `pushes`, `branch_issues`, `job_runs`; the issue's own title and state show within one wait |
| Commits | The first page of the history it shows | `branches`, `pushes` |
| A commit's page | Its annotations and its reviews | `annotations`, `reviews` |
| Files | The branches, while it shows a branch's, drawing again only once that branch moves | `branches`, `pushes` |
| Jobs | The first page of runs the filters keep | `job_runs` |
| Delivery | Its environments and the targets main declares | `environments`, `deliveries`, `branches` (a push to main declares the targets) |
| An environment's page, and a branch's Environment tab | The environment, or the branch's; each one's objects and first page of deliveries | `environments`, `environment_objects` (an object's health as a rollout runs), `deliveries` |
| A repository's Artifacts | Its artifacts the viewer may list or read | `artifacts`, `grants` |
| A repository's Settings · General | The repository | `repositories`, `grants` |
| A repository's Settings · Access | Who holds roles on it | `grants` |

Agents · Activity follows its newest page of tasks, and an agent's page its tasks;
both read the spend report again on each draw, which they don't follow. An issue list follows its first page: a change
draws that page again, dropping the pages More added under it. The issue lists' filters (members, agents, repositories,
labels) are read with each draw, not followed.

## Security and failure modes

| Risk | What happens |
| --- | --- |
| A module or a stylesheet fails to load | The Console says it couldn't load its pages and to try again, instead of drawing half a page |
| A release while a tab is open | The tab keeps the release it loaded until it reloads; the next load gets every new file at once |
| A rollout, two releases behind one Service | A load asks for its files under the release its shell names; a server of the other release answers 404, and the shell loads again, at most three times over 13 s, then says to try again. It never runs two releases' modules together. The shell and its configuration now come in one response, so a shell starts only its own release's `console.js` |
| A shell of a release before [ENG-252](https://linear.app/arikkfir/issue/ENG-252) | It still asks for `config.json`, which every directory answers, and starts this release's `console.js`, which finds no files' names and loads the Console again, now with this release's shell |
| The first rollout of this design | The servers before it answer `/assets/@<release>/…` with the old single page, which fails as a module, and the shell loads again; those answers carry no `Cache-Control`, so a browser may keep one for a while, which is why a browser never asks again for a path that failed |
| An image retagged in place | Two builds under one tag share a release's path; the chart's tags are versions or commits, never reused |
| Files' names in the shell | Public, and harmless: the names of files anyone may fetch anyway. No directory is listed over HTTP |
| A failed load's console | Every preload of a release that isn't there logs its 404, about sixty lines, before the shell loads again |
| A page's subject fails to arrive | The pane shows the organization's or the repository's conversation instead |
| A browser without storage | The sections show their own newest items instead of those the viewer opened last (Repositories shows its own order anyway); the pane starts closed |
| Many open pages that follow | Each list a page shows holds one request at a time, for at most 15 seconds, and a server one listening connection whatever the number; a notification wakes only the requests that follow its IDs, and each reads its list once and answers nothing when it didn't change |
| A notification lost while a server's listener reconnects | The next ask reads the list first, and answers the change then |
| A Content Security Policy | None today, and none added. Modules and stylesheets are files of the Console's own origin, so a policy of `script-src 'self'` would need only the shell's bootstrap allowed by its hash; the JSON Caddy writes in is data (`application/json`), not a script, and its values are escaped as JSON escapes `<`, `>` and `&` |

## Rollout

One pull request, Part of and closing [ENG-246](https://linear.app/arikkfir/issue/ENG-246), moves the code without
changing behaviour: no migration, no chart value, no API change. The chart gives the Console's server one more variable,
`COBRANCH_RELEASE`, from its image's tag. Its preview is walked route by route as the demo users, deep links and reloads
on nested routes included, and an installation of main once it merges.

[ENG-252](https://linear.app/arikkfir/issue/ENG-252), one pull request, writes the configuration and the files' names
into the shell and asks for every file at once: no chart value, no migration. `config.json` stays for shells of earlier
releases.

[ENG-255](https://linear.app/arikkfir/issue/ENG-255), one pull request first, draws every page in the app shell and
gives every page module its crumbs and subject: no chart value, no migration, no API change. Its preview is checked
against the Figma file's screens at 1440 wide, light and dark. The page groups' contents move onto the design system's
components after it ([ENG-256](https://linear.app/arikkfir/issue/ENG-256),
[ENG-258](https://linear.app/arikkfir/issue/ENG-258)).

## Open questions

- **Loading pages lazily** once the Console holds many more modules: every load asks for every file, so the count grows
  with the pages. Measure again when it doubles.

Cobranch is a Kfirs project, created by Arik Kfir.

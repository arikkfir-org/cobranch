# The Cobranch design system

> **Snapshot.** This design lives in its [design system page](https://claude.ai/artifact/K6oZu5M6kiXuEBiqFNgPcW),
> linked with Cobranch's other designs; this file is a snapshot of it, with its diagrams, as of 2026-11-04, and synced
> again once Cobranch's shape settles.

**Decision**: Cobranch's interface puts clarity first and simplicity second. It is drawn in ink (near-black on white,
inverted in dark mode) with blue for its one primary action, uses other colour only where colour means something, and
says every status with an icon, a word and a tone. The source of truth is the Figma file
[Cobranch](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch), and the Console follows it: its tokens are
generated from the file's export into
[`tokens.css`](https://github.com/arikkfir-org/cobranch/blob/main/web/console/public/assets/tokens.css) (see
[Design to code](#design-to-code)).

Cobranch is a Kfirs project, © 2026 Arik Kfir. The design system is [ENG-194](https://linear.app/arikkfir/issue/ENG-194);
the screens are [ENG-200](https://linear.app/arikkfir/issue/ENG-200); bringing it to the Console is
[ENG-253](https://linear.app/arikkfir/issue/ENG-253) and the slices after it.

![The cover of the Cobranch Figma file](design-system/cover.png)

| Figma page | Holds |
| --- | --- |
| Cover | Title, status, a sample of the language, credit |
| Foundations | Principles, colour in light and dark, type scale, spacing, radii, elevation, layout |
| Icons | 221 Lucide icons as components, the 164 a repository's icon is picked from among them |
| Components | 63 components: controls, badges, tags, avatars, principals, menus, tables, cards, meters, counters, charts, dialogs, the app shell, list rows, brand |
| Screens | 155 screens: sign-in, sign-up, the organization's pages, the repository's, the branch (light and dark), the issue's, the agents', artifacts and settings |

## Principles

Seven rules decide every screen; when a design breaks one, the design changes, not the rule.

1. **Ink for the interface, blue for its one action.** Chrome and text are near-black on white (inverted in dark mode);
   the primary action is blue. Other colour is reserved for meaning, so it stands out when it appears.
2. **Status is an icon, a word and a colour.** Never colour alone: a badge reads correctly in grayscale, to colour-blind
   users and in a screen reader.
3. **Violet means AI.** Agents, their reviews and agent work use violet and the sparkles icon, and nothing else does. A
   person can always tell what a machine did.
4. **Shape tells who acted.** People are circles; agents, jobs, keys and apps are rounded squares; a commit author not
   yet linked to a user is a dashed circle.
5. **One primary action per view.** It is the only blue button on screen ("Merge", "New repository"); everything else
   is secondary or ghost.
6. **Code is mono, prose is sans.** Branch names, repository names, SHAs, ids, paths and environments use JetBrains
   Mono; everything people wrote uses Inter.
7. **A name is its link.** Every entity a table or list names (a repository, branch, commit, run, annotation, agent,
   task, issue, artifact or environment) links to its page from its name, and no row adds a Details link to the same
   page. A name stays plain only where it has no page, or inside a form, where leaving would lose the edits.

![The Foundations page: principles, colour, type, spacing, radii and elevation](design-system/foundations.png)

## How it fits together

**Two layers of colour, components from tokens only, screens from instances only**

![Two layers of colour, components from tokens only, screens from instances only](design-system/layers.svg)

A visual change is made in Figma first; `tokens.css` is generated from the file's export, and a page composes the
classes that map its components. A fix to a component reaches every screen and every page.

## Colour

Colour has two layers: primitives hold raw values, and semantic tokens alias them per mode. Components use semantic
tokens only, and Light and Dark are two modes of the one `Color` collection, so a frame changes theme by switching its
mode. Both themes are equal: the system's setting decides, and a person may override it. The choice is kept with the person (`/v1/me/preferences`), so every browser they sign in from follows it; each browser keeps a copy to draw its first frame in the right theme.

**Primitives** (`Primitives`): a cool gray in 15 steps, from `gray/0` #ffffff to `gray/1000` #0c0d0f; blue, green,
amber, red and violet in 11 steps each (50 to 950); and black at 6, 10, 12, 40, 50 and 60% for overlays and shadows.

**Semantic tokens** (`Color`):

| Token | Light | Dark | Use |
| --- | --- | --- | --- |
| `bg/canvas` | gray/0 | gray/950 | Page background |
| `bg/surface` | gray/0 | gray/900 | Cards, panels, inputs |
| `bg/sunken` | gray/50 | gray/1000 | Code chips, wells |
| `bg/code` | gray/100 | gray/800 | Inline code in written text: chat messages, comments, reviews, rendered Markdown, and as it is typed |
| `bg/hover` | gray/100 | gray/850 | Hovered rows and ghost buttons |
| `bg/selected` | gray/150 | gray/800 | Selected nav item or row |
| `bg/inverse` | gray/900 | gray/50 | Merged badge, tooltips, the mark |
| `bg/overlay` | black 40% | black 60% | Behind dialogs |
| `fg/default` | gray/900 | gray/50 | Text and icons |
| `fg/muted` | gray/600 | gray/400 | Secondary text, metadata |
| `fg/subtle` | gray/500 | gray/500 | Placeholders |
| `fg/disabled` | gray/400 | gray/700 | Disabled controls |
| `fg/inverse` | gray/0 | gray/950 | Text on `bg/inverse` |
| `fg/link` | blue/600 | blue/400 | Links |
| `border/default` | gray/200 | gray/800 | Cards and controls |
| `border/subtle` | gray/150 | gray/850 | Dividers between rows |
| `border/strong` | gray/300 | gray/700 | Inputs, the composer |
| `border/focus` | blue/500 | blue/400 | Focus ring |
| `action/primary/bg`, `bg-hover`, `fg` | blue/600, blue/700, gray/0 | blue/500, blue/400, gray/0 | The one primary button |
| `action/secondary/bg`, `bg-hover`, `border`, `fg` | gray/0, gray/100, gray/300, gray/900 | gray/900, gray/850, gray/700, gray/50 | Secondary buttons |
| `action/danger/bg`, `bg-hover`, `fg` | red/600, red/700, gray/0 | red/600, red/500, gray/0 | Destructive confirmations |
| `avatar/user/bg`, `fg` | gray/150, gray/700 | gray/800, gray/200 | People |
| `avatar/agent/bg`, `fg` | violet/600, gray/0 | violet/500, gray/0 | Agents |
| `avatar/machine/bg`, `fg` | gray/700, gray/0 | gray/600, gray/0 | Jobs, keys, apps |
| `shadow/soft`, `shadow/strong` | black 6%, 12% | black 40%, 60% | Elevation |

**Status tones** (`status/<tone>/fg`, `bg`, `border`, `solid`): Light uses steps 700, 50, 200 and 500 of the tone's hue;
Dark uses 300, 950, 800 and 400. Neutral differs slightly: its `bg` is gray/100 in light and gray/850 in dark, its dark
`border` gray/700 and its dark `solid` gray/500.

| Tone | Hue | Means |
| --- | --- | --- |
| `neutral` | gray | No state yet, empty, paused, optional |
| `info` | blue | In progress, processing, syncing |
| `success` | green | Passed, approved, ready, synced |
| `warning` | amber | Needs a person: changes requested, draft |
| `danger` | red | Failed, blocked |
| `ai` | violet | Made by or about an agent |

An environment's Badge/Quiet pair keeps its sync quiet: its health carries the green, so Synced is neutral beside it, and
Paused, Drift and a Missing object are warning; Error, once the controller gave up retrying, is danger and waits on a
person. The Repository screen's tags keep Synced success and Paused neutral.

Contrast: body and metadata text pass WCAG AA in both modes (`fg/muted` 4.8:1 light, 8.8:1 dark), and every status `fg`
on its `bg` is at least 6:1. `fg/subtle` is 3.1:1 in light, so it holds placeholders only, never information.

## Typography

Two families and 14 text styles cover every screen: Inter for prose and interface, JetBrains Mono for anything that is
code, a name or an id. Both are open-source (SIL Open Font License) and served with the Console. Body text is 13 to
14 px, dense enough for lists of branches and commits and still easy to read.

| Style | Font | Size / line height (px) | Use |
| --- | --- | --- | --- |
| Display | Inter Semi Bold | 30 / 36, -0.6 px | Sign-in and empty states |
| Heading/Large | Inter Semi Bold | 24 / 32, -0.4 px | Page titles |
| Heading/Medium | Inter Semi Bold | 18 / 26, -0.2 px | Dialog titles |
| Heading/Small | Inter Semi Bold | 15 / 22, -0.1 px | Card titles |
| Body/Large | Inter Regular | 16 / 24 | Lead paragraphs |
| Body/Medium | Inter Regular | 14 / 20 | Descriptions, issue text |
| Body/Medium Strong | Inter Medium | 14 / 20 | Emphasis, callout titles |
| Body/Small | Inter Regular | 13 / 18 | Rows, metadata, chat |
| Body/Small Strong | Inter Medium | 13 / 18 | Names in rows |
| Label/Small | Inter Medium | 12 / 16 | Form labels, section labels |
| Caption | Inter Regular | 12 / 16 | Timestamps, counts |
| Code/Large | JetBrains Mono Medium | 20 / 28 | Branch name as a page title |
| Code/Medium | JetBrains Mono Regular | 13 / 20 | Branch names in rows, code blocks |
| Code/Small | JetBrains Mono Regular | 12 / 16 | SHAs, issue keys, file paths, environments |
| Code/Small Strong | JetBrains Mono Bold | 12 / 16 | Bold text in a log line, where the log's own ANSI codes ask for it |

Weights stop at Semi Bold: hierarchy comes from size and colour (`fg/default` against `fg/muted`), not from bold text. Code/Small Strong is the one exception, and it is not hierarchy: it draws the bold a tool asked for in its own log.

## Spacing, radii and elevation

Spacing follows a 4 px grid with a 2 px half-step, and every padding, gap and radius in the file is bound to a token, so
a change to a token moves every screen. The density is comfortable: rows are 36 px, table rows included, each above its 1 px divider.

| Group | Tokens (px) | Use |
| --- | --- | --- |
| `space/*` | 0, 2, 4, 6, 8, 12, 16, 20, 24, 32, 40, 48, 64 | 8 to 12 inside controls, 16 inside cards, 24 between page sections, 32 page margins |
| `size/control-*` | sm 28, md 32, lg 40 | Button and input heights |
| `size/icon-*` | sm 16, md 20 | Icons |
| `size/row`, `size/row-sm` | 36, 32 | Rows and table rows; `row-sm` is no longer used |
| `size/topbar`, `size/sidebar`, `size/pane` | 48, 240, 320 | App shell |
| `radius/*` | none 0, xs 2, sm 4, md 6, lg 8, xl 12, full 999 | xs for a chart's bars; sm for tags and code chips; md for buttons, inputs and menu items; lg for cards, menus and machine avatars; xl for dialogs; full for people, status badges and counts |

**Elevation** is rare: content sits on flat cards with a 1 px border, and shadows mark only what floats above the page.

| Style | Shadow | Use |
| --- | --- | --- |
| Elevation/1 | 0 1 2 `shadow/soft` | Tooltips and toasts |
| Elevation/2 | Elevation/1 + 0 4 12 -2 `shadow/strong` | Menus, popovers |
| Elevation/3 | 0 2 6 `shadow/soft` + 0 12 32 -4 `shadow/strong` | Dialogs |
| Focus/Ring | 2 px `bg/canvas` + 4 px `border/focus` | Keyboard focus on any control |

## The marks

The mark puts a person and an agent on one trunk, in an ink square (`bg/inverse`, the glyph `fg/inverse`); at 16 px it
gives way to the small mark, the branch graph, which is also the favicon. Both are components of the file, and the
Console draws them from its export.

| Component | What it is | Where |
| --- | --- | --- |
| [Brand/Logo](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=11-395) | The mark (28 px) and the wordmark, Inter Semi Bold 17 px | The sidebar, sign-in and the Console's cards |
| [Brand/Mark small](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=73-594) | The branch graph in a 16 px ink square, a 1.5 px stroke | Below 24 px, the favicon and the MCP server's icon |
| [Brand/Credit](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=11-403) | "Cobranch is a Kfirs project" | The foot of the sidebar |

## Layout

A fixed sidebar and top bar, and only the content scrolls. The sidebar holds, top to bottom: the logo (to Overview),
Overview and Activity, then Issues, Repositories, Agents and Artifacts, each a section: Repositories with its repositories in alphabetical order, 10 around the current one, and a More... row at either end beyond which there are more; the others with their last five children (agents with a status dot). A dot pulses while an agent works, or while a job run or delivery of a repository runs;
then the organization switcher, Settings and the credit line. Collapse sidebar, at the end of the logo's row, folds the sidebar to a 56 px rail of icons (App/Sidebar rail), and the browser keeps the choice. On the rail, hovering the logo shows Expand sidebar in its place, a section's icon carries a pulsing dot while one of its items works, and hovering a section opens its rows in a menu beside it. A phone's width always shows the sidebar whole. The top bar holds the breadcrumbs, the conversation
toggle and the avatar menu (Account; Theme, a Light, Dark and System segmented control; Preferences; Log out). Tasks
have no page of their own: they live on their agent's page and on the issue or branch they came from.

**The app shell: sidebar, top bar, content and the conversation pane**

![The app shell: sidebar, top bar, content and the conversation pane](design-system/shell.svg)

**The conversation pane** is one pane on the right, 320 px, toggled from the top bar, with pin and close. Its subject
follows the page; its header names the subject, a scope line says who sees it, and "Ask" starts an agent's task from
the composer.

| Page | Conversation | Who is in it |
| --- | --- | --- |
| Organization (Overview, Settings) | your organization chat | you; tag an agent to bring it in |
| Repository, and its files, jobs and artifacts | your repository chat | you; tag an agent to bring it in |
| Issue | the issue's chat | everyone who can see the issue, agents included |
| Branch, and any commit, file or job in it | the branch's chat | everyone who can see the branch, agents included |
| Agent | your chat with that agent | you and the agent, which knows its tasks and queue |

Settings are tabs, scoped to the organization: General, Members, Roles, API keys, Agents, Secrets, Webhooks, Publication, Models and Usage.
Organization-level lists (repositories, issues, agents, models) are tables with a header row; lists inside a page
(branches on a repository, tasks on an agent) are rich two-line rows; both share the card, the row height and the
dividers. A table sits in a bordered card only when the card holds more than the table; otherwise the table is the
card. Labels sit above their fields.

## Iconography

Icons come from [Lucide](https://lucide.dev) (ISC licence), drawn at 16 px with a 1.5 px stroke and round joins, so they
match Inter's weight at 13 to 14 px. The file holds 221 of them as components named `icon/<lucide name>`, among them the 164 that a repository's icon is picked from ([repository icons](repository-icons.md)); their stroke is
bound to `fg/default`, and an instance takes the colour of its context.

- An icon never stands alone for a state: it sits beside a word, or carries a tooltip when space is short (icon
  buttons).
- In progress moves: `loader-circle` spins wherever it shows, one turn a second, every spinner on a page in step, and
  stands still for whoever asks their system for reduced motion (its description in the file; `.icon-spin` in
  `components.css`). No other icon moves.
- One icon, one meaning across the product. The fixed ones:

| Meaning | Icon |
| --- | --- |
| Branch, merge, commit | `git-branch`, `git-merge`, `git-commit-horizontal` |
| Repository | `folder-git-2` |
| Processing, in progress | `loader-circle`, spinning |
| Success, ready | `circle-check` |
| Failed | `circle-x` |
| Blocked | `octagon-alert` |
| Pending | `clock` |
| Empty | `circle-dashed` |
| Approved | `badge-check` |
| Changes requested | `circle-alert` |
| Agent, AI | `sparkles` |
| A person's, an agent's avatar | `user`, `bot` |
| Job, key, app | `cog`, `key-round` |
| Chat | `message-square` |
| Delivery, environment | `globe` |

[![The Icons page](design-system/icons.png)](design-system/icons.png)

## Components

The Components page holds 63 components built only from the tokens above; screens are assembled from their instances,
so a fix to a component reaches every screen. In the Console each maps to one class named after it (`Badge/Quiet` is
`.badge-quiet`), in `components.css`, and a page composes those classes and styles no component of its own; the app
shell's components (App/\*, Nav item, Nav/Sub item, Chat message and Brand/Credit) are drawn around every page by
`lib/shell.css`, one root class each. The Console's `/help/components` page, behind the sign-in, draws every class of `components.css` and the
marks in both themes, for review beside the file. Each component in the file links its source and ends its description
with the classes that draw it; Figma's Code Connect would do this in Dev Mode, but needs an Organization or Enterprise
plan.

| Component | Variants | Properties | In the Console |
| --- | --- | --- | --- |
| Brand/Logo, Brand/Mark small, Brand/Credit | None | None: the large mark with the wordmark, the small mark (also the favicon), the credit line | `logo()` and `markSmall()` in `lib/brand.js`; the credit `.app-sidebar-credit` (`lib/shell.css`) |
| Button | Style: Primary, Secondary, Ghost, Danger × Size: Medium 32, Small 28 × State: Default, Hover, Disabled | Label, leading icon, trailing icon (each optional, swappable) | `.btn`, `.btn-primary`, `.btn-secondary`, `.btn-ghost`, `.btn-danger`, `.btn-sm` |
| Icon button | Style: Secondary, Ghost × Size: Medium, Small × State: Default, Disabled (40% opacity, as Button's) | Icon | `.icon-btn`, `.icon-btn-ghost`, `.icon-btn-sm`, Disabled `:disabled` |
| Input, Select, Textarea | State: Default, Focus, Error, Disabled | Label, value, helper text (each optional); Input also a leading icon | `.field` with `.field-label` and `.field-help`, around `.input`, `.select` or `.textarea` |
| Copy field | None | Label, value, helper text; a Ghost Small copy Icon button inside | `.copy-field` in a `.field`, holding a `code` and an `.icon-btn` (`copyField()` in `lib/forms.js`) |
| Checkbox, Radio | Checked: Off, On × State: Default, Disabled | Label | `.checkbox`, `.radio`: a label around the native input |
| Segmented control | Selected: 1, 2, 3 | Three options (the theme: Light, Dark, System), or two with a third hidden; a count beside an option's label (a repository's Active and Archived branches) | `.segmented`, with `aria-pressed` on the chosen button; `.segmented-count` |
| Tab | State: Default, Selected | Label, icon, count | `.tab-bar`, `.tab`, `.tab-count` |
| Menu, Menu item | Item: Tone Default, Danger × State Default, Hover, Disabled | Label, icon, shortcut, checked; a check menu is the control for every value of several choices (roles, labels), opened from a Small Ghost button naming them: it stays open through its picks and saves them once as it closes, by a click outside, its button again, Tab or focus leaving it, while Escape closes it without saving; the button keeps the saved value while it is open, then names the new choices with a spinning loader-circle in place of its chevron until the save ends; every menu that saves its pick by itself (an issue's status, priority, assignee, repository) shows its saving the same way, while one inside a form that saves as a whole (a dialog) shows nothing of its own; a choice that must stay checked (an API key's last role) is Disabled | `.menu`, `.menu-item`, `.menu-item-danger`, `.menu-shortcut`, `.menu-divider`; `checkMenu()`, `checkButton()` and `showSaving()` in `lib/menu.js` |
| Nav item, Nav/Sub item | State: Default, Hover, Selected (Sub item: Default, Selected, More) | Label, icon, count; Sub item a leading glyph and a status dot, and Pulsing: a ring of the dot's colour grows and fades, and stays still at 14 px and 30% with reduced motion; Badge: a 12 px icon in `fg/muted` after the dot, a repository's visibility ([ENG-470](https://linear.app/arikkfir/issue/ENG-470), [frame](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=612-159424), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=613-161159)); a repository's glyph is any icon of the Icons page that its organization's default model picked from its README ([repository icons](repository-icons.md)) | `.nav-item`, `.nav-sub-item`, `.nav-sub-item-badge` (`lib/shell.css`) |
| Table/Header cell, Table/Cell, Table/Row | Cell kind: Text, Muted, Mono, Number, Actions, Two lines, Issue, Person, Unassigned, Badge, Avatar, Branch; Row state: Default, Muted, Selected | Text; Actions a small Ghost button; Two lines a title over its meta, after a 20px icon in a column that fills the row (a repository's); Issue its state icon, key, title and tags, filling the row; Person an avatar and a name; Badge a Badge/Quiet; Avatar a 20px avatar alone; Unassigned a subtle word or dash; Branch a branch's name, then Copy branch name (a Small Ghost Icon button, copy) | `.table`, `.cell-muted`, `.cell-mono`, `.cell-number`, `.cell-actions`, `.cell-two-lines`, `.cell-issue`, `.cell-person`, `.cell-unassigned`, `.cell-branch`; `.row-muted`, `.row-selected` on a `tr` |
| Badge/Branch status | Processing, Blocked, Empty, Merged, Ready, In queue (a Ready branch in the merge queue) | None: the status sets icon, word and tone | `.badge` with a `.tone-*` class |
| Badge/Annotation | Pending, In progress, Failed, Successful | None | `.badge` with a `.tone-*` class |
| Badge/Review | Approved, Changes requested, Neutral | None | `.badge` with a `.tone-*` class |
| Badge/Quiet | Tone: Neutral, Info, Success, Warning, Danger, AI | Label: a dot and a word, for lists | `.badge-quiet` with a `.tone-*` class |
| Badge/Threads | Open: Yes, No | Label: open / resolved after a message-square icon, a diff file's review threads; warning while any is open, neutral once none is | `.badge-threads` with `.tone-warning` or `.tone-neutral` |
| Tag | Tone: Neutral, Info, Success, Warning, Danger, AI | Label, icon | `.tag` with a `.tone-*` class |
| Avatar | Kind: User, Unclaimed, Agent, Machine × Size: 20, 24, 32, 40 | None: the person glyph (people, unclaimed authors), the bot glyph (agents), until profile pictures and agent images exist; a glyph (machines) | `.avatar`, `.avatar-unclaimed`, `.avatar-agent`, `.avatar-machine`, `.avatar-24`, `.avatar-32`, `.avatar-40` |
| Principal | Kind: Person, Agent × State: Default, Hover | A person or an agent wherever one is shown: Avatar 20 and the name in Body/Small Strong, underlined on hover, the whole a link to its page (an agent's, or a person's at their username's address, `/@username`) that opens its Principal card on hover or focus. A mention in text is the same Principal, drawn where `@username` was written. Inside a sentence it stands for the name; where a layout shows only an avatar (blame, run and annotation rows, a branch row's author), that avatar opens the card | `.principal`, `.principal-name` (`principal()`, `principalParts()` and `principalFace()` in `lib/principal.js`) |
| Principal card | Kind: Person, Agent | A popover 8px below the Principal, 280 wide: Avatar 40, the name in Body/Medium Strong over the @username, what it is (Person; Agent of the organization or of a repository) and an agent's description | `.principal-card` on an `.app-popover` |
| Card, Page header | Card: Tone Default, Success, Danger | Title, meta, action (a button, or a link such as View all), body; description, actions | `.card` (`.card-success`, `.card-danger`), `.page-header` |
| Dialog | None | Title, body, secondary action | `.dialog` on a `dialog` |
| Banner | Tone: Info, Success, Warning, Danger | Title, message, action, dismiss | `.banner` with `.banner-info`, `.banner-success`, `.banner-warning` or `.banner-danger` |
| Empty state, Tooltip | None | Icon, title, description, action; label | `.empty`, and `.empty-centred` on a card, a card's body or a screen that shows nothing else, which holds it at 480px with 48px above and below; `.tooltip`, or `data-tooltip` on what it labels |
| App/Sidebar rail, Nav/Rail item | Rail: Logo Mark, Expand; Rail item: State Default, Hover, Selected; Working (boolean) | The sidebar folded to 56 px: the mark, each place's 40 by 32 icon with its label kept for assistive technology, the organization's mark and Settings; Working a 6 px dot with its pulse ring at the icon's top right (AI tone on Agents, info on Repositories); a section's menu beside the rail, 240 wide: the section's Nav item, then its sub items | `.app-sidebar-rail` on `.app-sidebar`, `.app-sidebar-collapse`, `.app-sidebar-expand`, `.nav-item-dot`, `.nav-flyout-menu` (`lib/shell.css`) |
| App/Sidebar, App/Top bar | None | Organization, user; breadcrumb context and current page; Show copy branch name (boolean): on a branch's page, Copy branch name (a Small Ghost Icon button, copy) after the current page | `.app-sidebar`, `.app-topbar` (`lib/shell.css`), the last crumb's `copyButton` (`lib/layout.js`) |
| App/Conversation pane, App/User menu | None | Subject and scope; the user menu holds the theme | `.app-pane`, `.app-user-menu` (`lib/shell.css`) |
| App/Page progress | None | None: a line along the top of the window while the next page loads | `.app-page-progress` (`lib/shell.css`) |
| Commit row | None | Message, meta, SHA, Branch (boolean), Branch name, Branch icon (git-branch for a live branch, archive for an archived one); Copy branch name (a Small Ghost Icon button, copy) after the branch, shown with it; author avatar and annotation icons nested | `.commit-row` in a `.list`, its branch a `.row-branch`, shared with the Issue row and a blamed run |
| Annotation row | Status (as Badge/Annotation) | Name, linking to its page (a job's run, a target's environment, else the annotation's link), description, duration; creator avatar nested | `.annotation-row` in a `.list`, a linked name `a.row-title` |
| Branch row | None | Name, then Copy branch name (a Small Ghost Icon button, copy) in a line as tall as the name, meta, message count, Auto-merge (boolean: a Badge/Quiet, Info, while the branch is in the merge queue or joins it once Ready); status badge and author avatar nested; Archive (a Small Ghost Icon button, archive) for a viewer who may archive the branch, never on main | `.branch-row` in a `.list`, its name line a `.row-name`, Auto-merge a `.badge-quiet.tone-info`, Archive an `.icon-btn.icon-btn-ghost.icon-btn-sm` |
| Archived branch row | None | An archive icon, name (linking to the archived branch's page) and Copy branch name, in a line as tall as the name, meta (who archived it and when, and who merged it or that it never merged); Badge Merged or Tag Not merged and the archiver's avatar nested; Restore (a Small Ghost Button, archive-restore) for a viewer who may push, which opens the Restore dialog | `.archived-branch-row` in a `.list`, its name line a `.row-name`, Restore a `.btn.btn-ghost.btn-sm` (`restoreButton()` in `lib/archived.js`) |
| Chat message | Author: Person, Agent; State: Default, Hovered, Linked | Name, time, body, code reference; Hovered on `bg/sunken`, with Copy, Copy link (link), Edit and Delete; Linked, the message a link names, on `status/info/bg`, pointed at or not; Cobranch's own status reply is a Machine avatar and a muted body | `.chat-message`, `.chat-message-linked`, `.chat-message-status` (`lib/shell.css`) |
| Draft comment | None | A draft of the viewer's review on a branch's diff, a comment under its line or a reply under its thread's messages, until the review sends it: Tag Draft (Info), "Sent with your review" in muted Caption, Small Ghost Edit and Remove, then its text in Body/Small, padded 8/12 on bg/surface inside border/subtle with radius/md ([ENG-577](https://linear.app/arikkfir/issue/ENG-577)) | `.draft-comment` (`.draft-comment-header`, `.draft-comment-text`), drawn by `draftCard()` in `lib/drafts.js` |
| Pattern/Inline code | None | Text in backticks within written text, in Code/Medium on `bg/code`, never in a file's contents; a Markdown text box marks it as it is typed, its backticks kept | `.inline-code`, `code` in a `.chat-message-body` or rendered Markdown; `markCode` (`lib/codemarks.js`) around a textarea |
| Pattern/Diagram | State: Drawn, Can't be drawn | A Mermaid diagram in rendered Markdown. Drawn: the drawing, centred and never wider than its document, its nodes on `bg/sunken` with `border/strong`, its lines in `fg/muted` and its text in `fg/default`. Can't be drawn: the reason in Body/Medium, `status/danger/fg`, over the diagram's source as a code block. A drawing its document shrank shows the zoom-in cursor and opens at full size in the Dialog's panel, without a header or footer, 32px around the drawing (`.dialog.diagram-dialog`, `lib/markdown.css`). In a chat message, a comment or a review, it sits among the message's blocks at the text column's width | `figure.diagram`, `.diagram-shrunk` while shrunk, and `p.diagram-error` in a rendered document's frame (`lib/markdown.js`), drawn by `lib/diagrams.js`; a message's diagram is such a frame of its own (`lib/chat.js`) |
| Repository row, Issue row, Member row | None | Name or title, description or email, meta; tags, avatars and role nested | `.repository-row`, `.issue-row`, `.member-row` in a `.list` |
| Filters, Section header | None | A 320px search Input, count; title, description, a Secondary action | `.filters`, `.filters-count`; `.section-header` |
| Card/Row, Card/Footer | Row: State Default, Hover, Selected; Meta Line, Wrapped | Icon, title, meta, a small Ghost action; Primary and Secondary actions | `.card-row` in a `.card` (`.card-row-label` for a 200px label column, `.card-row-wrapped` for a meta that wraps); `.card-footer` |
| Fact row | Kind: Text, Code, Editable, Person, Who | A muted 104px label and a value; Code the value in Code/Small, for slugs, branches, SHAs and ids; Editable a Small Ghost button with a chevron, opening a menu; Person a 32px avatar, the name over the email; Who a 20px avatar before the name | `.facts` in a `.card`, of `.fact-row` (`.fact-label`, `.fact-value`); Code `.fact-row-code`; Person `.fact-row-person` (`.fact-person`, `.fact-person-name`, `.fact-person-email`); Who `.fact-row-who` |
| Activity/Event | None | Who did what, and when | `.event-row` |
| Activity/Item | None | Whoever did it as Avatar 20 of any kind, the sentence, which wraps, and how long ago | `.activity-item` in an `.activity-list` |
| Pattern/Agent row | Status: Working (Info), Watching (AI), Idle (Neutral) | Name, what it does now, which wraps; Avatar Agent 24 and the status Tag nested | `.agent-row` in a `.list` |
| Pattern/Reviewer row | Show action | A person or an agent reviewing a branch's head: its state icon in its tone (circle-pause Neutral waiting for a member to start an agent's task, clock Neutral queued, loader-circle Info reviewing, circle-check Success approved, circle-alert Warning changes requested, message-square Neutral commented, circle-x Danger failed or cancelled, a required agent with no task of the head yet or a required person who hasn't reviewed it, or one who can't approve it, with why), the person or agent as a Principal (a required person's username for their name), a Neutral Tag Required for one whose approval the branch's base requires, their state or verdict on the head in muted Body/Small with the link to an agent's task, and, for an agent only, a Small Ghost Review again (Start review while it waits, or before it has a task) for a member who may push; at least as tall as a row with its button | `.reviewer-row` in a `.list` (`.principal`, `.reviewer-row-detail`) |
| Run/Step row, Log/Line | Step row: Status Successful, Failed, Running, Not started, Unknown (a step of a run kept before runs kept their steps' states), Definition; State Default, Selected | A step's status icon, name and how long it ran; a log line's time since its step started, and its text, coloured and emphasised as its ANSI codes say in status colours | `.step-row` (`.step-row-name`, `.step-row-time`, `.step-row-quiet`) in a `.card`; `.log` of `.log-line` (`.log-time`, `.log-text`), `.log-note` |
| Swatch | State: Default, Chosen | A label's colour as the Tag it gives, padded inside 1px of transparent border; Chosen ringed 2px in border/focus, its Tag with the check | `.swatches` of `.swatch` (a radio and its `.tag`), `.is-chosen` |
| Meter | Kind Full, Share; Tone Default, Warning (from 80%), Danger (at the cap), Success (progress toward done) | Label, value | `.meter` (`.meter-head`, `.meter-label`, `.meter-value`, `.meter-track`), `.meter-share`, `.meter-bar`; `.meter-warning`, `.meter-danger`, `.meter-success` |
| Stat | None | A counter: its label in Label/Small with its icon at the end, its value in Heading/Large, and a Badge/Quiet under it that says more | `.stat` (`.stat-label`, `.stat-value`) and a `.badge-quiet` |
| Chart/Bars | State: Default, Hover, Single; Tone: Info, AI, Accent | A Card of a value by day: title and total, a bar a day at most 10 px wide and 4 px apart, the first and last day; a pointed bar turns fg/default under a tooltip of its day and value. Single: while at most one day has a value, a counter of it in Display over its day in Caption subtle, at the bars' height, instead of a lone bar | `.chart-bars` (`.tone-ai`, `.tone-accent`) in a `.card`, of `.chart-bars-plot`, `.chart-bars-bar`, `.chart-bars-tooltip` and `.chart-bars-axis`, or `.chart-bars-counter` and `.chart-bars-counter-value` |

Two rules keep instances honest: never detach one to change it (add a property to the component instead), and never
place a node inside an instance (Figma refuses it; compose rows beside it).

![The Components page](design-system/components.png)

## Status language

Cobranch has three status vocabularies, one per object, and each word maps to exactly one icon and one tone everywhere it
appears: badges, rows, the branch view's requirements and the commit row's annotation icons. A status is a tinted pill
by default, and the quiet variant, a dot and a word, in lists.

| Object | Status | Icon | Tone |
| --- | --- | --- | --- |
| Branch | Processing | `loader-circle` | info |
| Branch | Blocked | `octagon-alert` | danger |
| Branch | Ready | `circle-check` | success |
| Branch | In queue | `list-ordered` | info |
| Branch | Empty | `circle-dashed` | neutral |
| Branch | Merged | `git-merge` | inverse (ink) |
| Annotation | Pending | `clock` | neutral |
| Annotation | In progress | `loader-circle` | info |
| Annotation | Failed | `circle-x` | danger |
| Annotation | Successful | `circle-check` | success |
| Review | Approved | `badge-check` | success |
| Review | Changes requested | `circle-alert` | warning |
| Review | Neutral | `message-square` | neutral |

Merged is ink rather than a colour: it is final, not a state anyone has to act on. A required reviewer's review that
requests changes blocks its branch, so the branch reads Blocked (danger) while the review itself reads Changes requested
(warning); anyone else's is advice, which the branch view lists without blocking. A blocked
branch always says why in the first line of its view, then lists each merge requirement with its own icon, so nobody
has to open the annotations to find the cause.

**A required reviewer's request for changes blocks its branch, and the branch says why**

![A required reviewer's request for changes blocks its branch, and the branch says why](design-system/blocked.svg)

How a branch's status is computed is the [product design's](product.md#branches).

## Principals and avatars

Every actor in Cobranch is a principal, and its avatar's shape and colour say what kind it is before its name is read.

| Kind | Shape | Fill | Content | Example |
| --- | --- | --- | --- | --- |
| User | Circle | `avatar/user` (light gray) | `user`, until people have profile pictures | Arik Kfir |
| Unclaimed | Dashed circle | None, `fg/subtle` outline | `user` | A commit author whose email no user has claimed |
| Agent | Rounded square (`radius/lg`) | `avatar/agent` (violet) | `bot`, until agents have images | Builder, Reviewer |
| Machine | Rounded square | `avatar/machine` (dark gray) | `cog`, or `key-round` for a key | Jobs, deploy keys, apps |

Sizes are 20 (inline in text and properties), 24 (reviews, participants), 32 (chat, members) and 40 (cover, profile).

Every person and agent the Console shows is a Principal: its avatar and its name, the whole a link to its page, and hovering or focusing it opens its Principal card with its username and what it is. A machine (a job, an API key) shows the same way without a link or a card.
Agents also carry an AI tag ("Agent", with `sparkles`) next to their name in chat and reviews, so the shape is never the
only cue.

## Screens

One hundred and fifty-five screens on the Screens page, at 1440 wide unless named for a narrower one, and built only from library instances. They follow one
organization, Kfirs, its repositories and its three agents: Builder implements issues, Reviewer reviews every push, and
Researcher waits for a task.

| Screen | Shows |
| --- | --- |
| [Sign in](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=12-2) | Google, GitHub and SSO, or email; a link to sign up |
| [Sign up: username](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-120683) | Step 1 of 2: keep the username sign-up made of the email, or pick another, checked as it is typed; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-120745) mode beside it |
| [Sign up: organization](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=12-79) | Step 2 of 2: create an organization or ask to join one |
| [Authorize](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-93429) | The consent page an app, such as Claude, sends a person to: the app, where it is from and sends them back to, who it acts as, what it may do and where; Deny or Allow |
| [Authorize · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94319) | The same in the dark theme |
| [Authorize · On this computer](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94357) | An app that sends the person back to their own computer, with a warning, read and write, in picked organizations |
| [Authorize · Administrator](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=537-123395) | The same for an administrator, who may also let the app run the installation, always in all their organizations |
| [Authorize · Administrator · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=537-123439) | The same in the dark theme |
| [Authorize · Can't ask](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94462) | A request Cobranch can't put to the person, and why: here, an address the app's document doesn't list |
| [Account · Connected apps](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-96451) | The person's account with the apps that act as them: each app and where it is from, what it may do and where, when they approved it, when it last acted, and End access |
| [Account · Connected apps · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-96823) | The same in the dark theme |
| [Account · Connected apps · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=450-102014) | An account no app acts as yet |
| [Account · Connected apps · Empty · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=450-102392) | The same in the dark theme |
| [Overview](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=13-60) | Counters, then tasks, spend and job minutes by day, then the same by repository, over a period: this month, last month or the last 30 days |
| [Overview · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=131-12276) | An organization with nothing to count yet, and New repository |
| [Overview · 1024](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=202-28680) | Below 1200 wide the counters wrap, four to a row, and a chart's total goes under its title |
| [Overview · Phone](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=202-28173) | At 390: the header stacks, two counters to a row, the charts stacked, and the table keeps Repository and Spend |
| [Activity](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=124-12015) | What needs you, the repositories pushed to last, the agents at work and what happened |
| [Repositories](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=69-3127) | Every repository as a table: visibility, default branch, open branches, status, last push |
| [New repository](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=131-12992) | A card of a repository's name and description; Create repository opens it |
| [Repository](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=15-646) | Branches by status (no pull requests), merge requirements, environments |
| [Repository · Branches · Archived](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=287-41903) | The Branches tab switched to its archived branches, newest first: the switch with both counts, a filter by name, by merged or not, by person, issue number and the dates it was archived between, and Older branches; with none archived ([Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=287-42634)), with none the filters keep ([No match](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=287-43163), which clears them) and in the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=287-43689) mode beside it |
| [Repository · Auto-merge](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=446-99871) | The Branches tab with a branch that joins the merge queue once Ready, marked Queues once Ready beside its status, and a branch its auto-merge merged, "Merged automatically, for" its holder; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=446-100863) mode beside it |
| [Repository · Branches · Archived · Auto-merge](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=452-108053) | The archived branches with one its auto-merge merged before it was archived: "merged automatically, for" its holder after who archived it; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=452-108468) mode beside it |
| [Files](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=117-9579) | A directory at a ref: its latest commit, each entry beside the commit that last changed it, the README; Go to file |
| [File](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=117-10012) | A file as numbered lines with Raw, Blame and History; its Markdown, binary, image, symlink, threads, empty and unreadable states beside it |
| [File · Markdown · Diagram](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=427-89202) | A Markdown file's Preview with a `mermaid` block drawn as its diagram, in the theme's colours ([Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=427-89513)); a diagram with a mistake stays as its source under the reason ([Diagram can't be drawn](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=427-89824)); a click on a diagram its document shrank opens it at full size in a panel over the page ([Diagram at full size](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=427-90136)) |
| [Branch · Chat · Diagram](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=435-91522) | A chat message whose `mermaid` block is drawn as its diagram, under the message's text and as wide as it, in the theme's colours ([Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=435-92245)); comments on lines and reviews draw theirs the same way |
| [Commits](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=135-13176) | A ref's history: the commits a card per day beside a graph of their lines, a filter and the count; a path's history, filtered, empty and unknown-ref states beside it |
| [Commit](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=135-13670) | One commit: its message, who wrote and pushed it, its annotations and jobs, its diff Unified or Split, what changed inside each paired removed and added line marked on a stronger tint, each file collapsible, Hide whitespace beside the layout switch, with changes of whitespace alone hidden ([Whitespace hidden](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=542-124531), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=542-125040)), each file's path with Copy path beside it, each hunk's header and the row after a file's last hunk showing more of the lines around the change, and Full file showing the whole file; files collapsed to their headers, and more lines and a whole file shown ([Expanded context](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=413-84904), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=413-85777)), and a file's header pinned at the top of the content while its lines scroll under it ([Pinned file header](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=417-86126), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=417-86631)), and a Markdown file's card showing Source or Preview, the document rendered with its added, removed and changed parts marked ([Markdown preview](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=424-88313), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=424-89103), [Split](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=424-89893)), beside it |
| [Branch](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=18-1149) | Its description, rendered Markdown in the Description card at the top of the Overview, with Edit for a viewer who may push; why it is blocked, merge requirements, commits, annotations, reviews; the branch chat in the pane |
| [Branch · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=19-1864) | The same frame in the Dark mode, unchanged otherwise |
| [Branch · No description](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=419-87559) | A branch without a description, to a viewer who may push: the Description card says so, with Edit; a viewer who may not sees no card |
| [Branch · Edit description](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=419-87900) | The Edit description dialog over the branch: the Markdown in a text area, Cancel and Save, and the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=419-88904) mode beside it |
| [Branch · Archived](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=288-43194) | An archived branch as it was when it was archived, its description read-only: a banner of who archived it, when, its head and what became of it, with Restore for a viewer who may push, then a live branch's tabs with nothing to act on but Delete for good, a danger card at the end of the Overview for a viewer who manages the repository, and its conversation in the pane, whose Ask brings in an agent that reads the branch at its head; one that never merged ([Not merged](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=288-44105)), whose banner warns that no branch holds its commits, and the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=288-43653) mode beside it |
| [Branch · Archived · Restore](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=301-46308) | The Restore dialog over the archived branch: what comes back with it, and its name, its own to start with; with a live branch holding that name ([Name taken](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=301-46531)), whose field says so and takes another, and the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=301-46421) mode beside it |
| [Branch · Archived · Delete for good](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=314-55272) | The dialog that deletes an archived branch for good: what goes, that its commits are still served by their SHAs with what hangs from them, what stays naming no branch, that the audit log keeps a record and that it can't be undone, and its name to type, Delete for good waiting for it; with the name typed ([Typed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=314-55479)), refused while agent tasks still work on the branch ([Tasks at work](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=314-55581)), and the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=314-55377) mode beside it |
| [Branch · Empty · Auto-merge on](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=460-106420) | An Empty branch whose auto-merge is still on: the Nothing to merge card keeps the queue's row, with Remove from queue; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=460-106763) mode beside it |
| [Branch · Merged automatically](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=446-99290) | A branch its auto-merge merged: "Merged into main automatically, for" its holder under its name, and the Merged card saying so; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=446-100794) mode beside it |
| [Branch · Archived · Merged automatically](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=452-107513) | An archived branch its auto-merge merged: "Merged into main automatically, for" its holder under its name, in place of who merged it; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=452-107783) mode beside it |
| [Branch · Review agents](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=469-109716) | The Reviewers card after Annotations: a Reviewer row for each agent's latest review task of the head, how it stands with its task, Required for one the base requires, and Review again; the merge card names the approvals and each required reviewer's approval, and shows a non-required reviewer's Changes requested as advice (message-square, "Advice: not a required reviewer"); Blocked here by a required reviewer's Changes requested; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=469-110600) mode beside it |
| [Branch · Review agents · Not reviewing](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=469-111456) | A required reviewer none of whose reviewers takes the branch's push: its row in the merge card says it doesn't review this branch, and the branch stays Blocked |
| [Branch · Waits for a required reviewer](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=454-104665) | A Processing branch whose required reviewer is reviewing its head: "Processing: security reviewing", its approval's row with its task, and the Reviewers card with one agent queued and one waiting for a member, with Start review; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=454-105326) mode beside it |
| [Branch · Waits for a required person](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=482-111545) | A Blocked branch whose base requires a person by username who hasn't reviewed its head: "Blocked: dana hasn’t reviewed it", their row in the merge card, and their Reviewer row in the Reviewers card, Required and with no button, beside the agents'; required reviewers named by their usernames; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=482-112211) mode beside it |
| [Branch · Chat · Mentions](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=504-119343) | Mentions in the branch's chat as Principals, and the @ menu typing `@` opens above the composer: Agents, then People, each its avatar, name and @username, the first marked; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=506-120494) one too |
| [Branch · Files changed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=135-14230) | Its files listed, each with Copy path, then each file's change with the chat's threads under their lines; beside it, a thread drawn as the conversation pane's, with 24px avatars in a 560px box on bg/sunken ([Thread replies](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=206-31969), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-167658)), the pane's reply box open under its actions, with Add to review before Reply while the viewer drafts a review ([Reply open](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=206-32491), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-167921)), a reply added to the review as a Draft comment under the thread's messages ([Draft reply](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-180252), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-180923)), a resolved thread folded to a row of who resolved it, its messages' count and how it starts, with Show ([Thread resolved](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=206-33038), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-168456)), that thread opened, with Hide and Reopen ([Thread resolved · Open](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-166378), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-168694)), a thread on a line the diff doesn't show, folded at the top of its file's card after a clock, with the line it is on now, or, once the branch shows its lines no longer, Outdated with its line and commit ([Thread on no line shown](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-167011), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=678-168187)), and a file marked Viewed, folded and checked off; Viewed X / Y beside the counts, with Hide viewed ([Viewed count](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=575-129161), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=575-131045)), the viewed files hidden ([Hide viewed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=575-129852), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=575-131272)), and every file viewed and hidden ([Every file viewed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=575-130094), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=575-131499)). Scrolled, that row stays pinned under the top bar, with Meter Share in Tone=Success along its bottom ([Pinned stats](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=610-157413), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=613-160450)). The Files card's header starts with a chevron, and a click on it collapses the card to its header ([Files collapsed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=580-132456), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=580-132948)). Where there is room, the Files card sits on the left of the diff and scrolls on its own ([Files beside](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=595-150084), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=596-150549)), its rows leave out Copy path and cut a long path at its start, and its panel button alone collapses it to a strip ([Files beside collapsed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=596-149894), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=596-150835)). A file that holds review threads shows Badge/Threads, open / resolved, on its row and in its header: warning while any is open, neutral once all are resolved. Each file's header ends in Full file, its menu and Viewed. [Hovered file](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=567-127855) shows the header of the file under the pointer on bg/selected, a Markdown file's Source and Preview before Full file, and an added file's Full file disabled ([Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=567-128602)) |
| [Branch · Message link](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-175469) | The branch at a link to a message of its conversation: the pane open at the message, which is Chat message State=Linked, and another message pointed at, with Copy, Copy link, Edit and Delete; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-176252) one too |
| [Branch · Files changed · Message link](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-178700) | Files changed at a link to a reply on lines: the reply marked Linked in its thread under its lines, and in the pane, open at its thread; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-179311) one too |
| [Branch · Message link · Not here](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-177049) | A link to a message the pane's conversation doesn't hold, or one the viewer can't see: a Banner, Tone=Info, at the top of the pane says so, over the conversation as it is; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=716-177828) one too |
| [Branch · Jobs](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=135-14769) | Its pushes, newest first, each a card of its jobs' runs as Annotation rows, each job's name linking to its run, the head's with Re-run all, and a link that opens the earlier pushes |
| [Branch · Environment](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=138-14602) | Each environment it delivers to, a card: its health, how it stands and its URL; its cluster, namespace, renders and when it is torn down; its objects with their health, readiness and age; its deliveries of commits and teardowns; Open, Sync now or Resume and Pause. Its error, drift (retrying), waiting, paused, tearing-down, degraded and no-environment states beside it |
| [Jobs](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=138-15120) | A repository's runs as a table: job, branch, commit, status, when, how long and who caused it, under a filter, Any job, Any branch, Any status and the count; empty, no-match and status menu states beside it |
| [Run](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=138-15661) | One run: its job, status and actions, what it ran and why, its steps beside the selected step's log, each line with its time, or its job's definition; running, failed, waiting, webhook, no-logs and not-found states beside it |
| [Repository · Delivery](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=138-16082) | The repository's environments, each with its health, how it stands, its branch, URL and newest delivery, whose number links to its page, and Open; the targets main's /cobranch.yaml declares, each with the branches or tags it delivers; no-targets state beside it |
| [Repository · Delivery · Tags](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=704-171276) | An environment of tags among them, showing the tag it runs where a branch's environment shows the branch, with Copy tag name, and its target, which delivers `tags v*.*.*, !v*-* on main`; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=704-171435) mode beside it |
| [Repository · Environment](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=240-39358) | One environment's card, the full width, under a button back to Delivery |
| [Repository · Environment · Tag](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=704-172402) | The card of an environment of tags: the tag it runs beside its target's name, and that it is torn down when main drops it or its tags; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=704-172546) mode beside it |
| [Repository · Environment · Helm releases](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=554-1921) | The card's Releases table: each Helm release with its namespace, chart and version, revision, Helm's status and Notes; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=554-2461) mode beside it |
| [Repository · Environment · Release notes](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=554-2944) | Notes opens what Helm rendered from the chart's NOTES.txt for that revision, line by line, numbered; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=554-3858) mode beside it |
| [Delivery · Helm release](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=552-125177) | A delivery's page on a Helm root: its Release card above the log, with Helm's status, the revision, release, namespace, chart and notes; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=553-125448) mode beside it |
| [Delivery · Helm release · States](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=553-125518) | The Release card of a dry run, with what it would change, of an uninstall, with the objects it deleted, pruned, and of a root Helm hasn't finished; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=554-891) mode beside it |
| [Delivery · Root · Image · Published](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=674-157787) | A delivery's page on an image root: its card above the log, with its state, when its pod reported, its source and digest, and each destination with what happened there and the digest a copy wrote over; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=674-158263) mode beside it |
| [Delivery · Tag](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=705-174189) | A tag's delivery: the tag where a branch's delivery shows the branch, its image root publishing the commit's image under the tag's name; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=705-174287) mode beside it |
| [Delivery · Root · Image · Drift repaired](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-158883) | The card of a look for drift, with how many tags held another image and were put back; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-159340) mode beside it |
| [Delivery · Root · Image · Dry run](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=679-169740) | The card of a dry delivery: Would copy, and what a delivery would do at each destination; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=679-170137) mode beside it |
| [Delivery · Root · Bucket · Published, long list](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-159437) | A bucket root's card: its source, its bucket's name and URL, its objects counted by state, and the objects it changed, the first eight under Show all, the unchanged counted and not listed; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-159998) mode beside it |
| [Delivery · Root · Bucket · Dry run](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-160123) | The card of a dry delivery: Would publish, each object it found missing, different or extra, and what a delivery would do about it; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-160683) mode beside it |
| [Delivery · Root · Terraform · Applied](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-160813) | A Terraform root's card: its plan's counts and each resource the plan touches, with its action, the names of the attributes it changes and how the apply ended for it (`Badge/Quiet`: Applied success, Failed danger, Not reached neutral), and its outputs, each with its value or, for a sensitive one, `Badge/Quiet` Neutral Sensitive; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-161298) mode beside it |
| [Delivery · Root · Terraform · Failed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-164500) | The card of a failed apply: why, its plan, its resources counted by how the apply ended for them, and Terraform's error under a failed one's badge, a `Table/Cell` Two lines; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-165017) mode beside it |
| [Delivery · Root · Terraform · Nothing changed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-165125) | The card of a plan that touches nothing; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-165500) mode beside it |
| [Delivery · Root · Kubernetes · Applied](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-165568) | A Kubernetes root's card: the worst health among its objects, its namespace, its objects counted by health, and each object with its kind, what the delivery's apply did to it (`Badge/Quiet`: Created success, Configured info, Unchanged neutral, Pruned warning), health and readiness, the pruned ones last, with no health; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-166103) mode beside it |
| [Delivery · Root · Kubernetes · Pruned](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=707-173238) | A Kubernetes root the delivery didn't run but pruned the objects of, as its commit dropped it: last in Roots, with no duration, its card with no health and only its pruned objects, and its log's note saying why it has none. A teardown's Kubernetes root shows the same card, listing what it deleted, with no health or readiness though its environment's last inventory still holds them; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=707-173747) mode beside it |
| [Delivery · Root · Helm · Deployed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-166238) | A Helm root's Release card with the release's objects, each with what the revision did to it, and those it pruned, above its notes; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=675-166755) mode beside it |
| [Delivery · Many roots](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=581-133333) | A delivery's page scrolled down, with more roots than fit: the Roots card stays in view beside the log, no taller than the window, and its list scrolls on its own; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=581-133756) mode beside it |
| [Issues](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=70-3370) | The organization's open issues as a table: labels, repository, assignee, branch, last change |
| [Issues · Closed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=156-16863) | The Closed tab: done issues and canceled ones, each by its state's icon |
| [Issues · Filter set](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=156-17300) | A filter picked from its menu, which the button then names |
| [Issues · Assignee menu](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=164-20377) | The Assignee filter: anyone, you, nobody, then members, then agents |
| [Issues · Label menu](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=164-20839) | The Label filter: each label as its tag, and the way to the labels |
| [Issues · No issues yet](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=131-12658) | The organization before its first issue |
| [Issues · No open issues](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=168-20779) | Every issue closed; New issue opens the next |
| [Issues · No closed issues](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=168-21055) | The Closed tab before any issue closes |
| [Issues · No issue matches](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=168-21330) | Filters that match nothing, said back, with Clear filters |
| [Issues · 1024](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=169-22273) | Below 1100 wide the Branch column goes |
| [Issues · Principal card · Agent](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=490-119790) | Hovering an agent assignee opens its Principal card: its username, whose agent it is and what it does; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=490-120095) one too |
| [Issues · Phone](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=169-22902) | At 390: filters wrap, the table keeps Issue and Assignee |
| [Issues · Labels](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=164-19483) | The organization's labels: each as its tag, what it is for, how many issues carry it |
| [Issues · Labels · New label](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=164-20183) | Making a label, in a dialog: its name, its colour picked from swatches of its tag, its description |
| [New issue](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=131-13409) | A card of an issue's repository, title, description, assignee and labels |
| [Issue](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=15-1127) | Description, linked branches, a read-only activity timeline, properties changed from their menus, "Assign to an agent"; its comments live in the conversation pane |
| [Issue · Agent working](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=168-21606) | The task its agent works on it in, and its start in the activity |
| [Issue · More menu](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=168-21914) | Copy branch name, Copy link, and Delete issue |
| [Issue · New](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=168-22186) | An issue just opened: no description, no branch, one event |
| [Issue · 1024](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=169-22671) | Below 1100 wide the properties go under the activity |
| [Issue · Phone](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=169-23300) | At 390, stacked the same way |
| [Agents](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=68-2926) | Tabs Agents, Activity and Quotas; each agent's model, status and cap |
| [Agents · New agent](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-119895) | Making an agent, in a dialog: its name, its username (the name shaped to fit until one is typed, checked as it is typed), what it is for, its instructions and its first roles; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-120048) mode beside it |
| [Agents · Activity](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=94-5230) | What the organization's agents did, newest first |
| [Agents · Quotas](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=94-5627) | Spend this month, by agent against its cap and by model, with the tokens read from and written to the providers' caches |
| [Agents · Quotas · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=521-123443) | The same in dark |
| [Agent](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=64-2654) | Working on, Queue and History of its tasks, its settings, its Activity with each event cut to three lines and a summary's Markdown rendered, and your private chat with it |
| [Agent · Task](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=81-4443) | One task: its transcript of turns and tool calls, with what the agent and its assigner said and its summary in rendered Markdown, what it came from, and its spend against the cap, with the tokens read from and written to its provider's cache |
| [Agent · Task · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=521-123281) | The same in dark |
| [Agent · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=95-5663) | An agent with no tasks yet |
| [Agent · Repository](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=263-40209) | An agent a repository's main `/cobranch.yaml` declares: where, Open /cobranch.yaml instead of Edit, and its repository, image and permissions |
| [Agent · Retired](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=263-40706) | A repository's agent its file no longer declares: Retired, no Assign a task, its History alone and no model |
| [Repository · Settings](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=138-16990) | Settings as tabs General, Access, Secrets, Mirrors, Webhooks and Publication; the repository's name, URL name and description, its visibility, which its grants decide, and the Danger zone that deletes it |
| [Repository · Settings · Danger zone](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179110) | General at its full height, with Public access and the Danger zone below, for a viewer who manages the repository; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179780) mode beside it |
| [Repository · Settings · Delete repository](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179489) | The dialog that deletes the repository: what goes, what is torn down or archived, that its issues stay and that it can't be undone, and its URL name to type, which the Danger button waits for ([Typed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179580)); the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179838) mode beside each |
| [Repository · Settings · Delete repository · Refused](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179668) | The same once the API refused it: why, in a banner above; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=722-179976) mode beside it |
| [Repository · Settings · Access](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=215-30550) | Every role that reaches the repository, a row each: who, the role, Direct or the organization's role it comes through, since when; Revoke on the direct ones |
| [Repository · Settings · Access · Grant role](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=224-34472) | Granting a member, API key or agent one of the repository's roles, in a dialog |
| [Repository · Settings · Secrets](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=215-30983) | The repository's own secrets, which its jobs read beside the organization's |
| [Repository · Settings · Mirrors](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=291-44451) | The repository's mirrors: each remote, where it stands, how it is kept read-only and when it was last in sync; the heading's tag counts them and links here |
| [Repository · Settings · Mirrors · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=293-44732) | A repository with no mirror yet |
| [Repository · Settings · Mirrors · Add mirror](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=293-45063) | Adding a mirror on an HTTPS remote: its URL, who it signs in as, the secret that holds its token and what it does with drift |
| [Repository · Settings · Mirrors · Add mirror · SSH](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=293-45200) | Adding one on an SSH remote, which also takes the host key the remote must present and a private key for a secret |
| [Repository · Settings · Mirrors · Review plan](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=293-45343) | What a waiting mirror's sync would overwrite, delete and create on its remote, confirmed with a Danger button |
| [Repository · Settings · Mirrors · History](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=293-45489) | A mirror's syncs: what made each due, how it ended, what it did and what it found that someone else wrote; a dialog with Close alone |
| [Repository · Settings · Webhooks](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-93810) | The repository's own webhooks, which post its events beside the organization's: each receiver, how it posts, the events it wants, the branches and issues it watches, and its last delivery |
| [Repository · Settings · Webhooks · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94962) | The same in dark |
| [Repository · Settings · Reviewers](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=467-109195) | Every reviewer of the repository's pushes, read-only: the organization's whose repositories take it, then main's `/cobranch.yaml` entries in the file's order; each agent with Required and the first line of its instructions, the pushes it reviews, and where it is defined, linked (the organization's Settings › Reviewers, or the file's line); an entry naming no agent tagged "No such agent"; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=467-109637) mode beside it |
| [Repository · Settings · Reviewers · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=467-109718) | A repository no reviewer reviews: where reviewers are defined |
| [Repository · Settings · Loading next page](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=415-86295) | Access while the next page loads: it stays as it is, and the page-progress line grows from the left along the top of the window |
| [Repository · Settings · Loading next page · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=415-86363) | The same in dark |
| [Repository · Issues](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=138-16506) | The organization's issues about the repository, under tabs Open, Closed and All, filtered by assignee and label |
| [Repository · Agents](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=263-39603) | The agents the repository's main `/cobranch.yaml` declares: model, image, secrets, permissions and tasks, and those retired |
| [Repository · Artifacts](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=75-3941) | What agents generated for the repository: documents, diagrams, reports and pages |
| [Artifact](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=75-4455) | The document, About, Access and Versions; Share, Download and Edit |
| [Settings · General](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=107-7859) | Settings as tabs; the organization's name, slug and issue key, who joins with what role, its identity providers, and the Danger zone that deletes it |
| [Settings · General · Delete organization](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=251-39366) | Deleting the organization, in a dialog that says what goes and waits for its name |
| [Settings · General · Delete organization · Typed](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=251-39767) | The same dialog once the name is typed, its button enabled |
| [Settings · Members](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=13-554) | A request to join, members with roles, invited people |
| [Settings · Members · Principal card](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=490-119441) | Hovering a member opens their Principal card: their username and Person; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=490-119754) one too |
| [Settings · Roles](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=107-8281) | Built-in and custom roles, each a set of permissions |
| [Settings · API keys](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=109-8694) | The organization's keys with their roles and secrets, made, rotated and revoked, their roles changed from the Role column as a member's are |
| [Settings · API keys · Roles menu](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=278-42044) | A key's roles menu open, two roles checked and not yet saved |
| [Settings · API keys · Roles saving](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=280-549) | A key's roles saving after its menu closed: the new role with a spinning loader-circle |
| [Settings · API keys · New key](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=109-9086) | Making a key, in a dialog, and its secret shown once |
| [Settings · Connected apps](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-97276) | For Owners: the apps that act in the organization, each with the member who let it, what it may do and where, when it was approved and when it last acted |
| [Settings · Connected apps · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-97634) | The same in the dark theme |
| [Settings · Connected apps · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=450-102768) | An organization where no app acts yet |
| [Settings · Connected apps · Empty · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=450-103078) | The same in the dark theme |
| [Settings · Secrets](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=109-9367) | The organization's own secrets, which its repositories' jobs share |
| [Settings · Secrets · Add secret · Long value](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=254-39928) | Adding a secret whose value is long (a kubeconfig): the value scrolls inside its field, which stops at 320px, and the dialog keeps its actions in reach |
| [Settings · Webhooks](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-91266) | The organization's webhooks: each receiver, how it posts (the event as JSON or wrapped as text, its sealed headers' names), the events it wants as tags or Every event, the branches and issues it watches on an Only line, and how its last delivery went; Deliveries, Change and Delete |
| [Settings · Webhooks · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94588) | The same in dark |
| [Settings · Webhooks · Add webhook](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-91729) | Adding a webhook, in a dialog: its receiver's HTTPS URL, the events in two columns, the branches and issues it watches, the body as JSON or wrapped as text, and up to four headers whose values are sealed, or copied from the same header of another webhook |
| [Settings · Webhooks · Add webhook · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94660) | The same in dark |
| [Settings · Webhooks · Change webhook](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-92216) | Changing one: the branches and issues it watches, its sealed headers by name, kept unless a new value is typed, headers copied from another webhook, and New signing secret |
| [Settings · Webhooks · Change webhook · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=463-106577) | The same in dark |
| [Settings · Webhooks · Signing secret](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-92686) | A webhook's signing secret, shown once above the list, with Copy and I copied it |
| [Settings · Webhooks · Signing secret · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94878) | The same in dark |
| [Settings · Webhooks · Deliveries](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-93043) | A webhook's newest deliveries, in a dialog: when each event was queued, its kind, how it stands and what answered its tries |
| [Settings · Webhooks · Deliveries · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-94775) | The same in dark |
| [Settings · Webhooks · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=437-93534) | An organization with no webhook yet |
| [Settings · Reviewers](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=466-107700) | The organization's reviewers: each agent with Required and the first line of its instructions, the pushes it reviews (every push, or its repositories, branches and paths, `!` leaving out), the repositories it takes today, and Change and Delete for an admin; Add reviewer in the heading; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=467-108219) mode beside it |
| [Settings · Reviewers · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=466-109322) | An organization with no reviewer: nothing reviews its pushes until it names one, with Add reviewer; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=467-108406) mode beside it |
| [Settings · Reviewers · Add reviewer](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=466-108113) | Adding a reviewer, in a dialog: the agent, Required, the repositories, branches and paths it reviews (a pattern a line), its instructions, the files of main it reads as instructions and the most diff lines it reads; [Change reviewer](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=466-108548) is the same, filled, and [Delete reviewer](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=466-108942) asks first; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=467-108300) mode beside it |
| [Settings · Usage](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=109-9789) | What the organization uses against the installation's limits, and each repository's Git data |
| [Settings · Agents](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=95-6091) | The organization's agents and their settings, its username beside its name, then its repositories' agents, read-only |
| [Settings · Agents · Grant a role](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=539-123497) | Giving an agent a role at the organization or on one of its repositories, picked under Scope; each of its grants, the organization's included, is revoked from its row |
| [Settings · Agents · Grant a role · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=539-123705) | The same in dark |
| [Settings · Agents · Pick a model](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=521-122036) | The model picker: the catalog's models by provider, with their input and output prices |
| [Settings · Agents · Model not in the catalog](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=519-121683) | An agent on a model the installation's catalog lacks: tagged in the list, and its picker in error until another is picked |
| [Settings · Agents · Model not in the catalog · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=521-122732) | The same in dark |
| [Settings · Models](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=71-3605) | Providers (a secret and the models the installation's catalog brings for it) and those models, read-only, under a filter: their prices per million tokens, the agents on each and the default, with a tag on one the catalog no longer lists or its provider retires; no cap, which is each agent's |
| [Settings · Models · Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=518-121344) | The same in dark |
| [Settings · Models · Make default](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=518-121490) | A model's menu, which makes it the default |
| [Settings · Models · Empty](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=92-4960) | Models before any provider is added |
| [Account · Change username](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-117382) | Account's Profile names the username, whose button changes it in a dialog that checks the name as it is typed: [Taken](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-117687) says so; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=492-117536) mode beside each |
| [Person](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=506-119914) | A person's page at `/@username`: Avatar 40, their name and @username, and a Profile card with the username and the organizations the viewer shares with them; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=506-120719) one too |
| [Person · Not found](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=506-120254) | A username no one holds, or one the viewer shares no organization with: an Empty state, "No one goes by @nobody here"; the [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=506-120741) one too |

Deleting a repository, each Figma screen beside the Console as built, at 1440 wide, light above dark. The Console ran on demo data, in a private organization, so Make public waits there:

[![A repository's Danger zone: the Figma screen beside the Console, light and dark](repository-deletion/zone.webp)](repository-deletion/zone.webp)

[![Deleting a repository, before its URL name is typed: the Figma screen beside the Console, light and dark](repository-deletion/delete.webp)](repository-deletion/delete.webp)

[![Deleting a repository, its URL name typed: the Figma screen beside the Console, light and dark](repository-deletion/typed.webp)](repository-deletion/typed.webp)

[![Deleting a repository, refused: the Figma screen beside the Console, light and dark](repository-deletion/refused.webp)](repository-deletion/refused.webp)

The cards of a delivery's roots, each Figma screen beside the Console as built, at 1440 wide, light above dark. The Console ran on demo data, with the delivery's API answers set to each screen's content; the Terraform, Kubernetes and Helm roots' are their cards alone, drawn by the Console's own module and stylesheets from each screen's content, and the Kubernetes root the delivery didn't run is its page's columns, drawn by the Console's own delivery page from API answers set to the screen's content:

[![An image root, published: the Figma screen beside the Console, light and dark](delivery-roots/image-published.webp)](delivery-roots/image-published.webp)

[![An image root after a look for drift: the Figma screen beside the Console, light and dark](delivery-roots/image-drift.webp)](delivery-roots/image-drift.webp)

[![An image root of a dry delivery: the Figma screen beside the Console, light and dark](delivery-roots/image-dry.webp)](delivery-roots/image-dry.webp)

[![A bucket root, published, with a long list: the Figma screen beside the Console, light and dark](delivery-roots/bucket-published.webp)](delivery-roots/bucket-published.webp)

[![A bucket root of a dry delivery: the Figma screen beside the Console, light and dark](delivery-roots/bucket-dry.webp)](delivery-roots/bucket-dry.webp)

[![A Terraform root, applied: the Figma screen beside the Console, light and dark](delivery-roots/terraform-applied.webp)](delivery-roots/terraform-applied.webp)

[![A Terraform root whose apply failed: the Figma screen beside the Console, light and dark](delivery-roots/terraform-failed.webp)](delivery-roots/terraform-failed.webp)

[![A Terraform root with nothing to change: the Figma screen beside the Console, light and dark](delivery-roots/terraform-unchanged.webp)](delivery-roots/terraform-unchanged.webp)

[![A Kubernetes root, applied: the Figma screen beside the Console, light and dark](delivery-roots/kubernetes-applied.webp)](delivery-roots/kubernetes-applied.webp)

[![A Helm root, deployed: the Figma screen beside the Console, light and dark](delivery-roots/helm-deployed.webp)](delivery-roots/helm-deployed.webp)

[![A Kubernetes root the delivery didn't run, its objects pruned: the Figma screen beside the Console, light and dark](delivery-roots/kubernetes-pruned.webp)](delivery-roots/kubernetes-pruned.webp)

A link to a message, opened: each Figma screen beside the Console as built, at 1440 wide, light above dark. The Console ran signed in on demo data, its branch's threads and replies posted through the REST API, and opened each message's link as the API answers it; the last is another member opening a link to a note in the owner's own conversation about the organization, so its Console side is the organization's page rather than a branch's:

[![Files changed at a link to a reply on lines: the Figma screen beside the Console, light and dark](conversations/message-links/files-changed.webp)](conversations/message-links/files-changed.webp)

[![A branch at a link to a message of its conversation, another message pointed at: the Figma screen beside the Console, light and dark](conversations/message-links/overview.webp)](conversations/message-links/overview.webp)

[![A link to a message the viewer can't see: the Figma screen beside the Console, light and dark](conversations/message-links/not-here.webp)](conversations/message-links/not-here.webp)

[![A Helm root's uninstall, with the objects it deleted: the Figma card beside the Console's, light and dark](delivery-roots/helm-uninstalled.webp)](delivery-roots/helm-uninstalled.webp)

[![A teardown's Kubernetes root, with the objects it deleted: the Figma card beside the Console's, drawn from a torn-down environment's last inventory, light and dark](delivery-roots/kubernetes-teardown.webp)](delivery-roots/kubernetes-teardown.webp)

An environment of tags, each Figma screen beside the Console as built, at 1440 wide, light above dark. The Console ran on demo data, with the API's answers set to each screen's content:

[![The Delivery page with an environment of tags among the others, and the target that delivers tags: the Figma screen beside the Console, light and dark](tag-environments/delivery.webp)](tag-environments/delivery.webp)

[![An environment of tags' card, with the tag it runs and its deliveries: the Figma screen beside the Console, light and dark](tag-environments/environment.webp)](tag-environments/environment.webp)

[![A tag's delivery, which publishes the commit's image under the tag's name: the Figma screen beside the Console, light and dark](tag-environments/delivery-page.webp)](tag-environments/delivery-page.webp)

Error states are drawn beside the screen they belong to.

### Sign in

![Sign in](design-system/sign-in.png)

### Sign up: organization

![Sign up, organization step](design-system/sign-up.png)

### Authorize

[![Authorize](design-system/authorize.png)](design-system/authorize.png)

### Account · Connected apps

[![Account, Connected apps](design-system/account-connected-apps.png)](design-system/account-connected-apps.png)

### Overview

![Overview](design-system/overview.png)

### Activity

![Activity](design-system/activity.png)

### Repositories

![Repositories](design-system/repositories.png)

### Repository

![Repository](design-system/repository.png)

[![Repository, its archived branches](design-system/repository-archived.png)](design-system/repository-archived.png)

### Branch

![Branch, light](design-system/branch.png)

![Branch, dark](design-system/branch-dark.png)

[![Branch, archived](design-system/branch-archived.png)](design-system/branch-archived.png)

[![Branch, archived, restoring it](design-system/branch-archived-restore.png)](design-system/branch-archived-restore.png)

[![Branch, archived, deleting it for good](design-system/branch-archived-delete.png)](design-system/branch-archived-delete.png)

### Issues

![Issues](design-system/issues.png)

### Issue

![Issue](design-system/issue.png)

### Agents

![Agents](design-system/agents.png)

### Agents · Activity

![Agents, Activity tab](design-system/agents-activity.png)

### Agents · Quotas

![Agents, Quotas tab](design-system/agents-quotas.png)

### Agent

![Agent](design-system/agent.png)

### Agent · Task

![Agent, one task](design-system/agent-task.png)

### Agent · Empty

![Agent with no tasks](design-system/agent-empty.png)

### Repository · Artifacts

![Repository, Artifacts tab](design-system/artifacts.png)

### Artifact

![Artifact](design-system/artifact.png)

### Settings · Members

![Settings, Members tab](design-system/settings-members.png)

### Settings · Connected apps

[![Settings, Connected apps tab](design-system/settings-connected-apps.png)](design-system/settings-connected-apps.png)

### Settings · Agents

![Settings, Agents tab](design-system/settings-agents.png)

### Settings · Models

[![Settings, Models tab](design-system/settings-models.png)](design-system/settings-models.png)

![Settings, Models tab, before any provider](design-system/settings-models-empty.png)

## Design to code

The Figma file is the source of truth, and the Console follows it, never leads.

1. **A visual change starts in Figma.** A colour, size, radius, text style, shadow, component or screen changes in the
   file first, and the file is where it is reviewed. A value that isn't a token is a Figma change, never a CSS one.
2. **Tokens flow one way, by export.** Every variable carries its CSS name in Figma's `codeSyntax`.
   [`figma-export.js`](https://github.com/arikkfir-org/cobranch/blob/main/web/console/tools/figma-export.js) exports the variables and the text and effect styles
   to `tokens.json`, and `go generate` writes
   [`tokens.css`](https://github.com/arikkfir-org/cobranch/blob/main/web/console/public/assets/tokens.css) from it;
   nobody edits `tokens.css` by hand, and CI fails when it differs from the export. A pull request that changes it names
   the Figma change it carries. The steps are in the tools'
   [README](https://github.com/arikkfir-org/cobranch/blob/main/web/console/tools/README.md). The Back-office's image
   takes the Console's `tokens.css`, typefaces and marks when it is built, so one export reaches both.
3. **Components map one to one.** Each Figma component is one class of the Console's component stylesheet, named after
   it. A page composes those classes and writes no component CSS of its own, so a component fix reaches every page.
4. **Screens are the acceptance test.** A page group is done when the Console matches its Figma screen at 1440 wide,
   light and dark, shown side by side in the pull request.
5. **Code never leads.** When the code needs what the file lacks (a state, an empty or error screen), the file gets it
   first. A forced divergence is said in the pull request and corrected in the file in the same unit of work.

**From a Figma variable to a CSS custom property to the Console, one way**

![From a Figma variable to a CSS custom property to the Console, one way](design-system/code.svg)

Semantic colours are `--color-*` custom properties (`bg/canvas` is `var(--color-bg-canvas)`), and spacing, sizes, radii
and primitives keep their own prefixes (`var(--space-16)`, `var(--radius-lg)`, `var(--gray-900)`). Text styles are
`font` shorthands with their tracking beside them (`font: var(--text-body-medium)`,
`letter-spacing: var(--text-body-medium-tracking)`), and effect styles `box-shadow` values (`var(--shadow-focus-ring)`).
Light applies by default; dark applies with `data-theme="dark"` on the root element, or with the system's dark
preference unless `data-theme="light"`.

```css
.card {
  background: var(--color-bg-surface);
  border: 1px solid var(--color-border-default);
  border-radius: var(--radius-lg);
  padding: var(--space-16);
}
```

## Decisions

| Question | Decision |
| --- | --- |
| Is violet right for AI, or should agents share the interface's ink? | Violet, for agents and AI work only (2026-10-27) |
| Should a branch with changes requested be Blocked, or a softer state of its own? | Blocked (2026-10-27) |
| Is Inter the face, or does Cobranch need a typeface of its own for the logo and headings? | Inter for the interface, JetBrains Mono for code, names and ids (2026-11-04) |
| Evolve the file, or start again? | Evolve it (2026-11-04) |
| What colour is the primary action? | Blue; ink stays for text and the mark (2026-11-04) |
| Light, dark, or both? | Both, equal: the system decides, and a person may override it (2026-11-04) |
| What is the shell? | A sidebar and a top bar, both fixed (2026-11-04) |
| How dense? | Comfortable: 36 px rows (2026-11-04), table rows too (2026-11-05), each above its divider |
| What is the mark? | A person and an agent on one trunk, in an ink square, from 24 px; the branch graph at 16 px and as the favicon (2026-11-04) |
| Where does the system live in code? | `tokens.css` and a component stylesheet in the Console; Figma stays the source (2026-11-04) |
| How are settings laid out? | Tabs, scoped to the organization (2026-11-04) |
| Which radii? | 4, 6, 8 and 12 (2026-11-04) |
| How is a status shown in a list? | A tinted pill by default, a quiet dot and word in lists (2026-11-04) |
| Is a table always in a card? | Only when the card holds more than the table (2026-11-04) |
| Where do labels go? | Above their fields (2026-11-04) |
| Where does a conversation live? | One pane on the right, whose subject follows the page (2026-11-04) |
| Tables or rich rows for lists? | Proposed: tables for organization-level lists, rich rows inside a page |
| How does an agent's spend show? | On each task row of the agent's page, against its cap, and the month so far on its facts (2026-11-05) |
| How are models capped? | They aren't: the cap per task is each agent's, and models carry prices only (2026-11-05) |
| Where do artifacts appear? | Proposed: a tab on their repository, and posted into the conversation that asked for them |
| Who may see an artifact? | Proposed: grants to the repository's members, the organization, people and agents, each view or edit |

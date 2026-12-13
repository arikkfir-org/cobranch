# Cobranch Markdown diffs

> **Snapshot.** This design lives in its [Markdown diffs page](https://claude.ai/artifact/JDmVZGcAxkj1HMqmVRPR3q),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-13, and synced
> again once Cobranch's shape settles.

**Status**: Agreed 2026-12-13 · [ENG-381](https://linear.app/arikkfir/issue/ENG-381) ·
[ENG-382](https://linear.app/arikkfir/issue/ENG-382) · [ENG-383](https://linear.app/arikkfir/issue/ENG-383) · Builds on
[code browsing](code-browsing.md) · No migration · Three slices

A diff shows a Markdown file as lines of source, so a reader has to render it in their head to see what the document now
says. Every Markdown file in a diff gets a Preview: the document rendered, with what was added, removed and changed
marked on it.

## The screen

**Preview: the README rendered, with what the commit changed marked on it**

[![Preview: the README rendered, with what the commit changed marked on it](markdown-diffs/screen.png)](markdown-diffs/screen.png)

The Figma screen. Click it to read it at full size.

- **Every Markdown file in a diff gets Source and Preview**, in its card's header. Source is the diff of its lines, as
  today. Preview is the document rendered, with what changed marked on it.
- **Everywhere a diff shows**: a commit's page, a branch's Files changed and an archived branch's, for members and
  visitors alike. They share one view, so they get it together.
- **Source shows first.** Line numbers, threads and review comments live there. The browser remembers the last choice
  for every Markdown file, as it remembers Unified or Split.
- **The card keeps what it has**: Collapse, Viewed, the pinned header, Full file and the menu work the same in both
  views.
- **A file added or deleted** previews as the plain document, without marks: all of it is the change.
- **In Figma:** Commit · Markdown preview, its Dark and its Split, on the [design system](design-system.md)'s Screens
  page. The owner agreed to them on 2026-12-13.

**The same in the dark theme**

[![The same in the dark theme](markdown-diffs/screen-dark.png)](markdown-diffs/screen-dark.png)

## What is marked

**Blocks are paired first; only the blocks that differ are compared word by word**

![Blocks are paired first; only the blocks that differ are compared word by word](markdown-diffs/marks.svg)

Lists, tables and quotes are paired item by item, row by row, so one changed cell doesn’t mark the whole table.

| What changed | How Preview shows it |
| --- | --- |
| Words in a paragraph, heading, list item or table cell | The block gets a blue bar; removed words are struck through on red, added words sit on green |
| A block added: a paragraph, heading, list item, table row, code block, image | The whole block on green, with a green bar |
| A block removed | The whole block struck through on red, with a red bar, where it used to be |
| Lines of a code block | The changed lines inside the block, red and green, as Source draws lines |
| A Mermaid diagram's source | The old diagram marked removed, then the new one marked added: a diagram is one unit, never marked inside |
| An image replaced | The old image marked removed, then the new one marked added |
| A link's target, with the same text | The link marked changed; hovering it names the old target |
| Formatting only: bold, italics, a heading's level | The text marked changed |
| A block moved | Removed where it was and added where it is. Moves are not tracked |

A change that leaves the rendered document the same, such as rewrapped lines, shows nothing in Preview and says so: "No
visible changes. See Source."

## Unchanged parts and Split

**Split: the old document beside the new one**

[![Split: the old document beside the new one](markdown-diffs/split.png)](markdown-diffs/split.png)

The two sides are two documents, so their blocks don’t line up row by row.

- **Unchanged stretches fold**, as they do in Source: each change shows with one unchanged block before and after it,
  and a row in between counts what is folded. A click on the row opens it in place.
- **Full file**, the card's existing button, opens every fold, or folds them again.
- **Unified** is one document with both the removed and the added marks.
- **Split** is the old document on the left with what was removed, and the new one on the right with what was added.

## How it is made

**One read per file: the API renders both sides, compares them and answers one marked document**

![One read per file: the API renders both sides, compares them and answers one marked document](markdown-diffs/read.svg)

A diff that holds no Markdown file, or whose viewer never opens Preview, costs nothing new.

- **The server makes it.** The API renders the old file and the new file with the renderer that [code
  browsing](code-browsing.md) already uses, compares the two results block by block, then word by word inside the blocks
  that differ, and answers one HTML document with the marks in it.
- **One request per file, when its viewer opens Preview**:
  `GET /v1/orgs/{org}/repos/{repo}/markdown-diff?base=&head=&path=&oldPath=`, with `repo.read`, open to visitors on
  public repositories. GraphQL gets the same as `markdownDiff`. The answer is the document (`html`), whether it changed
  (`changed`), the two commits and the two paths; it has an `ETag`, and never changes for the same two commits. A
  visitor's request counts as a costly read, as a diff's does ([public access](public-access.md)).
- **The Console shows it in the frame it shows every rendered document in**: no script runs, nothing loads from outside
  but images. Folds are `<details>` elements, so they open without script.
- **Limits.** A file the diff calls binary or too large has no Preview. Each side is read up to 1 MiB, as a file's page
  reads it.

## Comments

Comments stay on Source lines. Preview is for reading: it takes no new comment. When the file's lines carry threads or
drafted review comments, Preview says how many and links to Source, so none is missed.

## Decisions

| # | Decision | Rejected |
| --- | --- | --- |
| M1 | Source and Preview per Markdown file; Source first, the last choice remembered in the browser | Preview first: a review comments on lines, which only Source has |
| M2 | One rendered document with the changes marked on it | Old and new rendered side by side with no marks: the reader hunts for the difference |
| M3 | The server compares the two rendered documents | Comparing in the browser: a second implementation, and the frame runs no script. Marking the Markdown source and rendering that: marks break tables, links and code blocks |
| M4 | A request of its own per file, on demand | Sending the HTML inside every diff: each diff would pay to render all its Markdown files, opened or not |
| M5 | Unchanged stretches fold; Full file opens them | Always the whole document: one typo in a long README is hard to find |
| M6 | Split shows the old document beside the new one | Preview ignoring the layout switch: one control that sometimes does nothing |
| M7 | Comments stay on Source lines | Commenting on rendered blocks: needs every block mapped back to its lines. It can follow if wanted |
| M8 | No move tracking | Detecting moved blocks: more code than it earns for documents |

## Security and failure modes

| What could go wrong | What holds it |
| --- | --- |
| A document fakes a change mark | Marks are classes the sanitizer strips from every document, added by the server after sanitizing. A document's own `<ins>` and `<del>` render without the colours |
| The marked HTML runs or loads something | It is built only from the two sanitized documents, and shows in the same sandboxed frame under the same Content Security Policy |
| A viewer reads a file they may not | The request takes `repo.read` and reads only commits of that repository, as the diff does |
| A huge or hostile document makes the comparison slow | Each side stops at 1 MiB; past a fixed number of blocks the comparison marks whole blocks without looking inside them |
| The preview can't be made | The card says why and stays on Source; the rest of the diff is untouched |

## Slices

**Three slices, each shipped on its own**

![Three slices, each shipped on its own](markdown-diffs/slices.svg)

| # | Slice | Done when |
| --- | --- | --- |
| 1 | The API answers a Markdown file's rendered diff, REST and GraphQL | A request for two commits and a path answers the marked HTML; nothing calls it yet |
| 2 | The Console shows Source and Preview on Markdown files in every diff, Unified | Preview shows the whole document with its marks on a commit, a branch and an archived branch, light and dark, as Figma draws it |
| 3 | Unchanged parts fold, Full file opens them, and Split shows old beside new | A one-word change in a long README shows that paragraph and its neighbours; Split shows two documents |

Each slice ships on its own and is reverted by reverting its pull request. No migration, no setting, no manual step. As
three slices this is a Linear project of three issues.

Cobranch is a Kfirs project, created by Arik Kfir.

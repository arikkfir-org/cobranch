# Cobranch Mermaid diagrams

> **Snapshot.** This design lives in its [Mermaid diagrams page](https://claude.ai/artifact/4rVUtejbZKvFW7Q95U7CNZ),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-13, and synced
> again once Cobranch's shape settles.

**Status**: Agreed 2026-12-13 · Builds on [code browsing](code-browsing.md) · No API change, no migration · Three slices

Our designs lead with Mermaid diagrams, and the Console shows each one as a block of code. Every Markdown view draws a
`mermaid` block as its diagram, in the Console's own look, without letting a document run anything.

## The screen

**A Markdown file's Preview: the mermaid block drawn as its diagram**

[![A Markdown file's Preview: the mermaid block drawn as its diagram](mermaid-diagrams/screen.png)](mermaid-diagrams/screen.png)

The Figma screen. The diagram is the one that shows as code in `kfirs/infra` today. Click it to read it at full size.

- **A fenced `mermaid` block draws as its diagram**, where the block was. Today it shows as code.
- **In the document's own look**: the design system's colours and typeface, light and dark. It redraws when the theme
  changes.
- **No controls on it.** It sits in the text like an image.
- **Every diagram type Mermaid has**: flowcharts, sequence, state, class and entity diagrams, Gantt charts and the rest.
- **In Figma:** File · Markdown · Diagram, its Dark, Diagram can't be drawn, Diagram at full size, and Branch · Chat ·
  Diagram with its Dark, on the [design system](design-system.md)'s Screens page.

**The same in the dark theme**

[![The same in the dark theme](mermaid-diagrams/screen-dark.png)](mermaid-diagrams/screen-dark.png)

## Where diagrams draw

| Markdown view | Draws diagrams | Slice |
| --- | --- | --- |
| A Markdown file's Preview | Yes | 1 |
| A README, on a repository's page and on a folder's | Yes | 1 |
| An issue's description | Yes | 1 |
| A branch's description ([ENG-379](https://linear.app/arikkfir/issue/ENG-379)) | Yes | 1 |
| A Markdown artifact | Yes | 1 |
| A Markdown file's Preview in a diff ([Markdown diffs](https://claude.ai/artifact/JDmVZGcAxkj1HMqmVRPR3q), [ENG-382](https://linear.app/arikkfir/issue/ENG-382)) | Yes, with the diff's marks: an added diagram on green, a removed one on red, a changed one as the old then the new | 1 |
| Chat messages, comments on lines, reviews | Yes | 3 |
| A file's Source view, a diff's Source view, the text box being typed in | No: they show the source | |

Members and visitors get the same.

## When a diagram can't be drawn

**A diagram with a mistake stays as its source, with the reason**

[![A diagram with a mistake stays as its source, with the reason](mermaid-diagrams/error.png)](mermaid-diagrams/error.png)

The block stays as its source, with one line above it that says why. The rest of the document is untouched. The same
happens when the diagram is too large or takes too long:

| Limit | Value |
| --- | --- |
| A diagram's source | 50,000 characters |
| A flowchart's edges | 500 |
| Time to draw one diagram | 10 seconds |

## At full size

**A click opens a shrunk diagram at full size**

[![A click opens a shrunk diagram at full size](mermaid-diagrams/full.png)](mermaid-diagrams/full.png)

A diagram wider than the text column is shrunk to fit. A click opens it at full size over the page; Esc or a click
outside closes it. A diagram that already fits does nothing on click. Enter or Space on a focused diagram opens it too.
The panel holds the drawing in a frame that runs no script, as its document's does, and scrolls when the drawing is
larger than the window.

## How it is made

**Mermaid runs where it can touch nothing; the drawing shows where nothing runs**

![Mermaid runs where it can touch nothing; the drawing shows where nothing runs](mermaid-diagrams/boundary.svg)

The dashed arrow is Mermaid's answer. Messages are the only thing that crosses into or out of the renderer frame.

- **The browser draws it, with Mermaid.** Mermaid measures text and lays the diagram out with a browser's engine, so it
  can't run in the API's Go servers.
- **Mermaid runs in a frame of its own.** That frame may run script, and nothing else: it has no origin, so it holds no
  session, no cookie and no storage, and its Content Security Policy lets it call nowhere. It is given a diagram's
  source and answers an SVG, or an error.
- **The drawing goes into the document's frame, which still runs no script.** The Console first strips the SVG of links,
  scripts and embedded HTML.
- **The API does not change.** It already answers the block as code marked `language-mermaid`. REST, GraphQL and agents
  keep reading the source.
- **Chat messages, comments and reviews are not framed**, so there each diagram gets a small no-script frame of its own
  (slice 3): the message's other blocks stay the page's own elements, and the frame sits among them, as tall as its
  drawing.

**A document with a diagram: nothing changes until the Console finds the block**

![A document with a diagram: nothing changes until the Console finds the block](mermaid-diagrams/draw.svg)

A change of theme repeats the last three steps for each diagram on the page.

- **Loaded only when needed.** A page whose documents hold no diagram loads nothing new. A flowchart loads about 2 MB of
  Mermaid, once; the browser keeps it.
- **Mermaid ships with the Console's image**, pinned at 12.4.1 (MIT) in a lock file with its checksum, so Dependabot's
  security updates reach it. Nothing is fetched from another host at run time.
- **Two changes to the Console's server:** it answers its static files to any origin, which the origin-less frame needs
  to load Mermaid and the typefaces, and it compresses them. The files are public already.

## Decisions

| # | Decision | Rejected |
| --- | --- | --- |
| D1 | The browser draws, with Mermaid | Drawing on the server: needs a headless browser in the API's image or a new workload |
| D2 | Mermaid runs in its own script-only frame with no origin and no network | Running it in the Console's page: a flaw in Mermaid would act with the viewer's session. Allowing script in the document's frame: the untrusted document would run beside it |
| D3 | The drawing is an SVG inside the document's no-script frame | An image of the SVG: it can't use the Console's typeface, so labels overflow their boxes |
| D4 | No API change; the block stays code in the API's HTML | The server marking diagram blocks: nothing needs it |
| D5 | Colours and typeface from the design system; one look for every diagram | Mermaid's own themes: they clash with the page, and the dark one is a different palette |
| D6 | A diagram that can't be drawn stays as source with the reason | Mermaid's own error picture: large and says less |
| D7 | Click opens a shrunk diagram at full size | Pan and zoom controls on every diagram: more interface than a document needs |
| D8 | Mermaid comes in the Console's image from a lock file | Committing 5.7 MB of built files to the repository. Loading from a CDN: an installation must work with no outside host |

## Security and failure modes

| What could go wrong | What holds it |
| --- | --- |
| A diagram's text exploits a flaw in Mermaid | Mermaid runs with no origin and no network: it can read nothing of the viewer's and send nothing anywhere. Its strict mode also turns off a diagram's own click actions and HTML |
| The answered SVG carries script, a link or HTML | The Console strips them, and the SVG lands in the frame that runs no script and loads only images. The frame's links are followed only when they are web addresses |
| A diagram never finishes drawing | After 10 seconds the Console drops the frame, starts a new one for the next diagram and leaves this one as source |
| Mermaid fails to load | Diagrams stay as source, as they show today |
| A diagram tracks who views it | It can load nothing. An image inside one loads as a Markdown image already does |

## Slices

**Three slices, each shipped on its own**

![Three slices, each shipped on its own](mermaid-diagrams/slices.svg)

Slices 2 and 3 each need only slice 1.

| # | Slice | Done when |
| --- | --- | --- |
| 1 | Diagrams draw in every framed document: files, READMEs, issues, branch descriptions, Markdown artifacts, and a diff's Preview. Light and dark, with the can't-be-drawn state | The diagram in `kfirs/infra`'s `docs/designs/cobranch-app.md` draws on cobranch.app in both themes, as Figma draws it |
| 2 | A shrunk diagram opens at full size on click | A wide diagram opens over the page and closes with Esc |
| 3 | Diagrams draw in chat messages, comments on lines and reviews | An agent's message with a `mermaid` block shows the diagram |

Each slice ships on its own and is reverted by reverting its pull request. No migration, no setting, no manual step.
Slice 1 adds the Diagram component to the Figma file first and corrects the [code browsing](code-browsing.md) design's
Markdown section. The slices are [ENG-387](https://linear.app/arikkfir/issue/ENG-387),
[ENG-388](https://linear.app/arikkfir/issue/ENG-388) and [ENG-389](https://linear.app/arikkfir/issue/ENG-389).

**With Markdown diffs.** Agreed with that thread: its Preview keeps a `mermaid` block whole, never marked line by line,
and puts its added, removed or changed mark on the block. The Console carries that mark onto the drawing. Whichever of
slice 1 and [ENG-382](https://linear.app/arikkfir/issue/ENG-382) lands second wires it.

Cobranch is a Kfirs project, created by Arik Kfir.

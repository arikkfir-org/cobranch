# Repository icons

**Status**: Asked by the owner 2026-12-18 · [ENG-471](https://linear.app/arikkfir/issue/ENG-471), reworked by [ENG-473](https://linear.app/arikkfir/issue/ENG-473) · Worked out by the Git servers; no new workload

A repository's icon says what the repository is. The organization's default model reads the README's text and picks one icon from a fixed set of the Console's icons. The Console shows that icon in place of the folder glyph in the sidebar. A repository keeps the folder glyph when it has no README, when its organization has no default model, or when the model's answer names no icon of the set.

## What the model reads and answers

Cobranch reads the README at the root of `main`: the same file the repository's page shows, under any of its usual names (`README.md`, `readme.txt` and the like). It must be text. Cobranch sends at most its first 16 KiB.

The model gets one question. The system message tells it to answer with one icon name and nothing else. The prompt lists the icon names, then the README's text. Cobranch trims quotes, backticks and a full stop from the answer and lowercases it. An answer that is not in the list counts as no icon. The repository then keeps the folder glyph, and the README isn't sent again until it changes.

The set is 164 icons from [Lucide](https://lucide.dev), the Console's icon library, version 1.94.0 (ISC licence). They cover common kinds of project, such as `rocket`, `database`, `book-open`, `server`, `globe`, `bot` and `ship`, and `folder-git-2`, the default. The Go list (`internal/services/code/repositoryicons.go`) and the Console's drawings (`lib/repository-icons.js`) hold the same names, and a test fails when they differ. Each icon is a component on the Figma file's Icons page.

## When a repository is due

```mermaid
flowchart TD
    A[main moves, or the 5-minute sweep] --> B{main's head differs from the recorded commit?}
    B -- yes --> R[read the README at main's head]
    B -- no --> C{a README was read, and the model that picked<br/>its icon is no longer the default?}
    C -- yes --> R
    C -- no --> K[nothing to do]
    R --> D{a README, and a default model that counts?}
    D -- no --> F[record the commit and the README; folder glyph]
    D -- yes --> E{same README, picked by the same model?}
    E -- yes --> G[keep the icon; record the new commit]
    E -- no --> M[ask the default model, record its spend]
    M --> H[record the icon and the model that picked it]
```

- Table `repository_icons` holds one row per repository. The row has the commit of `main` it was worked out at, the README's blob ID, the icon (`""` for the folder glyph), the model that picked it (`provider/model`) and when the last pick failed.
- A repository is due when `main`'s head differs from the recorded commit, or when it has no row yet. So a new repository, a push, a merge through the API and a repository that existed before this change are all due the same way.
- A repository is also due when it has a README and the model that picked its icon is not the organization's default model. So setting, changing or clearing the default model picks every icon again.
- A default model counts only when the organization has its provider and the catalog lists it. Cobranch can't call any other model. Without this rule, its repositories would be due again and again.
- A push that leaves the README as it was doesn't ask the model again. Cobranch compares the README's blob ID.
- A pick can fail at the model, at its key or at the Git server. Cobranch records the failure, and that repository waits an hour before its next try. Other repositories go on.

## How it runs

```mermaid
sequenceDiagram
    participant Push as A push or a merge
    participant DB as PostgreSQL
    participant Git as Git server (every replica)
    participant Model as The organization's default model
    participant Console
    Push->>DB: main moves (refs), push notification
    DB-->>Git: notification, or the 5-minute sweep
    Git->>DB: which repositories are due? (at most 100 a pass)
    Git->>Git: read the README at main's head from a snapshot
    Git->>DB: the default model, its provider's key secret and its prices
    Git->>Model: system message, icon names and README text
    Model-->>Git: one icon name
    Git->>DB: icon_spend row, then the icon
    DB-->>Console: the row's change notifies the repository's followers
```

- Every Git server replica runs a loop. It works out the due icons at once when it starts, again on each push's notification, and every 5 minutes. Two replicas may pick the same icon at once. Both record an answer, so that is harmless, but both calls are paid.
- The Git server reads the README from a snapshot of the repository in its own process. It acts for nobody, so it needs no viewer's token. It opens the provider's key with the secrets key, as the publication guard opens secrets.
- The call goes straight to the provider through the model adapter that agents' calls use.
- A change of the icon notifies the repository's followers, so the sidebar draws the new icon without a reload.

## What it costs

Each call's tokens and cost go to table `icon_spend`. The cost comes from the model catalog's prices, and is zero when the catalog has no prices for the model. The organization's spend counts these calls under their model, with no task, beside its agents' calls. The overview counts them on their day and against their repository. The Quotas page's "Spent this month" counts them too. A README is sent only when it changes or the default model changes, so each README costs one short call.

## The API and the Console

`RepositorySummary.icon` (REST and GraphQL) is the icon's name. It is absent for the folder glyph. Visitors read the table as they read the repository: only a public repository's row. `icon_spend` is closed to visitors, like all spend.

The sidebar's repository item draws the named icon at the glyph's size, 16 px, in the glyph's colour. The visibility icon sits after the status dot, as on every repository's row. Figma: [Nav/Sub item with picked icons](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=612-159424), [Dark](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=613-161159).

## Rejected options

- **The first image the README shows** (the first version, ENG-471). An image is what the author placed, not what the README says. The owner wants the icon to come from the text.
- **Match the README's words to icon names.** This needs no model and costs nothing. But a README rarely uses the icon's word, and a word out of context picks the wrong icon.
- **Let the model draw an icon.** A model's free-form SVG is hard to keep safe and to match the Console's icons.
- **Work it out when the API lists repositories.** That asks the model on every sidebar load. A stored answer costs one join.
- **Work it out in the push worker.** It has no access to repositories' objects. The Git servers keep them.

## Failure modes

- The model fails, its key can't be opened, or the Git server can't read the README. That repository waits an hour, then tries again. The failure is logged once per pass.
- The model answers something outside the set. The repository keeps the folder glyph until the README or the default model changes.
- The organization has no default model, or one Cobranch can't call. Every repository keeps the folder glyph, and nothing is spent.

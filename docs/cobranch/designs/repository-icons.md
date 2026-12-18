# Repository icons

**Status**: Asked by the owner 2026-12-18 · [ENG-471](https://linear.app/arikkfir/issue/ENG-471) · Worked out by the Git servers; no new workload

A repository's icon is the first image its README shows from the repository itself. The Console shows it in place of the folder glyph in the sidebar. A repository whose README shows no such image keeps the folder glyph.

## What counts as the icon

Cobranch reads the README at the root of `main`, the same file the repository's page shows. It must be Markdown. Cobranch walks the README's images in order and takes the first one that:

- is a path in the repository, not an address elsewhere (so a CI badge from another site is skipped), and not an inline `data:` image;
- ends in `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp` or `.svg`;
- is a file of the commit: not missing, not a directory, a symlink or a submodule.

A path is resolved from the README's directory, as the repository's page resolves it. A path that climbs above the root is skipped.

## How it stays current

```mermaid
sequenceDiagram
    participant Push as A push or a merge
    participant DB as PostgreSQL
    participant Git as Git server (every replica)
    participant API as REST and GraphQL
    participant Console
    Push->>DB: main moves (refs), push notification
    DB-->>Git: notification, or the 5-minute sweep
    Git->>DB: which repositories' main moved past their icon's commit? (at most 100 a pass)
    Git->>Git: read README.md at main's head from a snapshot, find its first image
    Git->>DB: record the icon's path at that commit ("" for none)
    Console->>API: list repositories
    API-->>Console: summary.icon = {path, commit}
    Console->>API: GET /v1/orgs/{org}/repos/{repo}/raw?ref={commit}&path={path}
```

- Table `repository_icons` holds one row per repository: the commit of `main` the icon was worked out at, and the icon's path, or `""` for none. A repository is due when `main`'s head differs from that commit, or when it has no row yet. So a new repository, a push, a merge through the API and a repository that existed before this change are all due the same way.
- Every Git server replica runs a loop. It works out the due icons at once when it starts, again on each push's notification, and every 5 minutes in case a notification was lost or a pass left some for the next. Two replicas may work out the same icon at once. Both record the same answer, so that is harmless.
- The Git server reads the README and the image from a snapshot of the repository in its own process. It acts for nobody, so it needs no viewer's token. The push worker can't do this: it reads no repository's objects.
- The row's changes notify the repository's followers, so the sidebar draws the new icon without a reload.

## The API and the Console

`RepositorySummary.icon` (REST and GraphQL) is `{path, commit}`, or absent when the repository has no icon. The Console reads the image through the raw file route at that commit. A pinned commit means the browser may cache it, and a new icon is a new address. Visitors read the table as they read the repository: only a public repository's row.

The sidebar's repository item shows the image at the glyph's size, 16 px, with corners of `radius/sm`, contained in its box (`.nav-sub-item-image`). The visibility badge sits after the status dot, as on every repository's row. An image that fails to load is replaced by the folder glyph. Figma: [Nav/Sub item, README image](https://www.figma.com/design/ZJVoycorwQStSjh89hnSrK/Cobranch?node-id=612-159424).

## Rejected options

- **Work it out when the API lists repositories.** That reads every repository's README on every sidebar load. A stored answer costs one join.
- **Work it out in the push worker.** It has no access to repositories' objects; the Git servers keep them.
- **An icon people upload.** Cobranch keeps no uploaded images yet. The README already says what a project looks like.

## Failure modes

- A repository whose README can't be read stays due, and the next pass tries again. The failure is logged once per pass.
- A large README is read up to the API's text limit. An image listed past that limit isn't seen.

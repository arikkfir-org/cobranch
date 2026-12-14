# Connecting Claude to Cobranch

Cobranch serves its tools over the Model Context Protocol (MCP), so Claude, or any other MCP client, works in an installation directly: it finds repositories, reads their code and history, creates repositories, takes branches from push to merge, and files and tracks issues. This guide connects a client with an API key; the [design](../designs/mcp-server.md) says why it is built this way and what comes next.

```mermaid
sequenceDiagram
  participant Claude
  participant MCP as MCP server
  participant REST as REST API
  participant Git as Git server
  Claude->>MCP: a tool call, Authorization: Bearer <API key>
  MCP->>REST: the same call, with the same key
  REST-->>MCP: the answer, or the problem
  MCP-->>Claude: the same answer
  Claude->>Git: git clone, git push (the key as the password)
```

## What you need

| | |
| --- | --- |
| The MCP server | The chart runs it once `urls.mcp` names its public URL, such as `https://mcp.cobranch.example.com` or `https://cobranch.example.com/mcp`. With `httpRoute.enabled`, the chart routes it too. |
| A credential | An API key of your organization, which acts as itself with the roles you give it, or a personal token, which acts as you. Create a key in the Console, under the organization's settings, API keys: its secret is shown once. |
| A role for the key | The tools do exactly what the key may. Member gives `org.read`, to see the organization, `repos.create`, to create repositories, and `issues.read` and `issues.write`, to file and change issues; deleting issues and managing labels take `issues.manage`, which Owner gives; reading a repository's code takes `repo.read` there, which Developer gives. |

## In Claude's apps

Add a custom connector: its URL is the MCP server's, and its sign-in method is an API key, which Claude sends as `Authorization: Bearer` on every request. The connector then serves every chat, and Claude Code's sessions in the cloud.

## In Claude Code on a computer

```sh
claude mcp add --transport http cobranch https://mcp.cobranch.example.com \
  --header "Authorization: Bearer <API key>"
```

Any other MCP client connects the same way: Streamable HTTP at the server's URL, with the credential as a bearer token.

## Writing code

Code is written with Git, never through a tool: the server tells every client so when it connects, with the Git server's address. Clone `<Git URL>/<org>/<repo>.git` over HTTPS with the same API key as the password and any username, commit, and push a branch.

## The tools

Every tool that works in an organization takes its slug as `org`, and one that works in a repository takes its slug as `repo`. A tool's arguments and its answer are those of the REST API's operation it performs. An argument the operation repeats in its query, such as a list's `state`, is an array; one that changes an object by a merge patch takes `null` to clear a field, such as an issue's `assigneeID`.

| Tool | What it answers |
| --- | --- |
| `whoami` | Who the credential acts as |
| `list_organizations` | The caller's organizations: a person's memberships, an API key's own |
| `list_repositories`, `get_repository` | An organization's repositories; one of them |
| `create_repository` | Creates an empty repository |
| `list_files` | A directory at a branch, a tag or a commit |
| `find_files` | The path of every file at a branch, a tag or a commit |
| `read_file` | A file's text, up to 1 MiB |
| `blame_file` | Which commit last changed each line of a file |
| `list_commits`, `get_commit`, `get_commit_diff` | History of a branch or a path; one commit; its change |
| `list_tags` | A repository's tags |
| `list_branches`, `get_branch` | A repository's live branches; one of them, Cobranch's pull request: its head, status, checks, what a merge still needs, description and issue |
| `get_branch_diff`, `count_branch_changes` | A branch's change against `main`, file by file; how many files and lines it changes |
| `get_markdown_diff` | A Markdown file's change between two commits, rendered with what changed marked |
| `set_branch_description` | Writes a branch's description, as a pull request's |
| `merge_branch` | Merges a Ready branch into `main` |
| `delete_branch`, `restore_branch` | Deletes a branch's ref, which archives it; brings an archived branch back |
| `list_archived_branches`, `get_archived_branch` | A repository's archived branches; one of them, by its ID |
| `get_archived_branch_diff`, `count_archived_branch_changes` | An archived branch's change as it was when archived; its counts |
| `delete_archived_branch` | Deletes an archived branch for good |
| `list_annotations`, `set_annotation`, `delete_annotation` | A commit's annotations, its checks; sets or deletes the caller's own |
| `list_issues`, `get_issue` | An organization's issues, by state, assignee, repository, labels or text; one of them |
| `create_issue`, `update_issue`, `delete_issue` | Files an issue; changes, moves or closes it; deletes one filed by mistake |
| `list_issue_branches`, `list_issue_activity` | The branches linked to an issue; what happened to it |
| `link_branch_issue`, `unlink_branch_issue` | Links a branch to an issue by hand; unlinks it |
| `list_labels`, `get_label`, `create_label`, `update_label`, `delete_label` | An organization's labels |

A page of a list that has another after it answers `nextCursor`: pass it as `cursor` for the next page. It holds the page's filters and size too, so it is enough alone, and it wins over arguments repeated beside it.

## Changing what was read, and waiting for a change

An answer that the REST API tags with an ETag carries it as `etag`, quoted, as the `ETag` header gives it. A tool takes its operation's `If-Match` and `If-None-Match` headers as the arguments `ifMatch` and `ifNoneMatch`, which take that `etag`, or a bare value such as an object's `version` or a commit's name, which the tool quotes, or `*`.

| To | Pass | And the tool |
| --- | --- | --- |
| Change an object only while it is the one you read | The read's `etag` as `ifMatch` | Answers the changed object, or the REST API's `412` once it changed meanwhile. Where the REST API refuses a change without `If-Match`, the tool requires `ifMatch`; `*` changes whichever is there. |
| Wait for an object or a list to change | The last answer's `etag` as `ifNoneMatch`, and `waitSeconds`, up to 50 | Answers as soon as it changes, or `{"etag": …, "unchanged": true}` once the time is up. Ask again with the same `etag` to wait on. |
| Know whether you still hold the latest | The last answer's `etag` as `ifNoneMatch` alone | Answers it again if it changed, or `unchanged` at once. |

The REST API waits at most 15 seconds at a time: for a longer `waitSeconds`, the MCP server asks it again until the time is up. 50 seconds stays under the minute that MCP clients give a call unless told otherwise.

## When it doesn't work

| What you see | Why |
| --- | --- |
| `401` when connecting | The request carries no bearer token, something that is neither an API key nor a personal token, or one that is unknown, expired or revoked. |
| `403` when connecting | The request names an `Origin`: it comes from a page in a browser, which the MCP server answers none of. |
| A tool's error with a `code` | The REST API refused the call, and the code says why: `auth.forbidden` when the key lacks the permission, `repository.not_found` when it may not see the repository, `git.unavailable` when the installation runs no Git server. |
| `list_organizations` answers none | The key holds no role that gives `org.read` at its organization. |
| A tool's error with `precondition.failed` | The object changed since the read whose `etag` the call passed as `ifMatch`: read it again, and decide again. |

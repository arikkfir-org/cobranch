# Connecting Claude to Cobranch

Cobranch serves its tools over the Model Context Protocol (MCP), so Claude, or any other MCP client, works in an installation directly: it finds repositories, reads their code and history, and creates repositories. This guide connects a client with an API key; the [design](../designs/mcp-server.md) says why it is built this way and what comes next.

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
| The MCP server | The chart runs it once `urls.mcp` names its public URL, such as `https://mcp.cobranch.example.com` or `https://cobranch.example.com/mcp`. With `httpRoute.enabled`, the chart routes it too. Under the Console's host its path is `/mcp`, which no organization's slug may be. |
| A credential | An API key of your organization, which acts as itself with the roles you give it, or a personal token, which acts as you. Create a key in the Console, under the organization's settings, API keys: its secret is shown once. |
| A role for the key | The tools do exactly what the key may. Member gives `org.read`, to see the organization, and `repos.create`, to create repositories; reading a repository's code takes `repo.read` there, which Developer gives. |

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
| `list_webhooks`, `list_repository_webhooks`, `get_webhook` | An organization's or a repository's webhooks; one of them. Never a signing secret or a header's value |
| `create_webhook`, `create_repository_webhook` | Adds a webhook, and answers its signing secret, this once |
| `replace_webhook`, `delete_webhook` | Changes a webhook, keeping a header's value where the header is given without one; deletes it |
| `replace_webhook_signing_secret` | Replaces a webhook's signing secret, and answers the new one, this once |
| `list_webhook_deliveries` | A webhook's deliveries, newest first, with how each ended |

A page of a list that has another after it answers `nextCursor`: pass it as `cursor` for the next page. It holds the page's filters and size too, so it is enough alone, and it wins over arguments repeated beside it.

## Starting Claude when something happens

A webhook posts an event to an HTTPS address when it happens, so Claude can start on it instead of asking. Managing webhooks takes `webhooks.manage`, which Owner gives in the organization and Maintainer in a repository.

1. In Claude Code, give a routine an API trigger, and keep its URL and token.
2. In Cobranch, add a webhook to the organization or a repository, in the Console's settings or with `create_webhook`: the trigger's URL, the events to start on, such as `review.submitted`, body format `text`, and two headers, `Authorization` as `Bearer <token>` and `anthropic-version` as `2023-06-01`. The headers' values are sealed, and never shown again.
3. Write the routine's prompt to say what to do with the event it is given, which names what happened and where, and connect the routine to Cobranch as above, so it reads the rest through the tools.

The events are `push`, `branch.status_changed`, `branch.merged`, `run.ended`, `review.submitted`, `message.posted`, `issue.changed` and `delivery.ended`. A post that fails is tried again for a day, and `list_webhook_deliveries` shows how each ended.

## When it doesn't work

| What you see | Why |
| --- | --- |
| `401` when connecting | The request carries no bearer token, something that is neither an API key nor a personal token, or one that is unknown, expired or revoked. |
| `403` when connecting | The request names an `Origin`: it comes from a page in a browser, which the MCP server answers none of. |
| A tool's error with a `code` | The REST API refused the call, and the code says why: `auth.forbidden` when the key lacks the permission, `repository.not_found` when it may not see the repository, `git.unavailable` when the installation runs no Git server. |
| `list_organizations` answers none | The key holds no role that gives `org.read` at its organization. |

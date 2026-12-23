# The Cobranch MCP server

> **Snapshot.** This design lives in its [MCP server page](https://claude.ai/artifact/SKutzKdgXRhEhjiXTKrwTd), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-14, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-14 · [ENG-231](https://linear.app/arikkfir/issue/ENG-231) · Builds the MCP server that [the
product design](product.md#phase-2) plans · Signs in with OAuth as a person, or with an API key · Covers the whole REST
API and the Admin API · Nine slices, in Linear project “Integration with external agents”

Cobranch serves its tools over the Model Context Protocol, so Claude works in an installation the way it works in
GitHub: it reads code, follows a branch’s runs and reviews, answers threads, merges, and works issues and deliveries.
Claude connects as a person, who signs in with OAuth, or as an organization’s API key, sent as a header, and can do
exactly what that person or key may. Webhooks let Cobranch start Claude when something happens.

## Scope

Claude works in GitHub through GitHub's MCP server: tools for repositories, files, pull requests, reviews, checks and
issues. This page designs the same for Cobranch. Claude connects in one of two ways: as a person, who signs in with
OAuth, or as an [API key](principals-and-permissions.md#api-keys-and-personal-tokens), sent in a header with no browser
involved.

**Claude calls tools on the MCP server, which calls Cobranch’s APIs with Claude’s key**

![Claude calls tools on the MCP server, which calls Cobranch’s APIs with Claude’s key](mcp-server/sits.svg)

One key reaches both: tools through the MCP server, code through Git with a credential a tool makes from it. Neither path gives the key more than its roles allow.

- **A client of Cobranch's APIs, with no privileges of its own,** as [the product design](product.md#phase-2) set for
  it. Every tool call becomes REST requests made with the caller's credential, or Admin API requests for the
  Back-office's tools, so Claude can do exactly what that person or key may, and every action is recorded as theirs.
- **A workload of the one binary,** `cobranch mcp-server`, which the chart runs when you give it a URL.
- **Git for Git, tools for operations.** Claude clones, commits and pushes with Git. No tool writes a file or a commit,
  and the server says so to every client ([below](#git-for-git)).
- **Everything the REST API and the Admin API do, the tools do** ([Tools](#tools)).
- **Cobranch can start Claude,** through webhooks for events ([Events](#events)).
- **Out of scope:** Claude Code skills and mods, which are a slice of the same project but not designed here.

## Connecting Claude

Two ways in, both supported by one server at one URL. A request that carries a credential is checked; a request that
carries none is told how to sign in.

| | OAuth | API key |
| --- | --- | --- |
| Claude acts as | The person who signed in | The key, a principal of its organization |
| Set up by | Adding the server's URL and signing in | Creating a key in the Console and pasting it once |
| A browser | Once, to sign in and approve | Never |
| Reaches | Every organization the person belongs to, or those they pick | The key's organization |
| Lives | An hour, renewed silently; ended from the person's account | Until it expires or is revoked |
| Fits | People using Claude | Unattended work: scheduled tasks, sessions in the cloud, automation |

### With OAuth, as a person

**With OAuth: a person signs in once, and Claude acts as them**

![With OAuth: a person signs in once, and Claude acts as them](mcp-server/oauth.svg)

No secret is copied anywhere. The person can end Claude’s access from their account at any time.

- **The Auth server becomes an OAuth 2.1 authorization server.** It already signs people in; it gains `/authorize`,
  `/token` and `/revoke` and publishes its metadata. This is the authorization code half of the [OAuth
  apps](principals-and-permissions.md#oauth-apps) that principals and permissions planned.
- **Claude needs no registration.** A client identifies itself with a Client ID Metadata Document, a URL the Auth server
  fetches for the client's name and redirect addresses, as the protocol's current revision prefers. Claude publishes
  one. Dynamic Client Registration, which the protocol has deprecated, isn't built.
- **PKCE on every flow,** and a code is good once, for a minute, at the redirect address the client registered. A
  loopback address matches on any port, so Claude Code on a computer works. A document whose redirect addresses aren't
  all https, or http to the person's own computer, is refused.
- **The person approves on a consent page** in the Console's look, at `/authorize/<request>`: who is asking (the
  client's name and its host), where it sends them back to, and what it gets. They pick **read only** or **read and
  write**, or, an administrator, **read, write and run the installation**, and may hold the grant to chosen
  organizations, but for running the installation, which reaches them all. A grant never exceeds what the person may do,
  and a read-only one changes nothing: the REST API refuses its every write and GraphQL its every mutation, those a
  person makes without a permission too, such as leaving an organization, and it holds none of the installation's
  permissions, which the Admin API asks of every change. A request the Auth server can't put to them, such as one whose
  redirect address the client's document doesn't list, shows why instead, and nothing is shared.
- **Tokens are Cobranch credentials like the others:** an access token (`cbo_`) that lasts an hour and a refresh token
  (`cbf_`) that lasts 30 days unused and is replaced each time it is used. The REST, GraphQL and Admin APIs and Git
  resolve an access token to the person, held to the grant's limits. A refresh token used twice ends the grant, since
  that means it leaked, and so does revoking either token.
- **An app never manages its person's access:** under any grant it can't create or revoke their tokens, sessions, SSH
  keys or grants, and it holds the installation's administration only where an administrator let it run the
  installation. Held to chosen organizations, it holds nothing outside them: it neither sees nor answers other
  organizations' invitations, nor asks to join them.
- **A person sees and ends their grants** in their account, under Connected apps: each client, when it was approved and
  when it last acted. An organization's Owner sees which clients act in the organization.
- **What Claude does is recorded as the person's,** with the client's name beside it in the activity.
- **The MCP server only points the way:** it answers `401` with the address of its protected resource metadata, which
  names the Auth server. It issues nothing and stores nothing.
- **Clients find the Auth server's metadata** at `/.well-known/oauth-authorization-server` followed by the Auth server's
  path, at its host's root, and the MCP server's at `/.well-known/oauth-protected-resource` followed by its path. When
  either sits under a path, as on a single host, the chart routes that address to it.

### With an API key

**With an API key: the key and the server’s URL, and nobody signs in**

![With an API key: the key and the server’s URL, and nobody signs in](mcp-server/connect.svg)

Steps 1 to 3 happen once. Claude stores the key with the connector and sends it on every request. Claude acts as the
key.

- **The key goes in `Authorization: Bearer`,** exactly as the REST API and Git take it. Claude's custom connectors have
  a sign-in method for this, **API key**, sent as `Authorization: Bearer`; Claude stores the key and never shows it
  again.
- **In Claude's apps** (web, desktop, mobile, and Claude Code sessions in the cloud, which use the account's
  connectors): Connectors, Add custom connector, the MCP server's URL, sign-in method API key.
- **In Claude Code on a computer:**
  `claude mcp add --transport http cobranch <URL> --header "Authorization: Bearer cbk_…"`.
- **A personal token works the same way,** and Claude then acts as that person. A session cookie, a run's token, a
  task's token and a delivery's token are refused by their form.
- **A key belongs to one organization,** which `list_organizations` answers, as it answers a person's. Every tool that
  works in an organization takes its slug as `org`.
- **Changing the key** means removing the connector and adding it again, since Claude doesn't let a connector's
  credential be edited. A key holds two live secrets at once, so the new one can be made before the old one is revoked.

Any MCP client connects either way; nothing here is Claude's alone.

### Git for Git

- **The server tells every client,** in the instructions it sends when a client connects: write code with Git, by cloning, committing and pushing to the repository's clone URL; these tools read code and run operations, and none of them changes a file. The instructions give the Git server's address, and say to call `create_git_credential` for a repository and use the `url`, `username` and `password` it answers, asking again once Git refuses them.
- **Git needs a credential of its own, and a tool makes one.** A client keeps its OAuth token to itself, and an API key or a personal token is more than Git needs for an hour's work. `create_git_credential` answers a [Git credential](principals-and-permissions.md#git-credentials): a password for one repository's Git over HTTPS, acting as the caller through the credential they connected with, for an hour at most, to read, or to push too. An API key, a personal token or an SSH key still works with Git directly. ([ENG-434](https://linear.app/arikkfir/issue/ENG-434))

**Claude asks a tool for a Git credential, and Git takes it for an hour**

![Claude asks a tool for a Git credential, and Git takes it for an hour](mcp-server/gitcredential.svg)

The password is Git’s alone: the MCP server, the REST API and GraphQL refuse it, and it opens no other repository.

- **A model reads the answer and keeps it in its conversation,** so the credential is short, one repository's and Git's alone. The MCP server, the REST API and GraphQL refuse it, and the Git server refuses it at any other repository, public ones included.
- **Connecting gives no Git access by itself.** A client that never asks gets nothing new, and each call checks the caller's permission on the repository as the REST API checks any other.
- **One caller holds at most 20** live credentials for a repository; the 21st is refused with `429 git_credential.limited` until one ends.

## A tool call

**A tool call is one API request, made as the key**

![A tool call is one API request, made as the key](mcp-server/call.svg)

The MCP server keeps nothing between calls, so any replica answers any call.

- **Streamable HTTP, stateless.** The server speaks MCP's 2026-07-28 revision, which has no sessions and no handshake,
  and answers clients on earlier revisions the same way. It serves tools only: no resources, no prompts.
- **It holds no database connection, no secrets key and no cluster access.** Its only upstreams are the REST server's
  URL and, where the installation runs one, the Admin server's. A break-in at the MCP server reaches nothing a caller
  couldn't already call.
- **Arguments and results are REST's,** or the Admin API's for the Back-office's tools, unchanged: a tool takes its
  operation's path and query parameters and the properties of its body, by their names, and its headers, named in camel
  case (`ifMatch`, `ifNoneMatch`), but none the document marks deprecated, and answers the operation's object, with the
  same camelCase fields, typed IDs and timestamps, as structured content. Both schemas are read from the API's document
  when the server starts, so the document stays the one place that says them. A model that has seen a branch from one
  tool recognizes it from another.
- **Results stay small.** A list is one page, and a page with one after it answers `nextCursor` beside its items, to
  pass back as `cursor`, alone: it holds the page's filters and size too; a log is its tail unless a range is asked for;
  a diff can be held to named paths. A file is its text up to 1 MiB today, and a line range once the REST API takes one.
  `get_raw_file` and `get_raw_artifact_version` answer bytes as they are served, up to 16 MiB: text as `text`, a field
  of data, and anything else in base64 as `data`, beside the image itself for an image.
- **A refusal is a tool error Claude can act on:** the API problem's `code` and detail, such as `branch.not_ready` with
  what the merge still needs. An object the key can't see is `not_found`, as in REST.
- **Writes carry the version they were decided on.** A result carries its answer's ETag as `etag`, as the API's `ETag`
  header gives it. A tool that changes an object takes that `etag` as `ifMatch`, or the object's bare version where its
  ETag is that number, and a stale one is refused, as `If-Match` is in the API. Where the API refuses a change without
  `If-Match`, the tool requires `ifMatch`.
- **Tools say what they do:** each is marked read-only, changing or destructive, so Claude's own tool permissions can
  ask before a merge or a delete.
- **Every tool is listed to every caller.** Whether a call is allowed is decided when it is made, by the caller's
  grants.
- **Traced and counted** like every workload: a span per tool call, carried on to the API request.

## Working a branch

In Cobranch a branch is the request to merge: there is no separate pull request. Claude's loop is the one it runs on
GitHub.

**Claude takes a branch from push to merge**

![Claude takes a branch from push to merge](mcp-server/loop.svg)

A branch is Cobranch’s pull request: its status says what a merge still needs, and Claude reads that instead of
guessing.

| On GitHub | In Cobranch | Tools |
| --- | --- | --- |
| A pull request | A branch, whose [status](branch-status.md#branch-status) says what a merge still needs | `get_branch`, `list_branches` |
| Its description | The branch's description ([ENG-379](https://linear.app/arikkfir/issue/ENG-379)) | `set_branch_description` |
| Its linked issue | The branch's issue | `link_branch_issue` |
| Files changed | The branch's diff against its base | `get_branch_diff` |
| Checks and commit statuses | [Annotations](branch-status.md#annotations) and [runs](jobs.md) | `list_annotations`, `list_runs`, `read_run_log` |
| Reviews | [Reviews](reviews.md) of a commit | `list_reviews`, `submit_review` |
| Review comments and the conversation | The branch's [chat](agents.md) threads | `list_branch_threads`, `get_branch_thread`, `post_branch_message`, `resolve_branch_thread` |
| Merge | Add to the [merge queue](merge-queue.md) | `enable_auto_merge` |
| Deployments | [Environments and deliveries](delivery.md) | `get_environment`, `get_delivery` |
| Writing files through the API | Git, always | none |
| Code search | Finding files by path; full-text search isn't built yet | `find_files` |

- **Following without polling.** A tool that reads something that changes (a branch, a run, a commit's reviews, a
  thread) takes the `etag` of the last answer as `ifNoneMatch`, and `waitSeconds`, up to 50: it answers when the object
  changes, or `unchanged: true` with the same `etag` once the time is up. The MCP server waits in the REST API's own
  waits, of up to 15 seconds each, asking again until the time is up, and its bound stays under the minute MCP clients
  give a call by default.

## Tools

**If the REST API or the Admin API can do it, a tool can.** Tools are named as a verb and a noun. Each takes `org`, and `repo` where it
applies. The tables below are the tools of the main loops; [the rest](#the-rest-of-the-api) follows the same pattern.

### Repositories and code

| Tool | What it does | Needs |
| --- | --- | --- |
| `whoami` | Who the credential acts as | A live credential |
| `list_organizations` | The caller's organizations, each with what the caller may do there: a person's memberships, a key's own | `org.read` |
| `list_repositories`, `get_repository` | The organization's repositories; one, with what the caller may do there | `org.view`, `repo.read` |
| `create_repository` | Creates an empty repository | `repos.create` |
| `create_git_credential` | A password for one repository's Git, for an hour at most ([Git for Git](#git-for-git)) | `repo.read`; `repo.push` to push |
| `list_files` | A directory at a branch, tag or commit | `repo.read` |
| `find_files` | The files whose path matches | `repo.read` |
| `read_file` | A file's text, up to 1 MiB | `repo.read` |
| `blame_file` | Who last changed each line, and in which commit | `repo.read` |
| `list_commits`, `get_commit`, `get_commit_diff` | History of a ref or a path; one commit; its change, file by file | `repo.read` |
| `list_tags` | The repository's tags | `repo.read` |

### Branches

| Tool | What it does | Needs |
| --- | --- | --- |
| `list_branches` | Live branches, with each one's status | `repo.read` |
| `get_branch` | One branch: head, status, what a merge needs, description, issue | `repo.read` |
| `get_branch_diff`, `count_branch_changes` | Its diff against its base, whole or for named paths, whitespace shown or ignored; how many files and lines it changes | `repo.read` |
| `get_markdown_diff` | A Markdown file's change between two commits, rendered with its changes marked | `repo.read` |
| `set_branch_description` | Writes the branch's description | `repo.push` |
| `link_branch_issue`, `unlink_branch_issue` | Links the branch to an issue by hand; unlinks it | `issues.write` |
| `merge_branch` | Merges a branch past `main`'s merge queue, with `skipQueue`; without it, 409 `merge.queue_required` | `repo.merge` and `repo.bypass` |
| `get_auto_merge` | The branch's auto-merge while it is on: who holds it, how it merges, since when; while it is off, `get_branch`'s `autoMergeEnded` says why | `repo.read` |
| `enable_auto_merge`, `disable_auto_merge` | Turns auto-merge on, which adds the branch to `main`'s merge queue once it is Ready, the way every branch merges, or takes it over; turns it off | `repo.merge` |
| `delete_branch`, `restore_branch` | Deletes a branch, which archives it; restores an archived one | `repo.push` |
| `list_archived_branches`, `get_archived_branch`, `get_archived_branch_diff`, `count_archived_branch_changes` | Archived branches, by name, person, issue or merge; one by its ID; its diff as archived; its counts | `repo.read` |
| `delete_archived_branch` | Deletes an archived branch for good | `repo.manage` |
| `list_annotations` | A commit's annotations | `repo.read` |
| `set_annotation`, `delete_annotation` | Sets or removes the key's own annotation on a commit | `annotations.write` |

### Conversation and reviews

| Tool | What it does | Needs |
| --- | --- | --- |
| `list_branch_threads`, `get_branch_thread`, `get_branch_message` | A branch's chat, its review comments and discussion; one thread, with its messages; one message. A thread on lines of a file answers its `anchor`, the lines at the commit it was written at, and its `position`, where they are in the branch's diff now, with `changed` when they were rewritten since and these lines took their place ([reviews](reviews.md#where-a-threads-lines-are-now)) | `repo.read` |
| `start_branch_thread`, `post_branch_message` | Starts a thread, on lines of a file at a commit with `anchor`; replies in one. `askedAgentID` asks one of the organization's agents, whose task answers in the thread | `messages.post` |
| `resolve_branch_thread` | Resolves a thread, or reopens it | `messages.post` for one's own, and for a review's comment on a branch whose head one wrote or pushed; `messages.moderate` for another's |
| `edit_branch_message`, `delete_branch_message` | Changes the caller's own message; deletes one, which keeps its place | `messages.post`, or `messages.moderate` to delete another's |
| `list_branch_chat_updates` | The chat's changes after a cursor, to follow it | `repo.read` |
| The same nine for an archived branch's chat (`…_archived_branch_…`) and an issue's (`…_issue_…`) | An archived branch's chat stays open; an issue's chat is its comments | `repo.read` and `messages.post`; `issues.read` and `issues.write` |
| The same nine for the caller's own conversations (`…_repository_conversation_…`, `…_organization_conversation_…`, `…_agent_conversation_…`) | Which only the caller reads; a thread with an agent asks it | `repo.read` or `org.read` |
| `list_reviews`, `get_review` | The reviews of a commit; one | `repo.read` |
| `submit_review` | Submits the caller's review of a commit, with comments that open threads on the branch's chat and replies to threads already open there | `reviews.submit` |
| `request_review` | Asks one of the agents reviewing a branch's head, by name or the only one, to review it again | `repo.push` |
| `get_viewed_files`, `update_viewed_files` | The files of a branch the caller marked Viewed; marks them, or takes the marks off | `repo.read` |

One tool per operation: where two operations differ only by what holds the chat, each has its own tool rather than one
that guesses.

### Jobs and delivery

| Tool | What it does | Needs |
| --- | --- | --- |
| `list_jobs` | The repository's jobs that have run | `repo.read` |
| `list_runs`, `get_run` | Runs by branch, commit, job or state; one | `repo.read` |
| `list_run_steps` | A run's steps, its containers, with how each ended | `repo.read` |
| `list_run_artifacts`, `get_run_artifact` | The artifacts a run kept; one, with where to download its archive ([run artifacts](run-artifacts.md)) | `repo.read` |
| `read_run_log`, `read_run_logs` | One container's log of a run, or each one's: its last 200 lines unless a range is asked for | `repo.read` |
| `run_job` | Starts a job that has a manual trigger, at a branch's head | `jobs.run` |
| `start_run` | Starts a run that waits for a member, its commit pushed from outside the organization | `jobs.run` |
| `rerun_run`, `cancel_run` | Runs a finished run again; cancels a live one | `jobs.run` |
| `post_event` | Posts an event, which runs the jobs that follow its name | `jobs.run` |
| `list_environments`, `get_environment` | A repository's environments; one, with its state | `repo.read` |
| `list_environment_objects` | What an environment holds, each object with its health | `repo.read` |
| `list_environment_releases` | The Helm releases an environment holds, with their charts and notes | `repo.read` |
| `list_delivery_targets` | The targets main's `/cobranch.yaml` declares | `repo.read` |
| `list_deliveries`, `get_delivery` | An environment's deliveries; one | `repo.read` |
| `list_archived_branch_deliveries` | An archived branch's deliveries | `repo.read` |
| `list_delivery_roots`, `list_delivery_terraform_roots`, `list_delivery_image_roots`, `list_delivery_bucket_roots` | A delivery's roots, with how each ended and a Helm root's release; what its Terraform roots change, how their applies ended and their outputs; what its image roots copied; what its bucket roots wrote and deleted | `repo.read` |
| `read_delivery_log`, `read_delivery_logs` | One container's log of a delivery's root, or each one's: its last 200 lines unless a range is asked for | `repo.read` |
| `redeliver_environment`, `pause_environment`, `resume_environment` | Delivers the head of the environment's branch, or the tag it was last given, again; pauses or resumes it | `delivery.run` |
| `start_delivery` | Starts a delivery that waits for a member, its commit pushed from outside the organization | `delivery.run` |

A log tool answers the log as `text`, a field of data. The REST API and GraphQL take the same range: `lineCount` lines
from `fromLine`, or a log's last `lineCount` lines without it.

### Issues

| Tool | What it does | Needs |
| --- | --- | --- |
| `list_issues`, `get_issue` | Issues by state, label, assignee, repository or text; one, with its description | `issues.read` |
| `list_issue_branches`, `list_issue_activity` | The branches linked to an issue; what happened to it | `issues.read` |
| `create_issue`, `update_issue` | Files an issue; changes its title, description, state, priority, labels or assignee, or moves it to another repository | `issues.write` |
| `delete_issue` | Deletes an issue filed by mistake; work that won't be done is canceled instead | `issues.manage` |
| `list_labels`, `get_label` | The organization's labels; one | `issues.read` |
| `create_label`, `update_label`, `delete_label` | Manages the organization's labels | `issues.manage` |

A branch is linked to an issue with `link_branch_issue` and unlinked with `unlink_branch_issue`, in
[Branches](#branches).

### The rest of the API

| Area | Tools for | Needs |
| --- | --- | --- |
| Organization | Its settings and visibility, members, roles, invitations, join requests, usage, activity, what needs attention | The organization's permissions, as in REST |
| API keys | Listing, creating, rotating and deleting keys and their roles | A person: a key may not make or change keys, as in REST |
| Secrets | Organization and repository secrets and who may read them. A secret's value goes in and never comes out | `secrets.manage` |
| Repository settings | Visibility, access and roles, mirrors and their syncs, publication checks and findings, deletion | `repo.manage` |
| Agents and tasks | Agents, their models, images and secrets; starting a task, reading its transcript, cancelling it | The agents' permissions |
| Artifacts | Artifacts, their versions and who may open them | The artifacts' permissions |
| Models and spend | Model providers, models, spend | The organization's permissions |
| Conversations | The organization's, a repository's and an agent's conversations, through the [conversation tools](#conversation-and-reviews) | `messages.post` |
| Account | The caller's own tokens, SSH keys, sessions, preferences, invitations | The caller |
| Events | Posting an event that runs jobs; [webhooks](#events) | `jobs.run`; `webhooks.manage` |
| Back-office | The Admin API's operations, where the installation runs the Admin server | The installation's permissions |

- **Complete by test, not by promise.** Every tool names the REST or Admin API operation it performs. A test walks each
  API's document and fails when an operation is reached by no tool. An operation is exempt only by name, with its reason, in
  one list: those that serve a run's, a task's or a delivery's own token, those only a session may call, the public OIDC
  documents, the Console's page-view counter, and deprecated operations whose replacements have tools. A second list
  named the operations whose tools were still to come, until slice 7 gave the last of them theirs. A pull request that
  adds an operation adds its tool.
- **One tool per operation.** Each REST and Admin API operation has its own tool, named for what it does and where: a thread is posted
  with `post_branch_message` in a branch and `post_issue_message` in an issue. A model picks a tool by its name without
  guessing a `where`, and a client that loads tools as it needs them pays nothing for the rest.
- **Clients that load tools on demand,** as Claude does, pay nothing for the breadth.
- **Dangerous tools are marked destructive,** such as deleting a repository or an organization, so a client asks its
  person first.

## Events

Claude asking is one half. The other is Cobranch telling: a webhook that posts an event to a receiver when something
happens, so nothing has to poll.

**A webhook starts Claude when something happens, and Claude answers through the tools**

![A webhook starts Claude when something happens, and Claude answers through the tools](mcp-server/events.svg)

The webhook is the product’s and knows nothing of Claude: any system that takes an HTTPS POST can receive it.

- **A webhook belongs to an organization or one repository** and names the events it wants, the receiver's HTTPS URL,
  and up to four headers the receiver needs, whose values are kept sealed like secrets. Managing them takes a new
  permission, `webhooks.manage`.
- **A webhook can watch only some branches and issues.** It names branches by exact name and issues by number, up to 100 of each. When it names any, it gets only the events about one of them. When it names none, it gets every event of its kinds.

  | Event | Is about |
  | --- | --- |
  | `push` | Each branch it pushed |
  | `branch.merged`, `branch.status_changed`, `auto_merge.changed` | The branch |
  | `review.submitted` | Each branch the review covers |
  | `message.posted` | The branch or issue whose chat it is in |
  | `issue.changed` | The issue |
  | `run.ended`, `run.stalled` | The run's branch. On main, also the branch whose merge made the run's commit |
  | `delivery.ended`, `delivery.stalled` | The environment's branch, none for an environment of tags. On main, also each branch whose merge the delivery carries |
  | `task.stalled` | The branch the task works on |

  A branch's merge makes a commit on main: the branch's head after a fast-forward, or a merge commit with the branch's head as a parent. So a thread that watches its branch also learns when main ran and delivered its merge.
- **A delivery of main names the branches it delivers** ([#396](https://github.com/arikkfir-org/cobranch/pull/396)). Its event lists, in `delivery.branches`, the branches whose merges it carries, each with its ID, name and the head merged; `delivery.dryRun` says it applied nothing; and the event's actor is the target. Whoever follows a branch, a webhook that watches it or a read of events narrowed to it, then gets the delivery by the branch's name and learns how it ended, with no need to know which commit of main holds the merge.

  ```mermaid
  flowchart LR
    P["Delivery #6 succeeded<br/>at commit A"] --> M1["feature merges<br/>commit C"]
    M1 --> D7["Delivery #7 of C<br/>fails or is passed by"]
    D7 --> M2["topic merges<br/>commit E"]
    M2 --> D8["Delivery #8 of E succeeds"]
    D7 -. "names feature" .-> F([Followers of feature])
    D8 -. "names feature and topic" .-> F
    D8 -. "names feature and topic" .-> T([Followers of topic])
  ```

  - **It carries what main gained since the environment's last delivery that succeeded:** the delivered commit and its first parents back to that delivery's commit. A merge whose own delivery failed, was cancelled, or was passed by a later merge's is named by the delivery that brings it. A dry delivery counts as the last one only for another dry one.
  - **Bounds.** The walk looks back 200 commits. When the last delivery's commit isn't among them (none succeeded yet, main is delivered behind it, or it is further back), the event names the delivered commit's own merge alone. It lists the 50 branches merged last at most. A resync's end is no event, and a delivery of the same commit again carries nothing new, so it names none.
  - **Rejected: matching by commit in each client.** A client would have to know the merge commit and still miss a delivery that a later merge brought. Rejected too: an event per branch delivered, which multiplies events for one fact; the one event names them all.
  - Webhooks keep the older rule beside it: main's run or delivery of the commit a watched branch's merge made concerns that branch, so a redelivery of that very commit still reaches its watcher. Branch names have no repository part. An organization's webhook matches a name in every repository, and a repository's webhook watches its own repository only. A watcher that needs one repository's branch adds its webhook to that repository. This keeps the filter one list of names, which survives a repository's rename.
- **A header can copy its value from another webhook.** Instead of a value, the header names a webhook whose header of the same name holds the value. Cobranch copies the value inside, seals it again, and never shows it. The other webhook may live in any organization of the installation, and the caller needs `webhooks.manage` where each webhook lives. So a person enters a routine's token once, and agents add more webhooks with it without seeing it. The copy is taken when the webhook is added or changed: a later change to the other webhook doesn't follow.
- **Events** are the ones Cobranch already records as activity: `push`; `branch.status_changed`, a status Cobranch
  worked out anew, never Processing, which only says it is working it out; `branch.merged`; `run.ended`;
  `review.submitted`; `message.posted`, in a branch's or an issue's chat, never in a private conversation;
  `issue.changed`, with what changed; `delivery.ended`; `auto_merge.changed`, a branch's [auto-merge](auto-merge.md)
  turned on, taken over, queued or unqueued as the branch joins or leaves the [merge queue](merge-queue.md#apis), or
  off, with why; `run.stalled` and `delivery.stalled`, a queued run, a queued delivery or a delivery's waiting root
  that Cobranch has failed to start for ten minutes, or a running run or root whose pod the cluster hasn't started for
  that long (`action: stalled`, with the step that failed, or what the pod waits for, as `reason`, and a root's name
  as `delivery.root`), and the same once it starts after all (`action: resumed`)
  ([a start that fails](jobs.md#a-start-that-fails)); `task.stalled`, the same of an agent's task whose pod the
  cluster hasn't started, in `task`, with the branch it works on, resumed too once the pod it stalled on stops for want
  of an answer or another replaces it, only for a task that works in a repository and isn't private ([a pod the cluster doesn't start](jobs.md#a-pod-the-cluster-doesnt-start)). An organization's webhook gets its repositories' events too.
- **The payload is thin:** the event's kind and time, who did it, and the IDs, names and URLs of what it happened to.
  The receiver reads the rest through the API with its own credential. Whoever adds or changes a webhook, or reads its
  deliveries, must read what its events carry: `repo.read` where the webhook lives, and `issues.read` there for
  `issue.changed` and `message.posted`.
- **Delivered at least once** by the controller, signed with HMAC-SHA256 like [webhook jobs](jobs.md), and never into
  the cluster. Each webhook has its own signing secret (`cbw_…`), shown once when it is created or replaced; a post
  carries the signature in `X-Cobranch-Signature`, the event's kind in `X-Cobranch-Event` and the delivery's ID in
  `X-Cobranch-Delivery`. A post that fails is tried again after as long as the event has waited, at least a second, or
  after the receiver's `Retry-After`, for a day. Each event carries its ID, so a receiver can ignore a repeat.
  Deliveries and their outcomes are listed with the webhook for 30 days.
- **Starting Claude.** Today an outside system starts Claude through a scheduled task's API endpoint: a POST with a
  bearer token starts a session, or continues a project's thread, with the request's `text` as input. A webhook reaches
  it with the token, `anthropic-version` and `anthropic-beta` as three of its headers, and body format `text`, which posts
  `{"text": "<the event's JSON>"}`. Claude treats that text as data, and its task's prompt says what to do with it.
- **Claude can subscribe itself:** webhooks are part of the API, so they have tools.
- **Subscribing through the MCP server:** the protocol's events extension (`io.modelcontextprotocol/events`) serves the
  same events by polling, for a client no webhook reaches, such as Claude Code on a computer. `events/list` lists the
  kinds, each narrowed by an organization, a repository and a branch; `events/poll` answers one's events after a
  cursor. The MCP server stays stateless: each poll is a read of the REST API's events, after the cursor, with the
  client's own credential, so whether the client may read them is decided on every poll, as for a webhook's deliveries.
- **A day of events is kept** for those reads, in the order of their transactions' IDs: every event is recorded,
  whether a webhook wants it or not, and a read stops below the oldest transaction still running, so a late commit
  never slips behind a cursor. A cursor at now names the transactions running then, so the reads from it take their
  events, and those of transactions that began later, but none of a transaction that had already committed. A cursor
  older than a day answers no events and says they were cut short, with a cursor at now; backups leave the events out.
- **A read can wait for the next event.** With a cursor and `waitSeconds`, up to 15, a read that finds no event after
  the cursor waits for one. Recording an event notifies its organization and its repository, so the read answers as
  soon as one commits. It answers none once the wait ends. A client follows the events with one read open at a time,
  each from the cursor the last one answered. The tools `list_organization_webhook_events` and
  `list_repository_webhook_events` take the same `waitSeconds`.

## Deployment

| Part | What it is |
| --- | --- |
| Workload | `cobranch mcp-server`, a Deployment of the product's image, beside the REST server |
| Chart value | `urls.mcp`, such as `https://mcp.cobranch.example.com` or `https://cobranch.example.com/mcp`. With it the chart runs the server and its route; without it, neither |
| Serves | MCP at `/`, as if alone, like every workload; health at the usual paths |
| Configuration | The REST server's in-cluster URL and the Git server's public URL, which the chart fills in; with OAuth, the Auth server's public URL, and where the installation runs the Admin server, its in-cluster URL |
| Replicas | Two, spread over nodes, with a disruption budget, like the REST server |
| Network | Reachable from wherever its clients are. Claude's apps call it from Anthropic's addresses, so an installation behind a firewall admits those; Claude Code on a computer calls it from that computer |

- **It needn't share the other hosts' parent domain:** it takes no cookie, like the Git server.
- **It answers no browser.** No CORS, and a request that carries an `Origin` is refused, which is how the protocol asks
  servers to keep pages of other sites out.

## Slices

**Nine slices; Claude is useful after the first**

![Nine slices; Claude is useful after the first](mcp-server/rollout.svg)

Slices 2 to 8 don’t depend on each other, only on slice 1, so their order can change.

| Slice | Adds | Done when |
| --- | --- | --- |
| 1. Connect with a key | The `mcp-server` workload and `urls.mcp`; API keys and personal tokens; the instructions about Git; the tools of [repositories and code](#repositories-and-code); the coverage test with its list of what is still to come; a guide to connecting | Claude, connected with an API key, lists a repository's files and reads one. A wrong key is refused |
| 2. Sign in with OAuth | The Auth server's OAuth endpoints and metadata, client metadata documents, PKCE, access and refresh tokens, the consent page, Connected apps in the account, the MCP server's pointer to them | A person adds the server's URL to Claude, signs in, approves, and Claude acts as them. They end the grant and Claude is refused |
| 3. Branches | The tools of [branches](#branches), with waiting | Claude describes a branch it pushed, waits for its status and merges it |
| 4. Conversation and reviews | The tools of [conversation and reviews](#conversation-and-reviews) | Claude reads a review's threads on its branch, replies and resolves them, and submits a review of another branch |
| 5. Jobs and delivery | The tools of [jobs and delivery](#jobs-and-delivery) | Claude finds a failed run, reads its log and reruns it; it reads why a delivery failed and redelivers |
| 6. Issues | The tools of [issues](#issues) | Claude files an issue, links a branch to it and closes it |
| 7. The rest of the API | The tools of [the rest](#the-rest-of-the-api), the Back-office's included | The coverage test passes with only the named exemptions |
| 8. Webhooks for events | Webhooks in the data model, the REST and GraphQL APIs, the Console and the controller; their tools | A review on a branch starts a Claude task, which answers it through the tools |
| 9. Skills and mods | A Claude Code integration that bundles the connection with skills for Cobranch's workflows and mods ([ENG-231](https://linear.app/arikkfir/issue/ENG-231)) | Designed when its turn comes |
| Git credentials | REST's `createGitCredential` and its tool, the Git server taking what they make, and the instructions naming the tool ([ENG-434](https://linear.app/arikkfir/issue/ENG-434)) | Claude clones and pushes with a credential the tool made; the REST API refuses it; it stops once its hour passes or its parent is revoked |

- **Each slice is deployable alone.** Slices 2 to 8 need only slice 1.
- **Screens are drawn in Figma first:** the consent page and Connected apps for slice 2, the webhooks settings for
  slice 8.
- **Our own installation** gets a hostname and the chart's value after slice 1. That is a change to the hub's
  repositories, not to the product.

## Risks

- **An API key is the whole of Claude's reach** and is shared by whoever shares the connector. OAuth answers both: each
  person acts as themselves, within a grant they chose, with nothing to paste or leak. Keys remain for work no person
  attends, and a key's role should hold only what that work needs.
- **What Claude reads is other people's text.** Issues, messages, logs, files and webhook events can hold instructions
  written to mislead a model, in a public repository above all. Tool results return such text as fields of data, never
  as the tool's own words, and tool descriptions are fixed in the server.
- **A consent page can be imitated by a hostile client's name.** The page shows the host the client's document came from
  and the address the code goes to, and warns when that address is only a loopback one.
- **Full coverage includes the dangerous operations.** They are marked destructive, the caller's grants still decide,
  and an OAuth grant can be read only.
- **A webhook sends data out of the installation.** Its payload is thin, its URL obeys the rules webhook jobs obey, and
  creating one takes its own permission.
- **A leaked key or token** is revoked in the Console and stops at once, at the MCP server as everywhere else, and so does every Git credential made through it.
- **A Git credential sits in a model's conversation.** It opens one repository's Git, for an hour at most, as far as its caller may go there; it never reaches the tools.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| The MCP server is a client of the REST API | The REST server already authenticates, authorizes and hides what a caller may not see, and its tests prove it. A second door onto the services would need all of that proven again, and would hold a database connection | Agreed 2026-12-14 |
| A workload of the one binary, run by the chart | One image, one version, one install, as for every server | Agreed 2026-12-14 |
| OAuth as a person and an API key, both | You asked for both | Decided 2026-12-14 |
| The Auth server is the authorization server; clients identify by metadata document, with PKCE | It already signs people in. The protocol's current revision prefers metadata documents and has deprecated dynamic registration | Agreed 2026-12-14 |
| A grant is read only or read and write, optionally held to organizations | Enough to make a safe grant easy; finer limits are what roles are for | Agreed 2026-12-14 |
| Code is written with Git; no tool writes files, and the server says so | Git for Git, MCP for operations | Decided 2026-12-14 |
| The tools cover the whole REST API, kept complete by a test | If it's doable through the API, it's doable through MCP | Decided 2026-12-14 |
| One tool per REST operation, its arguments and results read from the API's contract | Coverage is checked operation by operation and a tool can't drift from the API; a client loads the tools it needs, so their number, about 260, costs little. Replaces the first draft's tools shaped by hand | Decided 2026-12-14 |
| Cobranch starts Claude through webhooks for events, a product feature of its own | Works with what Claude can receive today, and with any other receiver | Agreed 2026-12-14 |
| Stateless Streamable HTTP on MCP 2026-07-28, with earlier revisions answered | The current revision; no sessions to store, so any replica serves any call | Agreed 2026-12-14 |
| The official Go SDK, pinned | It tracks the protocol's revisions | Agreed 2026-12-14 |
| Tools only | Resources and prompts add surface Claude doesn't need to do this work | Agreed 2026-12-14 |
| Linear project "Integration with external agents" holds the slices, skills and mods included | Your call | Decided 2026-12-14 |
| The consent page offers read only, or read and write | Enough to make a safe grant easy | Agreed 2026-12-14 |
| An administrator may also let an app run the installation, a third access the consent page offers them alone | The Back-office's tools need the installation's permissions, which an API key never holds; the consent page names the access, and the app still never manages its person's tokens, keys or grants | Decided 2026-12-15 |
| Any client may ask a person for consent | The person's consent decides, and an Owner sees which clients act in the organization | Agreed 2026-12-14 |
| OAuth is slice 2, straight after connecting with a key | Both ways in from the start | Agreed 2026-12-14 |
| The Back-office's tools come wherever the installation runs the Admin server, with no value to turn them on | The Admin API admits only the installation's administrators, whichever URL its calls come through; an opt-in value guarded only an installation that keeps its Admin server on a gateway its operators alone reach | Decided 2026-12-14 |
| Clients get Git access from a tool, as short-lived Git credentials for one repository each | Retires the API keys kept by hand for Git, and their storage; you asked for it | Decided 2026-12-16 |

Cobranch is a Kfirs project, created by Arik Kfir.

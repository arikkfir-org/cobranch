# Connecting Claude to Cobranch

Cobranch serves its tools over the Model Context Protocol (MCP), so Claude, or any other MCP client, works in an installation directly: it finds repositories, reads their code and history, creates repositories, and takes branches from push to merge; it follows their jobs' runs and their environments' deliveries, reads their logs, and reruns or redelivers them; and it files and tracks issues. This guide connects a client signed in as you with OAuth, or with an API key; the [design](../designs/mcp-server.mdx) says why it is built this way and what comes next.

```mermaid
sequenceDiagram
  participant Claude
  participant MCP as MCP server
  participant API as REST API, or Admin API for the Back-office's tools
  participant Git as Git server
  Claude->>MCP: a tool call, Authorization: Bearer <API key>
  MCP->>API: the same call, with the same key
  API-->>MCP: the answer, or the problem
  MCP-->>Claude: the same answer
  Claude->>MCP: create_git_credential for a repository
  MCP-->>Claude: its Git URL, a username and a password cbg_..., for an hour
  Claude->>Git: git clone, git push, with that username and password
```

## What you need

| | |
| --- | --- |
| The MCP server | The chart runs it once `urls.mcp` names its public URL, such as `https://mcp.cobranch.example.com` or `https://cobranch.example.com/mcp`. With `httpRoute.enabled`, the chart routes it too. Under the Console's host its path is `/mcp`, which no organization's slug may be. |
| A credential | None, to sign in as yourself with OAuth: the Auth server (`urls.auth`) signs the client in. Or an API key of your organization, which acts as itself with the roles you give it, or a personal token, which acts as you. Create a key in the Console, under the organization's settings, API keys: its secret is shown once. |
| A role for the key | The tools do exactly what the key may. Member gives `org.read`, to see the organization, and `repos.create`, to create repositories. A role on a repository gives the rest there: Reader reads its issues, Developer files and changes them, and Maintainer deletes them; managing labels takes `issues.manage` at the organization, which Owner gives. Reading a repository's code takes `repo.read` there, which Developer gives, and so does starting, rerunning and cancelling runs, `jobs.run`, and redelivering, pausing and resuming environments, `delivery.run`. |

## Signing in as you, with OAuth

```mermaid
sequenceDiagram
  participant You
  participant Claude
  participant MCP as MCP server
  participant Auth as Auth server
  Claude->>MCP: a request with no credential
  MCP-->>Claude: 401, and where to sign in
  Claude->>Auth: /authorize, with a PKCE challenge
  You->>Auth: sign in; on the consent page, allow it
  Auth-->>Claude: a code, at Claude's address
  Claude->>Auth: the code and its verifier
  Auth-->>Claude: an access token for an hour, and a refresh token
  Claude->>MCP: tool calls, as you
```

In Claude's apps, add a custom connector with the MCP server's URL and no credential, then Connect. In Claude Code on a computer, `claude mcp add --transport http cobranch https://mcp.cobranch.example.com`, then `/mcp` to sign in. Your browser opens Cobranch's consent page, which names the app, where it comes from and where it sends you back to. You choose:

| | |
| --- | --- |
| What it may do | Read only: it reads what you may read, and changes nothing. Read and write: it does what you may do, but never runs the installation. Read, write and run the installation, which only administrators are offered: it also runs the installation through the Back-office's tools. Whichever you pick, it never manages your tokens, keys, sessions or apps |
| Where | All your organizations, including those you join later, or only the ones you pick. An app that runs the installation acts in all of them |

Claude then acts as you, and what it does is recorded as yours, with the app's name beside yours in the activity. It renews its hourly access token with its refresh token; a refresh token unused for 30 days, or used twice, ends the grant. Git still needs a credential of its own, since Claude keeps its token to itself: Claude asks `create_git_credential` for one ([Writing code](#writing-code)).

Your account lists the apps that act as you under Connected apps: where each comes from, what it may do and where, when you approved it and when it last acted. End access stops one at once: its tokens stop working, and it has to ask you again. An organization's Owners see, under its settings, Connected apps, which apps act in it and for whom.

## With an API key, in Claude's apps

Add a custom connector: its URL is the MCP server's, and its sign-in method is an API key, which Claude sends as `Authorization: Bearer` on every request. The connector then serves every chat, and Claude Code's sessions in the cloud.

The connector shows Cobranch's mark: the MCP server sends it as its icon when a client connects. Where Claude doesn't take a server's icon, it shows the favicon of the connector's domain instead, which is Cobranch's only when the Console answers that domain's root, as it does with the MCP server at `https://cobranch.example.com/mcp` and the Console at `https://cobranch.example.com`; any other site there shows its own. Claude reads the icon when the connector is added: to show a new one, remove the connector and add it again.

## With an API key, in Claude Code on a computer

```sh
claude mcp add --transport http cobranch https://mcp.cobranch.example.com \
  --header "Authorization: Bearer <API key>"
```

Any other MCP client connects the same way: Streamable HTTP at the server's URL, with the credential as a bearer token.

## Writing code

Code is written with Git, never through a tool: the server tells every client so when it connects, with the Git server's address. For Git's password, call `create_git_credential` for the repository, with `access` `write` to push: it answers the repository's Git URL, `<Git URL>/<org>/<repo>.git`, a username and a password `cbg_…`. Clone over HTTPS with them, commit, and push a branch.

That password acts as you, or as the key you connected with, through that credential: it works for an hour at most, and stops sooner once that credential ends. It opens that repository's Git alone, never another repository or a tool, and pushes as far as you may push there. Ask for another once Git refuses it; you may hold 20 at once for a repository. An API key, a personal token or an SSH key still works with Git directly, if you'd rather give Git one of its own.

## The tools

Every tool that works in an organization takes its slug as `org`, and one that works in a repository takes its slug as `repo`. A tool's arguments and its answer are those of the operation it performs: the REST API's, or the Admin API's for the Back-office's tools. An argument the operation repeats in its query, such as a list's `state`, is an array; one that changes an object by a merge patch takes `null` to clear a field, such as an issue's `assigneeID`.

| Tool | What it answers |
| --- | --- |
| `whoami` | Who the credential acts as |
| `list_organizations` | The caller's organizations: a person's memberships, an API key's own |
| `list_repositories`, `get_repository` | An organization's repositories; one of them |
| `create_repository` | Creates an empty repository |
| `create_git_credential` | A password for one repository's Git over HTTPS, acting as the caller, for an hour at most: `read` (the default) to clone and fetch, `write` to push too |
| `list_files` | A directory at a branch, a tag or a commit |
| `find_files` | The path of every file at a branch, a tag or a commit |
| `read_file` | A file's text, up to 1 MiB |
| `get_raw_file` | A file's bytes as they are: text as text, an image as an image, anything else in base64 |
| `blame_file` | Which commit last changed each line of a file |
| `list_commits`, `get_commit`, `get_commit_diff` | History of a branch or a path; one commit; its change |
| `list_tags` | A repository's tags |
| `list_branches`, `get_branch` | A repository's live branches; one of them, Cobranch's pull request: its head, status, checks, what a merge still needs, description and issues |
| `get_branch_diff`, `count_branch_changes` | A branch's change against `main`, file by file; how many files and lines it changes |
| `get_markdown_diff` | A Markdown file's change between two commits, rendered with what changed marked |
| `set_branch_description` | Writes a branch's description, as a pull request's |
| `merge_branch` | Merges a branch into `main` past its merge queue, with `skipQueue` and `repo.bypass`; without them it answers `merge.queue_required` |
| `get_auto_merge`, `enable_auto_merge`, `disable_auto_merge` | A branch's auto-merge while it is on (while it is off, `get_branch`'s `autoMergeEnded` says why); turns it on, which adds the branch to `main`'s merge queue once it is Ready, the way every branch merges; turns it off |
| `delete_branch`, `restore_branch` | Deletes a branch's ref, which archives it; brings an archived branch back |
| `find_branch_by_number` | The branch of a number, live or archived, as in `kfirs/website#412`: its name and its ID |
| `list_archived_branches`, `get_archived_branch` | A repository's archived branches; one of them, by its ID |
| `get_archived_branch_diff`, `count_archived_branch_changes` | An archived branch's change as it was when archived; its counts |
| `delete_archived_branch` | Deletes an archived branch for good |
| `list_annotations`, `set_annotation`, `delete_annotation` | A commit's annotations, its checks; sets or deletes the caller's own |
| `list_jobs` | A repository's jobs that have run |
| `list_runs`, `get_run`, `list_run_steps` | A repository's runs, by branch, commit, job or state; one; its steps, with how each ended |
| `list_run_artifacts`, `get_run_artifact` | The artifacts a run kept; one, with where to download its archive |
| `read_run_log`, `read_run_logs` | One container's log of a run, or every container's |
| `run_job`, `start_run` | Starts a job that has a manual trigger, at a branch's head; starts a run that waits for a member |
| `rerun_run`, `cancel_run` | Runs an ended run again; cancels a run that hasn't ended |
| `post_event` | Posts an event, which runs the jobs that follow its name |
| `list_environments`, `get_environment`, `list_environment_objects`, `list_environment_releases` | A repository's environments; one; what it holds; its Helm releases |
| `list_delivery_targets` | The targets main's `/cobranch.yaml` declares |
| `list_deliveries`, `get_delivery`, `list_archived_branch_deliveries` | An environment's deliveries; one; an archived branch's |
| `list_delivery_roots`, `list_delivery_terraform_roots`, `list_delivery_image_roots`, `list_delivery_bucket_roots` | A delivery's roots, with how each ended; what its Terraform roots change, how their applies ended and their outputs; what its image roots copied; what its bucket roots wrote and deleted |
| `read_delivery_log`, `read_delivery_logs` | One container's log of a delivery's root, or every one's |
| `redeliver_environment`, `pause_environment`, `resume_environment`, `start_delivery` | Delivers the head of an environment's branch, or the tag it was last given, again; pauses it; resumes it; starts a delivery that waits for a member |
| `list_issues`, `get_issue` | The issues a view or a filter shows, grouped and sorted, and epics when a condition on `kind` asks for them; one of them |
| `list_issue_groups` | How many issues each of a view's groups holds |
| `list_issue_views`, `get_issue_view`, `create_issue_view`, `update_issue_view`, `delete_issue_view` | An organization's saved views of its issues, personal and shared |
| `pin_issue_view`, `unpin_issue_view` | Pins a view to the sidebar; unpins it |
| `create_issue`, `update_issue`, `delete_issue` | Files an issue in the repository `repositoryID` names, or with `kind` `epic` an epic, which holds issues; changes, closes or moves it to another repository, or puts it in an epic with `epicNumber`; deletes one filed by mistake |
| `import_issue` | Brings in an issue from elsewhere, with its number, creator, dates and comments; it takes `issues.import`, which Owner gives |
| `preview_issue_description` | Shows a draft of an issue's description as the issue will show it, and saves nothing |
| `list_issue_branches`, `list_issue_activity` | The branches linked to an issue, each with its verb, fixes or part-of; what happened to it |
| `list_branch_issues`, `link_branch_issue`, `unlink_branch_issue` | The issues a branch fixes or is part of; links it to one by hand, or sets the link's verb; unlinks it from one |
| `list_issue_relations`, `add_issue_relation`, `remove_issue_relation` | An issue's relations to other issues; relates it to another; removes a relation |
| `place_issue_in_epic` | Moves an issue before or after another in the order of its epic's issues |
| `list_issue_artifacts`, `attach_issue_artifact`, `update_issue_artifact`, `detach_issue_artifact` | An issue's artifacts; attaches one, saying whether the issue's readers may open it; opens or closes it; takes it off |
| `create_issue_file_upload` | An address and a password that take one file for an issue, once, within the hour: send it there with `curl`, as the tool says. `openToReaders` says whether the issue's readers may open it |
| `get_issue_access`, `share_issue`, `unshare_issue` | Whom an issue is shared with; gives a member, agent or API key the role reader or editor on that issue alone; takes it back |
| `list_labels`, `get_label`, `create_label`, `update_label`, `delete_label` | An organization's labels |

A page of a list that has another after it answers `nextCursor`: pass it as `cursor` for the next page. It holds the page's filters and size too, so it is enough alone, and it wins over arguments repeated beside it.

A diff, a branch's, an archived branch's or a commit's, is whole unless `path` names the files or directories to hold it to, such as `["src/auth", "README.md"]`: a directory holds every file under it, and a path is taken as it is, not as a pattern.

A log tool answers a log's last 200 lines as `text`, or 200 from line `fromLine`, counted from 1; `lineCount` asks for another number.

### Conversation and reviews

A branch's chat is its review comments and discussion, and an issue's chat is its comments: threads of Markdown messages, some on lines of a file. Each person also has conversations of their own, about an organization, a repository or with an agent, which only they read. Each holder of a chat has its own tools, by the same names.

| Tool | What it does |
| --- | --- |
| `list_branch_threads`, `get_branch_thread`, `get_branch_message` | A branch's chat, a page of threads newest first; one thread with its messages; one message |
| `start_branch_thread`, `post_branch_message` | Starts a thread, on lines of a file at a commit with `anchor`; replies in one |
| `list_branch_chat_updates` | The chat's changes after `updatesCursor`, which a list's page answers, to follow it |
| `resolve_branch_thread` | Resolves a thread, or with `resolved` false opens it again |
| `edit_branch_message`, `delete_branch_message` | Changes the body of one of the caller's messages; deletes a message, which keeps its place marked deleted |
| `…_archived_branch_…` | The same for an archived branch's chat, by its `archivedBranchID` |
| `…_issue_…` | The same for an issue's chat, by its `number` |
| `…_repository_conversation_…`, `…_organization_conversation_…`, `…_agent_conversation_…` | The same for the caller's own conversations; a thread with an agent asks it |
| `list_reviews`, `get_review` | The reviews of a commit, such as a branch's head; one review |
| `submit_review` | Reviews a commit: approved, changes_requested or neutral, with comments on lines that open threads on the branch's chat, and replies to threads already open there, posted with it |
| `request_review` | Asks one of the agents reviewing a branch's head, by username or the only one, to review it again |
| `get_viewed_files`, `update_viewed_files` | The files of a branch the caller marked Viewed; marks files or, with `null`, takes their marks off |

A message that names `askedAgentID` asks one of the organization's agents, whose task answers in the thread. Resolving a thread and editing or deleting a message take `ifMatch`: its `version`, as a list of threads shows it, or its `etag`. Reading a branch's chat takes `repo.read` and writing in it `messages.post`, and resolving another's thread or deleting another's message `messages.moderate`, but a review's comment on a branch whose head you wrote or pushed, which `messages.post` resolves; an issue's takes `issues.read`, `issues.write` and `issues.manage`; submitting a review takes `reviews.submit`.

### Organizations, members and keys

| Tool | What it does |
| --- | --- |
| `create_organization`, `get_organization`, `update_organization`, `delete_organization` | Creates an organization; reads one with its settings; changes its name, slug, membership role, sign-in providers, issue key or whether it takes join requests; deletes it with everything it holds |
| `set_organization_visibility`, `leave_organization` | Turns an organization public or private; leaves it |
| `get_organization_overview`, `list_organization_activity`, `list_branches_needing_attention` | How its work stands over a period of days; what happened in its repositories; the branches that need the caller |
| `get_organization_usage`, `get_organization_spend` | What it takes of its limits; what its agents spent in a month |
| `list_members`, `remove_member`, `grant_member_role`, `revoke_member_role` | Its members with their roles; removes one; gives or takes a role |
| `list_roles`, `create_role`, `update_role`, `delete_role`, `list_permissions` | Its roles, built-in and custom; defines, redefines and deletes a custom one; the permissions a role may hold |
| `invite_member`, `list_invitations`, `cancel_invitation` | Invites an email address; the invitations that wait; cancels one |
| `list_my_invitations`, `accept_invitation`, `decline_invitation` | The caller's invitations; joins through one or declines it |
| `request_to_join`, `list_join_requests`, `approve_join_request`, `decline_join_request`, `list_my_join_requests` | Asks to join; the requests that wait; approves or declines one; the caller's own |
| `list_organization_connected_apps` | The apps that act in it as its members, with who let each in |
| `list_api_keys`, `create_api_key`, `delete_api_key` | An organization's API keys with their roles and secrets; makes one, answering its secret once; deletes one |
| `grant_api_key_role`, `revoke_api_key_role`, `rotate_api_key`, `revoke_api_key_secret` | Gives or takes a key's role; gives it a new secret beside the old; revokes a secret |
| `update_me`, `check_username` | Changes the caller's username, freeing their old one at once; whether a person or an agent holds a username, without saying who |
| `get_principal` | Who holds a username, such as one an @mention names, with the organizations it belongs to that the caller reads |
| `get_my_preferences`, `update_my_preferences`, `get_my_usage` | The caller's preferences, such as the Console's theme; changes them; what the caller takes of their own limits |
| `list_my_sessions`, `revoke_my_session`, `list_my_tokens`, `revoke_my_token`, `list_my_connected_apps`, `end_my_connected_app`, `list_my_ssh_keys` | The caller's sign-in sessions, personal tokens, connected apps and SSH keys; ends a session; revokes a token; ends an app's access |
| `get_home`, `get_installation`, `get_version` | The repositories the caller reads and the public ones; what the installation allows of public access, and where its Console and Git server answer; Cobranch's version |

Each takes the permission its operation takes in the REST API, or in the Admin API for the Back-office's tools, such as `org.manage` to change an organization and `org.principals.manage` for its API keys. Only a person makes an API key or changes its roles, so a tool connected with a key is refused there; adding or deleting an SSH key and making a personal token take a session in the Console.

### Repository settings, secrets and mirrors

| Tool | What it does |
| --- | --- |
| `update_repository`, `delete_repository`, `set_repository_visibility` | Changes a repository's slug, name or description; deletes it with everything it holds; turns it public or private |
| `get_directory_history` | What last changed a directory and each of its entries, as `git log -- path` tells it |
| `list_repository_access`, `list_repository_roles`, `grant_repository_role`, `revoke_repository_role` | Who holds roles on a repository; the roles it grants; gives or takes one |
| `list_secrets`, `list_repository_secrets`, `create_secret`, `create_repository_secret` | An organization's or a repository's secrets, by name; adds one |
| `get_secret`, `replace_secret`, `delete_secret` | One secret, by its ID, without its value; renames it or replaces its value; deletes it |
| `list_secret_access`, `grant_secret`, `revoke_secret` | Who receives a secret; lets a member, API key, job or agent receive it; takes that back |
| `get_mirror_connection`, `create_mirror`, `list_mirrors`, `get_mirror` | How a repository would mirror to a remote, and the GitHub page a person opens for a GitHub one; adds a mirror; its mirrors; one of them |
| `change_mirror`, `delete_mirror` | Pauses or resumes a mirror, or aims it at another remote; deletes it |
| `get_mirror_plan`, `sync_mirror`, `list_mirror_syncs` | What a waiting mirror's sync would do; syncs it now, confirming that plan by `planID`; its history |
| `list_publication_checks`, `start_publication_check`, `get_publication_check`, `decide_publication_finding` | A repository's checks for what looks like a secret in what publishing it would make public; starts one; one with its findings; fixes or dismisses a finding |
| `…_organization_publication_check…`, `decide_organization_publication_finding` | The same for an organization's own content |
| `list_log_findings`, `decide_log_finding` | What looks like a secret in a public repository's run logs; fixes or dismisses one |

A secret's value goes in and never comes out: no tool answers it. Reading a repository's access, roles, mirrors and directory history takes `repo.read`. Changing its settings, and its publication checks and log findings, take `repo.manage`; its mirrors take `repo.mirrors.manage`, and `repo.manage` too for a public remote; its secrets take `secrets.manage` where they live. Granting a role on it takes `org.grants.manage` and every permission the role gives there, and granting a secret `org.grants.manage` and `secrets.read` on the secret.

### Agents, tasks, models and artifacts

| Tool | What it does |
| --- | --- |
| `list_agents`, `create_agent`, `get_agent`, `update_agent`, `delete_agent` | An organization's agents; makes one with its instructions and grants; one of them; changes its name, username, instructions or spending cap; deletes it |
| `grant_agent_role`, `revoke_agent_role` | Gives or takes an agent's role at its organization; it keeps one that reads the organization |
| `set_agent_image`, `set_agent_model`, `set_agent_secrets` | The image an agent's tasks run in; the model it runs on; the secrets its tasks receive |
| `list_tasks`, `assign_task`, `get_task`, `cancel_task` | An organization's tasks, by agent, repository, branch or state; assigns an agent a task, perhaps in a branch's chat thread; one of them; cancels it |
| `list_task_transcript`, `get_task_transcript_entry` | What a task's agent did, entry by entry |
| `list_model_providers`, `get_model_provider`, `set_model_provider`, `remove_model_provider` | The model providers an organization added and those it may add; adds one with the secret that holds its API key, or names another; removes it |
| `list_models`, `get_model`, `set_model` | The models an organization's agents may run on, which the installation's catalog lists, with their prices; makes one the default |
| `list_organization_artifacts`, `list_repository_artifacts`, `create_organization_artifact`, `create_repository_artifact` | An organization's or a repository's documents, diagrams, reports and pages; writes one |
| `get_artifact`, `update_artifact`, `delete_artifact` | One artifact; changes its title, summary or who reaches it; deletes it |
| `get_artifact_access`, `share_artifact`, `unshare_artifact`, `list_my_artifact_access` | Who reaches an artifact; gives a member, API key or agent a role on it; takes it back; whom the caller let reach all of theirs |
| `list_artifact_versions`, `get_artifact_version`, `get_raw_artifact_version`, `add_artifact_version` | An artifact's versions; one with its body; its body as its media type serves it; writes the next |

Making an agent takes `agents.create`, and changing one `org.principals.manage`; only a person names an agent's image, model and secrets or changes its spending cap, so a tool connected with a key is refused there. Models and their providers take `org.manage`, assigning tasks `agents.assign`, and artifacts `artifacts.create`, `artifacts.write` or `artifacts.manage` on them. A task's own token appends its transcript, and only a session shares all of a person's artifacts, so no tool does either.

### Webhooks

| Tool | What it does |
| --- | --- |
| `list_webhooks`, `list_repository_webhooks`, `get_webhook` | An organization's or a repository's webhooks; one of them. Never a signing secret or a header's value |
| `create_webhook`, `create_repository_webhook` | Adds a webhook, and answers its signing secret, this once |
| `replace_webhook`, `delete_webhook` | Changes a webhook, keeping a header's value where the header is given without one; deletes it |
| `replace_webhook_signing_secret` | Replaces a webhook's signing secret, and answers the new one, this once |
| `list_webhook_deliveries` | A webhook's deliveries, newest first, with how each ended |
| `list_organization_webhook_events`, `list_repository_webhook_events` | The events of the kinds asked for after a cursor, oldest first, those of a repository's branch when asked: a day of them, the same a webhook would post. Without a cursor, none and a cursor at now; with `since`, a time, in its place, those recorded since a minute before it |

Managing an organization's webhooks takes `webhooks.manage` there, which Owner gives, and a repository's takes it there, which Maintainer gives too. Adding or changing one, or reading its deliveries, also takes reading what its events carry: `repo.read` where the webhook lives, and `issues.read` there for `issue.changed` and `message.posted`. Reading the events takes no webhook and no `webhooks.manage`, only reading what they carry, the same way, there.

### Reviewers

| Tool | What it does |
| --- | --- |
| `list_reviewers`, `get_reviewer` | An organization's reviewers: agents of its own, each with the repositories, branches and paths it reviews and its instructions; one of them |
| `create_reviewer`, `update_reviewer`, `delete_reviewer` | Adds a reviewer of one of the organization's agents, by username; changes one, keeping what it leaves out; removes one, keeping its agent |
| `list_repository_reviewers` | Every reviewer of a repository's pushes: the organization's whose repositories take it, then those its main `/cobranch.yaml` declares under `reviewers` |

Reading an organization's reviewers takes `org.read`, and changing them `org.manage`, which Owner gives; a repository's reviewers take `repo.read` there. A repository's own reviewers change in its main `/cobranch.yaml` alone ([review agents](../designs/review-agents.mdx#in-a-repository)).

### The Back-office

Where the installation runs the Back-office (`urls.admin` in the chart's values), the Back-office's tools run the installation through the Admin API, for its administrators alone: the Admin API refuses everyone else. Sign in with OAuth and allow **Read, write and run the installation**, which the consent page offers administrators alone. An app allowed less, or an API key, gets only `admin_get_version` and `admin_whoami` answered.

| Tool | What it does |
| --- | --- |
| `admin_get_version`, `admin_whoami` | The Admin server's version; the installation's permissions the caller holds |
| `admin_list_organizations`, `admin_create_organization`, `admin_enter_organization` | Every organization of the installation; creates one for its first Owner; makes the administrator an Owner of one, recorded with its reason |
| `admin_get_organization_limits`, `admin_change_organization_limits` | An organization's limits; sets its own, or clears them with `null` |
| `admin_list_users` | Every user of the installation |
| `admin_list_start_problems` | What the controller tried and failed to start and tries again, and the pods the cluster hasn't started, in every organization, each with the error its members don't read |
| `admin_get_settings`, `admin_change_settings`, `admin_remove_github_app` | The installation's settings, those the chart's values lock among them; changes the others; forgets the GitHub App |
| `admin_list_identity_providers`, `admin_add_identity_provider`, `admin_get_identity_provider`, `admin_change_identity_provider`, `admin_remove_identity_provider` | The identity providers people sign in with; adds, changes or removes one administrators added |
| `admin_list_id_token_keys`, `admin_replace_id_token_keys` | The keys that sign jobs' ID tokens; replaces them all with a new one, for a key that leaked |
| `admin_get_model_catalog`, `admin_sync_model_catalog` | The installation's model catalog, where it came from and how many models each provider has; syncs it from its URL now |

## Changing what was read, and waiting for a change

An answer that the REST API or the Admin API tags with an ETag carries it as `etag`, quoted, as the `ETag` header gives it. A tool takes its operation's `If-Match` and `If-None-Match` headers as the arguments `ifMatch` and `ifNoneMatch`, which take that `etag`, or a bare value such as an object's `version` or a commit's name, which the tool quotes, or `*`. A parameter or body property the API marks deprecated is no argument of a tool: `set_model` takes no `ifNoneMatch` and no prices.

| To | Pass | And the tool |
| --- | --- | --- |
| Change an object only while it is the one you read | The read's `etag` as `ifMatch` | Answers the changed object, or the API's `412` once it changed meanwhile. Where the API refuses a change without `If-Match`, the tool requires `ifMatch`; `*` changes whichever is there. |
| Wait for an object or a list to change | The last answer's `etag` as `ifNoneMatch`, and `waitSeconds`, up to 50 | Answers as soon as it changes, or `{"etag": …, "unchanged": true}` once the time is up. Ask again with the same `etag` to wait on. |
| Know whether you still hold the latest | The last answer's `etag` as `ifNoneMatch` alone | Answers it again if it changed, or `unchanged` at once. |

The REST API waits at most 15 seconds at a time: for a longer `waitSeconds`, the MCP server asks it again until the time is up. The Admin API doesn't wait: its tools take `ifNoneMatch` alone. 50 seconds stays under the minute that MCP clients give a call unless told otherwise.

## Starting Claude when something happens

A webhook posts an event to an HTTPS address when it happens, so Claude can start on it instead of asking.

1. In Claude Code, give a routine an API trigger, and keep its URL and token.
2. In Cobranch, add a webhook to the organization or a repository, with `create_webhook` or `create_repository_webhook`: the trigger's URL, the events to start on, such as `review.submitted`, body format `text`, and three headers, `Authorization` as `Bearer <token>`, `anthropic-version` as `2023-06-01` and `anthropic-beta` as `experimental-cc-routine-2026-04-01`. The headers' values are sealed, and never shown again.
3. Write the routine's prompt to say what to do with the event it is given, which names what happened and where, and connect the routine to Cobranch as above, so it reads the rest through the tools.

The events are `push`, `branch.status_changed`, `branch.merged`, `run.ended`, `review.submitted`, `message.posted`, `issue.changed`, `delivery.ended`, `auto_merge.changed`, `run.stalled`, `delivery.stalled` and `task.stalled`. The last three say that Cobranch has failed to start a queued run, a queued delivery or a delivery's root for ten minutes and keeps trying, or that the cluster hasn't started a running run's, root's or agent's task's pod for that long (`action` `stalled`, with the step that failed or what the pod waits for), and that it started after all (`resumed`). A task's is resumed too once the pod it stalled on stops for want of an answer or another replaces it, and says so only of a task that works in a repository and isn't private, and names the branch it works on. A post that fails is tried again for a day, and `list_webhook_deliveries` shows how each ended.

A webhook can watch only some branches and issues. Give it `branches`, by exact name, or `issues`, by number, or both. It then gets only the events about one of them: a push to a watched branch, its merge, a review or message on it, a run or delivery of it, main's run of the commit its merge made, and main's delivery that carries its merge. A delivery of main names the branches whose merges it carries in `delivery.branches`: those merged since the environment's last delivery that succeeded, so a merge is named by the delivery that brings it, even when that is a later merge's. An organization's webhook matches a branch name in every repository. To watch one repository's branch only, add the webhook to that repository. `replace_webhook` keeps the lists it isn't given, and `[]` clears one.

A header can copy its value from another webhook instead of having one. Name the header and set `fromWebhookID` to a webhook whose header of the same name holds the value, such as one where a person entered a routine's token. Cobranch copies the value inside, and no answer shows it. The other webhook may be in any organization where you hold `webhooks.manage`.

A Claude Code session needs no webhook to hear of a branch's events: it waits for them, as [Cobranch in Claude Code](claude-code.md#waiting-for-events) says.

## Subscribing to events

A client can hear the same events without a webhook: the MCP server serves the protocol's events extension, `io.modelcontextprotocol/events`, by polling, so Claude Code, running on a computer that no webhook reaches, starts work when something happens.

```mermaid
sequenceDiagram
  participant Client as Claude Code
  participant MCP as MCP server
  participant API as REST API
  Client->>MCP: events/list
  MCP-->>Client: the nine kinds, each narrowed by org, repo and branch
  Client->>MCP: events/poll run.ended {org, repo, branch}, cursor null
  MCP->>API: GET .../webhook-events?kind=run.ended, with the client's credential
  API-->>MCP: none yet, and a cursor at now
  MCP-->>Client: the cursor; poll again in 10 seconds
  Client->>MCP: events/poll run.ended, from the cursor
  MCP->>API: the same read, after the cursor
  API-->>MCP: the runs that ended since, those the credential may read
  MCP-->>Client: the events, and the next cursor
```

- **The events** are the kinds webhooks post, each the same thin event: what happened and where, with IDs, names and URLs to read the rest through the tools. Each takes `org`, an organization's slug, and may take `repo`, one of its repositories, and `branch`, one of that repository's branches; `issue.changed` names no branch.
- **A poll** answers at most 100 events, oldest first, or the `maxEvents` asked for, with the cursor to poll from next; `hasMore` asks for the next poll at once. A null cursor starts from now, with no events. The server asks for the next poll in 10 seconds.
- **A day of events is kept.** A cursor older than a day answers no events and `truncated`, with a cursor at now: the events between were cut short, so read what changed through the tools.
- **Each poll reads as the client's credential, there and then:** the client hears only events it may read, `repo.read` where they happened and `issues.read` there for `issue.changed` and `message.posted`, and stops hearing them once it may read them no more. The server keeps no subscription.

In Claude Code, events need version 2.1.345 or later, in an interactive session in a terminal, with `CLAUDE_CODE_EXPERIMENTAL_MCP_EVENTS=1` in its environment, and the server added with `claude mcp add`, as above, or in a project's `.mcp.json`: a connector added in Claude's apps carries no events yet. Then ask Claude to subscribe, such as "when a run of acme/api's main ends, tell me how it ended".

Any other client polls the same way, or reads the REST API's `GET /v1/orgs/{org}/webhook-events` and `GET /v1/orgs/{org}/repos/{repo}/webhook-events` directly, with the same cursor.

## When it doesn't work

| What you see | Why |
| --- | --- |
| `401` when connecting | The request carries no bearer token, something that is neither an API key, a personal token nor an OAuth access token, or one that is unknown, expired or revoked. With `urls.auth`, the answer tells the client where to sign in. |
| Cobranch can't ask you about this app | The app's client document couldn't be read, or doesn't list the address the app asked to send you back to. Nothing was shared. |
| `organization.not_found` or `repository.not_found` signed in with OAuth | You allowed the app only in other organizations, so this one is hidden from it. Sign in again to choose otherwise. |
| `auth.forbidden` signed in with OAuth | You may not do it yourself, or it is the installation's administration, which an app does only where an administrator allowed it to run the installation. |
| `app.forbidden` signed in with OAuth | The app asked to end one of your sessions or tokens, which an app never does. |
| `app.read_only` signed in with OAuth | You allowed read only, so the app changes nothing. Sign in again to allow read and write, or, an administrator, read, write and run the installation. |
| `403` when connecting | The request names an `Origin`: it comes from a page in a browser, which the MCP server answers none of. |
| A tool's error with a `code` | The API refused the call, and the code says why: `auth.forbidden` when the key lacks the permission, `repository.not_found` when it may not see the repository, `git.unavailable` when the installation runs no Git server, `git_credential.limited` when the caller already holds 20 Git credentials for the repository. |
| `list_organizations` answers none | The key holds no role that gives `org.read` at its organization. |
| `events/poll` answers `truncated` | Its cursor is older than a day, or its events are older than the `maxAgeMs` asked for: they were cut short. Read what changed through the tools, and poll on from the cursor it answered. |
| `events/poll` refused with `-32020` | The request's `Mcp-Name` header doesn't carry the event its `name` asks for, as the protocol's revision requires. |
| A tool's error with `precondition.failed` | The object changed since the read whose `etag` the call passed as `ifMatch`: read it again, and decide again. |

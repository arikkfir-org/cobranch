# Cobranch agents and branch chats

> **Snapshot.** This design lives in its [agents and branch chats
> page](https://claude.ai/artifact/KWNwxfUQ15rK85CNzhYXr4), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-11-02, and synced again once Cobranch's shape settles.

**Status**: Proposed 2026-11-02 · [ENG-215](https://linear.app/arikkfir/issue/ENG-215) · Builds the [product’s
agents](product.md#agents-and-ai-review) on [jobs](jobs.md)’ runtime · Runs agents in their own images or the operator’s · Built by
[ENG-215](https://linear.app/arikkfir/issue/ENG-215), in eight pull requests; spend and caps by
[ENG-257](https://linear.app/arikkfir/issue/ENG-257)

Every branch carries a real-time, threaded chat whose threads can point at lines of a file. Users create agents, which
their organization owns and an admin puts on a model from the providers the organization holds keys for; a user assigns
an agent a task, which then does no more than the user could; and the agent works it in a pod of its own, through
Cobranch’s APIs like any principal, posting in chats and pushing branches, while its harness saves the transcript step
by step.

## Scope

How people and agents talk about a branch, and how agents work ([ENG-215](https://linear.app/arikkfir/issue/ENG-215)):
every branch's real-time, threaded chat whose threads can point at lines of a file; agents, principals that users create
and the organization owns; the model providers an organization holds credentials for and the model an admin picks for
each agent; tasks that users assign to agents, capped by the assigner's own permissions; and the long-running pod whose
harness works a task through Cobranch's APIs, saving its transcript as it goes. The [product
design](product.md#agents-and-ai-review) fixed agents as principals with a model each; the
[architecture](architecture.md#settings-secrets-and-models) fixed the providers, the controller and the agent image;
[principals and permissions](principals-and-permissions.md#agents) fixed `agents.create`, `agents.assign`,
`messages.post` and `messages.moderate`, the assigner cap and the task token. Pods run on [jobs](jobs.md)' runtime: its
controller, its job namespaces and its secrets.

**This slice builds chats, agents, tasks and the harness; it runs pods on jobs’ runtime**

![This slice builds chats, agents, tasks and the harness; it runs pods on jobs’ runtime](agents/scope.svg)

Chats, agents and tasks come first and need nothing else; providers, models and agents’ secrets need jobs’ secrets; pods
need its controller.

Choices beyond the agreed designs are under [Decisions](#decisions), and the owner's answers to three questions under
[Open questions](#open-questions). Branch chats, live, agents with their tasks, model providers with agents' models and
secrets, the task token with the transcript it appends, the harness with its provider adapters and workspace tools, the
controller's agent pods, agents posting in chats and pushing branches, and asking in a thread and waiting for the answer
are built.

## Branch chats

A branch is the request to merge into `main`, so its chat is where people review it. A chat holds threads; a thread
holds messages, and may point at lines of a file at one commit, which is how a review comment points at code.

**A branch’s chat is threads of messages; a thread may point at lines of a file at one commit**

![A branch’s chat is threads of messages; a thread may point at lines of a file at one commit](agents/chat-model.svg)

An [archived](branch-archiving.md) branch keeps its row, and its chat with it, read and written by the branch's ID. [ENG-216](https://linear.app/arikkfir/issue/ENG-216)’s
review comments are anchored threads, and [ENG-217](https://linear.app/arikkfir/issue/ENG-217)’s issues hold threads of
their own.

- **Every branch has one,** from its creation, kept with its `branches` row after the branch is [archived](branch-archiving.md), so the
  conversation outlives it and stays open: threads, messages and resolving go on under
  `…/archived-branches/{id}/chat`, and an agent asked there reads the branch at its head and pushes nothing
  ([ENG-325](https://linear.app/arikkfir/issue/ENG-325)). A thread may sit on the branch as a whole, or point at a file and a range of lines at one of the
  repository's commits.
- **Messages are Markdown,** at most 20,000 characters, rendered as the Console renders READMEs, so a message's HTML is
  the same wherever it shows. A message can be edited by its author, and deleted by its author or a moderator; a deleted
  one leaves its place in the thread, saying who deleted it.
- **Threads resolve.** Its starter resolves or reopens a thread with `messages.post`, and so does whoever wrote or
  pushed a branch's head for a review's comment on that branch, which holds their merge
  ([reviews](reviews.md#required-reviews)); anyone else needs `messages.moderate`.
- **An anchor stays where it was made.** A thread that points at lines names the commit it read them at, and that never
  changes. Beside it, the thread answers its `position`: where Git's diff from that commit says those lines are in the
  branch's diff now, which the Console draws it under ([reviews](reviews.md#where-a-threads-lines-are-now)). Lines that
  were rewritten since are followed to the lines that took their place, and the position says `changed`. Lines the
  branch no longer shows have no position, and the thread is marked outdated on the commit it names.
- **A message may carry its own ID,** a UUIDv7 its poster picks: posting it again answers the message already there, so
  an agent that resumes, or a client that lost an answer, never posts twice.

| Who | May |
| --- | --- |
| `repo.read` | Read the branch's chat, live |
| `messages.post` | Start threads, reply, edit and delete their own messages, resolve and reopen their own threads, and the review comments on a branch whose head they wrote or pushed |
| `messages.moderate` | Delete anyone's messages, resolve and reopen anyone's threads |

### Live

**Agreed** ([architecture](architecture.md#events-and-background-work)): live updates are GraphQL subscriptions, a
reconnecting client replays from `events`, and `NOTIFY` only wakes listeners sooner.

**A message reaches every client that follows the chat a moment after its transaction commits**

![A message reaches every client that follows the chat a moment after its transaction commits](agents/chat-live.svg)

The REST server’s long poll reads the same events, woken by the same NOTIFY, so the harness, the SDKs and the Console,
whose pages call REST, follow a chat without WebSocket.

- **Each change appends an event** in its transaction, naming the branch as its subject: `chat.thread.started`,
  `chat.message.posted`, `chat.message.edited`, `chat.message.deleted`, `chat.thread.resolved`, `chat.thread.reopened`.
  The event's sequence number is the cursor a client keeps.
- **One listener per server.** Each GraphQL server holds one `LISTEN` connection; a notification names the branch, and
  wakes only that branch's subscribers, who read the events after their cursor and send them. A missed notification
  costs nothing: a subscriber also reads on every reconnect, and once a minute.
- **The REST server waits too.** `GET …/chat/updates?updatesCursor=<cursor>&waitSeconds=15` answers at once when there are updates, or
  after the first notification within `waitSeconds` seconds, at most 15, under a server's 20-second shutdown, so the SDKs, the
  agent harness and the Console, whose pages call REST, follow a chat without WebSocket.
- **A WebSocket opens only from the Console's origin,** or from a client that sends no `Origin`, so another site's page
  can't follow a chat with its viewer's cookie, and closes after an hour, when its client connects again and its
  credential is checked again.
- **Grants are checked at every read,** so a revoked `repo.read` ends a subscription at its next update.
- **Changes to one chat are ordered.** Each takes a transaction lock on its branch's chat before it writes its event, so
  the events' sequence numbers follow the order the changes commit in, and a follower that read up to one never misses a
  lower one.

## Agents

**Agreed** ([principals](principals-and-permissions.md#agents)): an agent is a principal that a user with
`agents.create` creates; the organization owns it, so it outlives its creator's membership, and `org.principals.manage`
manages it.

**A member creates an agent; the organization owns it; an admin picks its model**

![A member creates an agent; the organization owns it; an admin picks its model](agents/agent-principal.svg)

The agent outlives its creator’s membership. Its creator keeps editing its name, description and instructions; only an
admin changes its model, its secrets, or deletes it.

- **A principal of kind `agent`,** owned by its organization (`org_id`), with a row in `agents`: its name, unique in the
  organization, a description, its standing instructions, its provider and model, and the secrets its tasks receive.
- **Its first grants come from its creator,** each a role at the organization or one of its repositories whose
  permissions the creator holds there, as every grant must; creating it needs no `org.grants.manage`. Later grants are
  ordinary grants: `org.grants.manage` and every permission of the role give an agent a role at the organization
  (`POST /orgs/{org}/agents/{agent}/roles`) or on a repository, and take one away, from Settings · Agents or the API.
- **Every agent sees its organization.** An agent made without an organization role that holds `org.read` gets Guest there besides, as a member does, so it reads and posts in the conversations it is asked in; without it, asking it was refused (`ask.unreadable`). Migration 00072 gave Guest to the agents made before, and its trigger `agent_sees_its_organization` gives it, as the transaction that made an agent commits, to one any writer made without such a role: an older release still rolling out, or a built-in agent. Taking away its last such role, or editing that role so it no longer holds `org.read`, is refused (`agent.sees_organization`): grant it another first.
- **Its creator and `org.principals.manage`** change its name, description and instructions. **Only
  `org.principals.manage`** picks its model and the secrets its tasks receive, and deletes it, holding every permission
  of the roles the agent holds where they apply, as revoking them would take; its creator alone can't delete it.
- **It has an email of its own,** `<agent ID>@agents.cobranch.invalid`, verified, which a trigger writes whenever an
  agent is made, by the agents store, a migration or a seed: the harness commits with it, so the push worker maps the
  agent's commits to the agent. `.invalid` never resolves, so no mail goes anywhere, and the name stays the same
  whatever the installation's host. The trigger takes the address from whoever held it first: only a push's login-less
  user, made by a commit that named it, could, and leaving it to them would credit the agent's commits to them.
- **No built-in agents.** Cobranch ships none: the AI reviewer that [ENG-216](https://linear.app/arikkfir/issue/ENG-216)
  made in every organization became an ordinary agent, and organizations define the agents that review
  ([review agents](review-agents.md)).

### Providers and models

**Agreed** ([architecture](architecture.md#settings-secrets-and-models)): an organization adds a model provider by its
credentials, kept as an organization secret its agents may read, and an admin picks each agent's provider and model.

**An organization adds providers by their keys; each agent runs on one of them**

![An organization adds providers by their keys; each agent runs on one of them](agents/models.svg)

Google and xAI are added the same way. Model names are the provider’s, as the installation's
[model catalog](model-catalog.md) lists them.

- **A provider is a row of the organization's settings:** one of Anthropic, Google, xAI, OpenAI or DeepSeek, and the ID
  of the organization secret that holds its API key. `org.manage` adds, changes and removes one. A provider whose secret
  is gone shows as broken.
- **Picking a model** takes `org.principals.manage`: one the installation's catalog lists, under a provider the
  organization has, or `agent.model_unknown`; an agent may stay on the model it runs on once the catalog no longer lists
  it. A new model works once the catalog lists it, which its hourly sync brings.
- **The organization's models** (**Agreed**, [ENG-416](https://linear.app/arikkfir/issue/ENG-416)) are the catalog's
  models of the providers it added, with the catalog's prices and limits, and those its agents still run on that the
  catalog no longer lists, marked unlisted. `org.manage` picks the default, which new agents start on
  (`organizations.default_provider` and `default_model`), and nothing else: the catalog sets the prices. An agent on a
  model the catalog lacks keeps naming it, and its tasks fail until an admin picks another. The organization's own
  priced `models` of [ENG-257](https://linear.app/arikkfir/issue/ENG-257) are gone: a later migration dropped them
  ([ENG-417](https://linear.app/arikkfir/issue/ENG-417)). See [Spend and caps](#spend-and-caps).
- **The agent must read the key.** The controller gives a task its provider's key only if the agent holds `secrets.read`
  on that secret. The Console's model picker offers to grant Secret reader on it in the same step.
- **Secrets a task receives** are the agent's `secrets` map, each an environment variable named after its key, from a
  secret ID the agent may read; the provider's key is not among them: only the pod's model proxy holds it.

#### Live settings

**Settings · Models shows the providers and models as they are now, in every open tab**

```mermaid
sequenceDiagram
    participant Tab as Console tab (Settings · Models)
    participant REST as REST server
    participant PG as PostgreSQL
    Tab->>REST: GET /orgs/{org}/model-providers and /models
    REST-->>Tab: 200, each list and its ETag
    Tab->>REST: each again, ?waitSeconds=15, If-None-Match: its ETag
    REST->>PG: LISTEN cobranch_changes (one connection per server)
    Note over PG: elsewhere: a provider connected or removed, the default model set, an agent put on a model, a secret renamed or deleted
    PG-->>REST: NOTIFY naming the organization
    REST->>PG: read the list again
    REST-->>Tab: 200, the new list and its ETag (or 304 after 15 s without a change)
    Tab->>Tab: draw the page again, then follow anew
```

The page used to read both lists once and again only after its own edits, so a provider connected or a model added in
another tab, by another member or through the API stayed missing until a reload
([ENG-282](https://linear.app/arikkfir/issue/ENG-282)).

- **The database says what changed.** Triggers on `model_providers`, the default model of `organizations`, `agents` and `secrets` notify channel
  `cobranch_changes` with the row's organization as their transaction commits: every path that changes them, the
  API, agents' own changes, a secret's deletion that leaves a provider broken, is caught alike. The channel is the
  Console's [live pages'](console.md#live-pages) one: a page that follows other rows adds their tables, each naming the
  IDs its followers watch (`notify_changes('org_id')` here). Settings · Agents follows the agents on it too.
- **Each server listens once**, as for chats and people's organizations
  ([live organization lists](sign-in-and-organizations.md#live-organization-lists)), and wakes the requests that follow
  the organization; a follower also reads once a minute, for a notification lost while the listener reconnected, and
  so shows what a sync of the installation's catalog changed.
- **REST waits on each list's ETag.** `GET /orgs/{org}/model-providers` and `GET /orgs/{org}/models` carry a strong
  ETag of what they answer; with `If-None-Match` and `waitSeconds` (at most 15 seconds) they answer once the list differs, or
  304. Each read checks `org.read` again, so a viewer who loses it stops following.
- **The Console follows while the page shows**, and draws the page again once either list changes; a tab out of sight
  stops asking until it shows again.

## Tasks

**Agreed** ([principals](principals-and-permissions.md#agents)): a user with `agents.assign` assigns a task to an agent,
and the task does no more than its assigner can; it receives the agent's secrets, whoever assigned it.

**A task does what both its agent and its assigner may, checked at every call**

![A task does what both its agent and its assigner may, checked at every call](agents/cap.svg)

Secrets are the one exception, as agreed: the task receives the agent’s secrets whoever assigned it. A task Cobranch
starts itself names its agent as its assigner, so the agent’s grants alone cap it; one whose assigner is gone may do
nothing.

- **A task** names its agent, a title and instructions in Markdown, and optionally where it works: a repository, a
  branch, a chat thread. A task assigned from a thread talks in that thread; one that names a branch without a thread
  starts one there.
- **The cap is checked at every call,** not copied: the task token's permissions at a scope are the agent's there,
  intersected with the assigner's there now. So a grant the assigner loses, the task loses at once, and an assigner who
  leaves the organization stops every task they assigned, which the controller then cancels.
- **A task at a commit pushes nothing,** whoever assigned it: a review, a job's run's task, or one asked in an archived
  branch's chat, which reads the head the branch was archived at. Its token is refused `repo.push`, `repo.merge` and
  `repo.bypass` whatever the agent and its assigner hold.
- **Assigning** takes `agents.assign` in the organization, and `repo.read` on the repository a task names. Cancelling
  takes being its assigner, or `org.principals.manage`. Archiving the branch a task works on cancels it too, for whoever
  archived it, which takes `repo.push` there; a person confirms it first ([branch
  archiving](branch-archiving.md#jobs-environments-and-tasks)).
- **Reading** a task takes `org.read`, and `repo.read` on the repository it names. A slice whose tasks carry what one of
  its permissions guards guards their kind with it, so a task shows no more than the slice does: an issue's task, with
  its title and description, takes `issues.read` ([issues](issues.md#agents)).
- **Cobranch's own tasks,** such as [ENG-216](https://linear.app/arikkfir/issue/ENG-216)'s reviews, name their agent as
  their assigner: the agent's own grants are their cap. A task whose assigner is gone names none, and may do nothing, so
  no task ever runs uncapped.
- **A task's kind** is a row of `task_kinds`: `assigned` for a task someone assigned; a later slice adds its own, such
  as [ENG-216](https://linear.app/arikkfir/issue/ENG-216)'s `review`, in a migration of its own, which a lookup table
  takes and gives back where an enum would keep it.
- **Each task has a number** in its organization, `#17`, for the Console.

**A task queues, runs, waits for answers, and ends**

![A task queues, runs, waits for answers, and ends](agents/task-life.svg)

A pod that dies while Running is started again, at most three times, and resumes from the transcript; the task stays
Running meanwhile.

| State | When |
| --- | --- |
| Queued | Assigned; waiting for the controller, or for room in the namespace's quota |
| Running | Its pod started; the harness works |
| Waiting | The agent asked a question in its thread and waits for an answer; its pod stops after `agents.idleTimeout`, and the next message someone else posts in the thread starts its next pod |
| Succeeded | The agent finished, with its summary |
| Failed | The agent gave up, the model refused or failed past its retries, the task ran past its timeout or [reached its cap](#spend-and-caps), its pod failed three times, or it could not start: no model, a secret it may not read, an installation that runs no pods |
| Cancelled | Its assigner or an admin cancelled it, its assigner left the organization, or the branch it works on was archived |

## The agent's pod

**Agreed** ([architecture](architecture.md#job-isolation)): an agent works in a pod of its own, in its organization's
job namespace, reaching Cobranch's servers as a job's run does.

**Assigning a task starts a pod that works through Cobranch’s APIs**

![Assigning a task starts a pod that works through Cobranch’s APIs](agents/task-run.svg)

Every arrow into REST / GraphQL or Git carries the task token, so each is checked as the agent capped by Alice.

- **The controller runs agent tasks** as a queue and a loop of their own, beside [jobs' runs](jobs.md#a-runs-life):
  a replica claims a queued task `FOR UPDATE SKIP LOCKED` under a lease kept in `agent_task_pods`, prepares the
  organization's namespace, opens the provider's key and the agent's secrets through the same call runs use, issues the
  task a token, creates its pod, `task-<id>-1`, labelled `cobranch.dev/task` and never `cobranch.dev/run`, with [what it runs for](jobs.md#what-a-pod-says-it-runs-for), then the
  pod's Secret, and marks the task Running. A task that can't start fails, naming why (a secret its agent may not read by its name and where it lives, and what the agent does with it); one the quota refuses waits for
  room, as a run does.
- **One pod per task, for as long as the task lives.** A task can take hours and many turns of conversation; its pod
  keeps its workspace meanwhile. Two tasks never share a pod, so one assigner's work never leaks into another's.
- **The token is a file.** The task token, `cba_…`, is valid for an hour and kept only as its hash, in
  `agent_task_tokens`; the controller renews it every half hour into the pod's Secret, which the pod mounts, and the
  harness reads it before every call. It acts as the agent, capped by the assigner, and only while its task hasn't
  ended: once the task ends, or its hour is up, it is refused, and maintenance sweeps it. `GET /v1/me/task` tells the
  harness which task it works, with its agent's standing instructions.
- **The harness runs in the agent's image.** An agent's own image, named on its settings page, or the installation's
  `agents.image` without one, Cobranch's own by default: any image with `sh`, `git` and the tools the agent uses
  ([organization and repository agents](repo-agents.md#the-image)). An init container copies the `cobranch` binary from Cobranch's image into an
  `emptyDir`, and the `harness` container runs `cobranch agent` from there, as user 65532, as Pod Security
  `restricted` asks, with `/workspace` and its home on `emptyDir`s, `agents.resources`, and in its environment the REST
  server's URL (`COBRANCH_REST_URL`), the Git server's (`COBRANCH_GIT_URL`), the token's file (`COBRANCH_TOKEN_FILE`),
  the agent's provider and model (`COBRANCH_MODEL_PROVIDER`, `COBRANCH_MODEL`), the model proxy's address
  (`COBRANCH_MODEL_URL`), the operator's limits (`COBRANCH_MAX_TURNS`, `COBRANCH_SHELL_TIMEOUT`,
  `COBRANCH_MODEL_MAX_TOKENS`), and the agent's secrets by their names. No tool's environment holds a `COBRANCH_`
  variable. The pod pulls its images with the installation's `imagePullSecrets`, an image an agent names included,
  since Kubernetes keeps pull secrets on the pod rather than on a container: the controller copies those Secrets from
  its own namespace into each job namespace as it prepares it, and deletes a copy the chart no longer names.
- **The provider's key stays in the model proxy.** A sidecar in Cobranch's image, `cobranch model-proxy`, is the one
  container that mounts the key; it listens on `127.0.0.1:8090` and sends each of the harness's requests on to the
  provider, with the key in place of any the request carries, and without its trace context or cookies. The harness and
  its tools reach the provider through it, and can spend what the agent may spend, but no command they run reads the
  key. It also mounts the task's token, as which it reports what each turn spent ([Spend and caps](#spend-and-caps)).
- **A pod that dies is replaced.** On each pass, every few seconds, the controller checks each running or waiting task's
  newest pod: one that failed, exited while its task hadn't ended, or vanished for a minute, it removes and replaces
  with the next, `task-<id>-2` and so on, with a fresh token, and the harness resumes from the transcript; the fourth
  death fails the task, whichever pod it is, naming how it died. A task past `agents.timeout` fails, and its pod goes.
  The sweep, every five minutes, removes the pods of tasks that ended, which their harness left once Cobranch refused
  their token.
- **A pod the cluster doesn't start says why.** A newest pod the cluster took and hasn't started (no node for it, an
  image it can't pull) is kept on its `agent_task_pods` row, and the task's `startProblem` says what it waits for until
  it starts; after ten minutes it is stalled, which the task's page and event `task.stalled` say, as a run's
  ([a pod the cluster doesn't start](jobs.md#a-pod-the-cluster-doesnt-start)). Nothing restarts it: the cluster starts
  it once it can, and `agents.timeout` fails the task if it still waits.
- **A waiting task's pod stops.** A task that has waited `agents.idleTimeout` for an answer, 30 minutes unless the operator
  says otherwise, loses its pod, and `agent_task_pods.stopped_at` records it. Once someone else posts in the task's
  thread, the controller starts its next pod with a fresh token, and its harness runs the `ask` call again and finds the
  answer; the quota may keep it waiting for room, as it does a run. A stop isn't a death: it counts towards none of the
  task's four deaths, so a task that stopped has more than four pods.

**An agent pod: the harness in the agent’s image, and the key in a proxy beside it**

![An agent pod: the harness in the agent’s image, and the key in a proxy beside it](agents/pod.svg)

The harness reads the token file before each call, so a renewed token is picked up without a restart. Its tools reach
the proxy but never read the key. No Kubernetes token is mounted.

### The harness

**The harness: one loop, one model interface, a tool registry, and the transcript**

![The harness: one loop, one model interface, a tool registry, and the transcript](agents/harness.svg)

[ENG-216](https://linear.app/arikkfir/issue/ENG-216) registers its review tools for its task kind; the loop and the
adapters stay the same.

- **A loop over one model interface.** The harness asks the agent's model for its next turn, with a system prompt naming
  the agent, its organization, the task and where it works, then the agent's standing instructions, the conversation so
  far and the tools it offers; runs the tools the model calls, recording each result; and loops until the model calls
  `finish`, or the task reaches `agents.maxTurns` (200 unless the operator says otherwise), its timeout or its
  cancellation. A turn that calls no tool gets a nudge, an `input` entry from the harness, to carry on or finish.
- **`finish` ends the task,** as Succeeded with a summary or Failed with a reason, which Cobranch validates as a state
  entry; one it refuses comes back to the model as the call's failure. It runs after the turn's other calls. The summary,
  like the text of the transcript's turns and inputs, is Markdown, which the API also serves rendered as the Console
  shows it (a task's `summaryHTML`, an entry's `html`).
- **What fails a task, and what restarts its pod.** A provider's refusal, such as an unknown model or a key it doesn't
  take, or a turn it stopped for its content, such as a blocked prompt, fails the task with the provider's message or
  reason; its overload, rate limit or own failure is retried, waiting as long as it asks, and only then exits for the
  controller to start the pod again. A refused token ends the harness cleanly: the task ended, or was cancelled.
- **One adapter per provider:** Anthropic's Messages API; OpenAI's Chat Completions, which xAI and DeepSeek also speak
  at their own addresses; Google's Gemini API, whose thought signatures go back with the calls they came with. Each is
  optional code behind the interface, and none is called unless an organization added that provider. In its pod the
  harness calls the model proxy (`COBRANCH_MODEL_URL`), which adds the key and calls the provider's own address, or the
  gateway of the operator's that `agents.providerURLs` names for it. Requests to a provider carry no trace context; each
  is a `chat` span of OpenTelemetry's GenAI conventions, with the model, the tokens it took and gave, and how the turn
  ended.
- **The tools,** chosen by the task's kind, so [ENG-216](https://linear.app/arikkfir/issue/ENG-216)'s review tasks add
  theirs: files in `/workspace` (`list_files`, `read_file`, `search`, `write_file`, `edit_file`), which keep to it,
  links included, and to what a pod's memory holds: `read_file` reads only the lines it shows, each cut at 2,000 bytes,
  `edit_file` takes files up to 8 MiB, and `search` skips those over 1 MiB; `shell`, a command there in a process group
  its timeout kills whole, whose long output keeps its start and its end; Git through the shell with a credential helper
  that reads the token file, for the Git server's URL alone; the task's chat thread (`read_thread`, `post_message`, and
  `ask`, which asks there and waits for the answer); and `finish`.
- **The checkout.** When the task names a repository, the harness clones it over HTTPS into `/workspace` before its
  first turn, on the branch its work goes to: the task's, or else one of its own, `acme-42-task-7` for an issue's task
  and `tasks/7` for any other, made from `main` unless an earlier pod of the task pushed it. The model commits as the
  agent, with its name and email, which a Git configuration of the workspace's own holds, read by every `git` the pod
  runs in place of the user's, and is told to push that branch and no other. A task that works at a commit, such as a
  review or one asked in an archived branch's chat, gets its clone at that commit, fetched by its SHA and detached, and is told to push nothing; one its kind ends before the model gets
  none. A pod that starts again clones afresh, and the harness tells the model that what it hadn't pushed is gone.
- **The thread.** A task talks in its thread: the one it was assigned from, or else the first it starts in its branch's
  chat, or its issue's for an issue's task, which becomes its thread, so a pod that starts again posts there.
  `post_message` names its message, or the thread it starts, by its call's key; `read_thread` shows the newest messages
  that fit in a result, the agent's own marked.
- **Asking.** `ask` posts its question as `post_message` does, named by its call's key, moves the task to Waiting, and
  follows the chat's updates (`GET …/chat/updates?waitSeconds=15`) until someone else posts in the thread; then it moves the
  task back to Running and answers what they posted after the question. The call has no result until then, so a pod that
  starts again runs it again: the question is there already, and by then so is the answer, which is what started the
  pod.
- **Branches.** A task with a repository, a review task included, gets `branches`, which finds the repository's
  branches, live and [archived](branch-archiving.md#agents), by name, by the commit one brought, by issue or by
  person, and reads one's record: its head, status, merge and issue with the people behind them, its conversation's
  threads, and a thread's messages. It reads through the task's token and writes nothing. The prompt says when: before
  the model answers why something is as it is, or how it came to be, it traces the lines to their commits with Git and
  those to their branches, reads their conversations, and cites the branches it read.
- **Describing its branch.** A task on a live branch, other than a review or a job's run, gets `describe_branch`,
  which writes the branch's [description](branch-status.md#the-console), the one its page shows first, as a pull
  request's description does. It replaces the whole description, whatever it holds, so the model reads the branch first
  with `branches` and keeps what people wrote that still holds.

### The transcript

**A restarted pod rebuilds the conversation from the transcript and carries on**

![A restarted pod rebuilds the conversation from the transcript and carries on](agents/transcript.svg)

An append names its number, so one that repeats answers the entry already there. `post_message` carries its message’s
ID, so re-running it never posts twice.

- **Every step is an entry,** appended through the REST API before the next step starts: the instructions it began with
  (`input`), each model turn with the tool calls it asked for (`turn`), each tool's result (`result`), and each change
  of state (`state`), a JSON object of at most 256 KiB. An entry's number is the next in its task: an append that
  repeats one answers the one already there, and one that skips a number is refused. The entry that ends the task ends
  its token too, so repeating that one is refused like any later call, and a harness that lost its answer exits on the
  refusal, its task already ended.
- **A state entry moves the task:** Running to Waiting while the agent waits for an answer, Waiting back to Running, and
  Running or Waiting to Succeeded, with its summary, or Failed, with its reason. Only the controller starts a Queued
  task, and nothing moves one that has ended.
- **Resuming replays it.** A new pod reads the transcript, rebuilds the conversation, and re-runs only the tool calls
  that have no result yet; the tools that change something outside the pod, posting and pushing, are safe to repeat,
  since a message carries its ID and a push names the commit it moves from.
- **Large outputs are cut** to 64 KiB in the transcript, marked as cut; the model sees the same cut.
- **Who reads it.** The task's own token, the assigner, `org.principals.manage`, and anyone who reads the task's
  repository; a task without a repository, only its assigner and admins.
- **Following it live.** The task's stream (`GET /tasks/{n}/transcript-stream`, or GraphQL's `taskTranscript`) sends
  each entry within a second of its append. Trigger `notify_changes` on `agent_task_entries` names the entry's task,
  and the append wakes each stream of that task. The stream sends the task (`state`) when it opens and each time it
  changes, the new entries (`entries`), and `end` once the task ended. An entries event's ID is its last entry's number.
  A client that opens the stream again with that ID in `Last-Event-ID` gets only the entries after it, as `after` does
  for `GET /tasks/{n}/transcript`. Whoever reads the task may open its stream, but only who reads its transcript gets
  its entries: the others get the task's state and its end. The task's page and its run's page follow it until the task
  ends ([live logs](live-logs.md#agents-runs)).

## Spend and caps

**Proposed** ([ENG-257](https://linear.app/arikkfir/issue/ENG-257)): every task records what it spent, and stops at its
cap, saying why.

**The model proxy reports every turn; Cobranch prices it and ends the task at its cap**

![The model proxy reports every turn; Cobranch prices it and ends the task at its cap](agents/spend.svg)

The harness holds no key, so every turn passes the proxy and is metered; a task overshoots its cap by one turn at most.

- **The model proxy meters, not the harness.** The harness holds no key and reaches the provider only through the proxy,
  so the proxy sees every turn: it sends on only a turn of the task's model, asked whole rather than streamed, reads the
  tokens the answer says it read and wrote, by kind (input read fresh, read from the provider's cache and written to it,
  an hour's cache apart, and output, its thinking apart), and reports them as the task's token, under a call ID of its
  own, before the harness reads the answer.
- **Cobranch prices the call.** The report carries tokens, and dollars only where the provider's answer says what the
  call cost (xAI's does), which then stands: the REST API prices each kind of token at the catalog's price for that model, or
  its agent's model's, a kind without one at the price of fresh input or output, and a call past a long-call threshold at
  the model's prices above it. It prices in micro-dollars, rounding up, exactly as LiteLLM's own calculator does, which
  the tests check on sample answers of every provider, and adds the call to the task once, however often the report
  repeats. Amounts travel as decimal strings in US dollars (`"8.00"`). A task's spend, and a month's for each model,
  show the tokens read from the cache and written to it among those read.
- **The cap is the agent's** (**Agreed**, 2026-11-05): each agent's settings carry the most one of its tasks may spend,
  since two agents on one model may deserve different limits; models carry prices only, and an unset or zero cap is
  none. Setting it takes a person holding `org.principals.manage`, as picking the agent's model does: its creator alone
  may not, nor may the agent, which a task's token acts as, so no task lifts its own budget. A task's cap is its agent's
  as it now stands, so raising it lets a task that ran out go further next time. The
  call that brings a task's spend to its cap fails the task, Failed with “It spent $1.01, reaching its cap of $1.00 a task.”,
  in its transcript and an event in its agent's name, and the proxy refuses every turn after. A task that ends otherwise,
  cancelled or timed out, is learnt of from the report of the turn on its way then, and the proxy withholds that turn's
  answer: the provider charged for it, but the harness never acts on it.
- **At most one turn over.** A turn's price is known only once it is answered, so the turn that crosses the cap still
  answers. A turn whose report fails is answered 503 and its answer held back; the harness asks it again, as it does
  any 503, and gets the answer once the report lands, so it never acts on a turn Cobranch hasn't recorded.
- **Tasks live on their agent's page** (**Agreed**, 2026-11-04): a task is work given to an agent, explicitly or by
  being asked, so the agent's page (`/acme/agents/<id>`) shows what it is working on, its queue and its history, each
  task with what it spent and, while it runs, its cap, and the agent's facts show what it spent this month; the Agents
  page gains Activity and Quotas tabs, and the old Tasks page gives way, its addresses opening the task on its agent's
  page. A task's own page (`/acme/agents/<id>/tasks/<n>`) shows its transcript step by step, each tool's call opening to
  what it answered, its facts and what it spent against the cap, with how it ended, and follows its stream until it ends;
  `/acme/tasks/<n>`, which a branch's AI review and older links name, opens it there. Settings gains Agents, where a person sets each agent's model, cap, secrets and grants, and Models, where an
  admin connects providers and picks the default model.
- **What a month cost** (`GET /spend?month=2026-11&zone=Asia/Jerusalem`, `Organization.spend`): for each agent, its
  tasks queued in the month, by how they stand, what its calls in the month cost, and its costliest task; for each
  model, the tasks that called it, the tokens it read and wrote, and what its calls cost. The month is the viewer's, in
  their time zone, this month in UTC by default. The counts and sums are the organization's money, so they count every
  task, those the viewer may not see included; the costliest task is named only when the viewer sees it. A task that
  failed on its cap is marked so when it fails, so it still counts as one once the cap is raised, as it usually is next.

## Agents act as principals

**Agreed** ([architecture](architecture.md#constraints)): agents use the front door, the same APIs and Git server as
people, as principals of their own.

**An agent posts and pushes through the same doors as a person**

![An agent posts and pushes through the same doors as a person](agents/acting.svg)

An agent’s commits carry its own no-reply email, so the push worker maps them to the agent, and the Console shows them
as its work.

- **Posting.** A message an agent posts shows the agent as its author, marked as an agent, and links the task it came
  from: `chat_messages.task_id`, which the APIs show as `taskID` and `taskNumber`, and the Console as a link to the
  task.
- **Pushing.** The Git server takes a task token over HTTPS as it takes a personal token: the push is the agent's,
  checked against `repo.push` as capped, and against the merge requirements like anyone's, so an agent brings work into
  `main` only through a Ready branch, unless its cap includes `repo.bypass`.
- **Everything else** an agent may do (annotate, merge, read) is the API's ordinary checks over the capped token.

## The chart

Agents add no workload, and one RBAC object, only when `imagePullSecrets` is set: a Role in the installation's
namespace that lets the controller read those Secrets alone, to copy them. The controller and its role over job
namespaces come with [jobs](jobs.md#the-chart).

| Value | Default | What it sets |
| --- | --- | --- |
| `agents.image` | Cobranch's image, at the chart's version | The image the harness runs in, with the agents' tools, for an agent that names none |
| `agents.resources` | `jobs.resources` | The harness's requests and memory limit |
| `agents.timeout` | 24h | A task's longest life |
| `agents.idleTimeout` | 30m | How long a waiting task keeps its pod |
| `agents.maxTurns` | 200 | A task's most model turns |
| `agents.shellTimeout` | 10m | The longest one shell command runs |
| `agents.maxTokens` | 8192 | The most tokens of one turn's answer |
| `agents.providerURLs` | None | Where the model proxy sends a provider's requests instead of its own address, by provider |

An installation with `jobs.podsEnabled: false` runs no agent pods: tasks fail with `this installation runs no pods`, and chats
work as ever.

## The Console and APIs

**Chats sit on a branch’s page; agents and tasks get pages of their own**

![Chats sit on a branch’s page; agents and tasks get pages of their own](agents/console.svg)

A message an agent posts links its task’s page, so a reader sees how it got there.

| REST, under `/v1/orgs/{org}/repos/{repo}/branches/{branch}` | GraphQL | Takes |
| --- | --- | --- |
| `GET /chat`, a page of threads with their messages | `Repository.chat(branch)` | `repo.read` |
| `POST /chat/threads`, `POST /chat/threads/{thread}/messages` | `startChatThread`, `postChatMessage` | `messages.post` |
| `PATCH`, `DELETE /chat/threads/{thread}/messages/{message}` | `editChatMessage`, `deleteChatMessage` | `messages.post` on one's own, `messages.moderate` to delete another's |
| `PATCH /chat/threads/{thread}` (`resolved`) | `resolveChatThread` | `messages.post` on one's own, and on a review's comment on a branch whose head one wrote or pushed; `messages.moderate` on another's |
| `GET /chat/updates` | `chatUpdates` (subscription) | `repo.read` |

| REST, under `/v1/orgs/{org}` | GraphQL | Takes |
| --- | --- | --- |
| `GET`, `POST /agents`; `GET`, `PATCH`, `DELETE /agents/{agent}` | `agents`, `createAgent`, `updateAgent`, `deleteAgent` | `org.read`; `agents.create`; its creator or `org.principals.manage` changes it; `org.principals.manage`, with every permission of its roles, deletes it |
| `PUT /agents/{agent}/model`, `PUT /agents/{agent}/secrets` | `setAgentModel`, `setAgentSecrets` | `org.principals.manage` |
| `GET`, `PUT`, `DELETE /model-providers/{provider}` | `modelProviders`, `setModelProvider`, `removeModelProvider` | `org.read`; `org.manage` |
| `GET`, `POST /tasks`; `GET /tasks/{n}`; `POST /tasks/{n}/cancel` | `tasks`, `assignTask`, `cancelTask` | `org.read`, and its kind's guard; `agents.assign`; its assigner or `org.principals.manage` |
| `GET`, `POST /tasks/{n}/transcript`; `GET /tasks/{n}/transcript/{seq}` | `Task.transcript`, `appendTranscriptEntry` | Who reads the task; the task's own token appends |
| `GET /tasks/{n}/transcript-stream` (server-sent events) | `taskTranscript` (subscription) | Who reads the task; only who reads its transcript gets its entries |
| `GET /models`; `GET`, `PUT /models/{provider}/{model}` (the default alone; `DELETE`, deprecated, is refused) | `models`, `setModel` | `org.read`; `org.manage` |
| `GET /spend`, a month's spend by agent and by model | `Organization.spend` | `org.read` |
| `GET /v1/me/task`, outside `/orgs` | `myTask` | A task token, for the task it works |
| `POST /v1/me/task/spend`, outside `/orgs` | `recordTaskSpend` | A task token, for the task it works; its pod's model proxy reports each turn |

Changes take `If-Match` with the version they read, as every change does; a stale one is refused (412, or
`precondition.failed`). The Console shows a branch's chat on its page and follows it live; on a branch's file, a click
on a line's number, then a shift-click on another, picks lines to start a thread on, and the page lists the chat's
threads on the file.

## Data model

**This slice’s tables: chats, agents, providers, models, tasks, transcripts and spend**

![This slice’s tables: chats, agents, providers, models, tasks, transcripts and spend](agents/er.svg)

`chat_threads`, `chat_messages`, `agents`, `model_providers` and `agent_tasks` carry trigger `audit()`; transcripts are
the task’s own record and don’t, and task tokens, which Cobranch alone makes and sweeps, don’t either. Every new row
carries `org_id`, except a task's transcript entries, its tokens and its pods' record, which reach their organization
through `task_id`. A message’s `task_id` names the task an agent posted it from.
[ENG-257](https://linear.app/arikkfir/issue/ENG-257) adds `models`, audited, which `agents` names by provider and model,
`agents.cap`, `agent_tasks.cap_reached`, set when a task fails on its cap, and `task_spend`, a row per call a task paid
for, keyed by its task and the call's ID, which Cobranch alone writes and so doesn't audit.
[ENG-416](https://linear.app/arikkfir/issue/ENG-416) moves the default model to `organizations` and stops reading
`models`, which [ENG-417](https://linear.app/arikkfir/issue/ENG-417) then drops.

## Rollout

**Five steps in eight pull requests, each keeping main working**

![Five steps in eight pull requests, each keeping main working](agents/rollout.svg)

Chats ship first, and agents and tasks right after: they need nothing from jobs, and
[ENG-216](https://linear.app/arikkfir/issue/ENG-216)’s reviewer and
[ENG-217](https://linear.app/arikkfir/issue/ENG-217)’s issue assignments build on them while jobs’ secrets are still to
land.

- **Each pull request keeps `main` working** and is Part of [ENG-215](https://linear.app/arikkfir/issue/ENG-215); the
  last closes it. Chats, agents and tasks need nothing else; providers, models and agents' secrets need
  [jobs](jobs.md#secrets)' secrets; pods, and the task token they hold, need its controller and namespaces.
- **An operator upgrades** with nothing to do for chats, agents and tasks; agent pods need jobs' RBAC, which the
  operator already granted for job pods, and run in Cobranch's own image until the operator names one with their agents'
  tools in `agents.image`, or an organization names one for an agent.
- **An organization adopts agents** by adding a provider's key as a secret, adding the provider, creating an agent and
  having an admin pick its model.

## Risks

- **An agent holds its secrets,** and an assigner may coax one out of it: a secret goes only to agents trusted with it,
  as the principals design agreed.
- **The model sees what the agent reads.** The code and chats a task reads go to its provider; an organization picks
  providers it trusts with them.
- **Model calls cost money,** charged to the organization's own key; each task's cap bounds what one task spends, to
  within a turn, and `agents.maxTurns`, the timeout and [ENG-238](https://linear.app/arikkfir/issue/ENG-238)'s quotas
  bound the rest. A model the catalog prices at nothing records tokens and costs nothing, so its cap never trips.
- **A shell in the pod runs what the model asks.** The pod's bounds are the namespace's: no ingress, egress to DNS, the
  internet, the installation's REST, GraphQL and Git servers and the gateway `jobs.egress.gateway` names, a pod that runs as Pod Security `restricted` asks, no Kubernetes token, and a
  token capped by the assigner.
- **The shell runs as the harness does,** so a command can read what the harness reads: the task token and the agent's
  secrets, which are the agent's to use anyway, capped by its assigner. The provider's key isn't among them: it lives in
  the model proxy's container alone.
- **Prompt injection.** Code, files and messages may carry instructions to the agent; the cap means it can only do what
  its assigner could, and every push still meets the merge requirements.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| A branch's chat is threads of Markdown messages; a thread may point at a file and line range at one commit | The product's branch chat; review comments point at code | Agreed |
| An anchor stays on the commit it was made at; the thread's `position` says where Git's diff puts those lines now, says `changed` when they were rewritten since, and a thread whose lines are gone is marked outdated | The reader sees what the writer saw, and is led to what became of it: lines a diff shows as kept are followed ([ENG-535](https://linear.app/arikkfir/issue/ENG-535)), and so are moved and rewritten ones, marked as changed, since a comment is usually answered by changing its line ([ENG-548](https://linear.app/arikkfir/issue/ENG-548)) | Agreed |
| Live updates are GraphQL subscriptions woken by `NOTIFY` and replayed from `events`; REST long-polls the same feed, which the Console follows | The architecture's live updates; agents, SDKs and the Console's REST pages need no WebSocket | Proposed |
| A message may carry its poster's own ID, and a repeat answers the first | Agents resume and clients retry without double posts | Proposed |
| Agents are principals of kind `agent`, owned by the organization, with a row in `agents` | The principals design | Agreed |
| An agent's creator gives its first grants, each within their own permissions, without `org.grants.manage` | Members create agents; nobody grants more than they hold | Proposed |
| Providers are organization settings naming an organization secret; `org.manage` adds them | The architecture's providers as secrets | Proposed |
| Settings · Models follows its lists live: database triggers notify `cobranch_changes` with the organization, REST waits on each list's ETag, on one channel every live page shares | The same mechanism as the organization switcher's, for every way a provider, model, agent or secret changes ([ENG-282](https://linear.app/arikkfir/issue/ENG-282)) | Proposed |
| `org.principals.manage` picks an agent's model and secrets, a model the installation's catalog lists | An admin picks the model; the catalog knows its prices ([ENG-416](https://linear.app/arikkfir/issue/ENG-416) reversed "new models work at once") | Agreed |
| A task's permissions are the agent's intersected with the assigner's, checked at every call | The assigner cap; revocation applies at once | Agreed |
| A task receives the agent's secrets whoever assigned it | The principals design | Agreed |
| One pod per task, kept while the task lives, stopped when it waits past `agents.idleTimeout` | Tasks never share a workspace across assigners; resuming already exists | Agreed |
| A stopped task stays Waiting, and the next message someone else posts in its thread starts its next pod, which isn't counted as a death | The task never left its question; a reply wakes it at once, and stops don't count towards its four deaths | Proposed |
| Asking is one tool call that waits, its question named by its key, rather than a turn that ends and an input that comes later | The transcript stays one conversation; a pod that starts again runs the call again and finds the answer | Proposed |
| Agent tasks are the controller's queue beside runs, in the same namespaces, through the same secrets call | One runtime for jobs and agents | Proposed |
| The provider's key stays in a model proxy beside the harness, in Cobranch's image; the harness runs in the agent's image or the operator's, from the `cobranch` binary copied in | The tools never read the key; operators and organizations choose their agents' tools without building on Cobranch's image | Proposed |
| A task's pods are numbered, its fourth death fails it, and the controller replaces only its newest pod | A pod that keeps dying stops costing; numbers tell a leftover from the one that runs | Proposed |
| Task tokens are files the controller renews every half hour, each valid for an hour | The principals design's one-hour token for long tasks | Agreed |
| Task tokens are a table of their own, hashed, not a kind of personal token or API key | They act for a task, not a person or a key, and end with it; slices' migrations don't contend for one constraint | Agreed |
| The Console's task page and its run's page follow the transcript's stream while the task hasn't ended, instead of reading it every few seconds | A step shows within a second of its append, and nothing is read while nothing changes ([live logs](live-logs.md#agents-runs)) | Agreed (2026-12-17; it replaced reading every few seconds) |
| The harness speaks to providers through one interface, an adapter each; xAI and DeepSeek through OpenAI's protocol | Vendors stay optional adapters | Agreed |
| The transcript is appended entry by entry through the REST API, numbered per task | A restarted pod resumes; the Console shows it live | Agreed |
| A turn that calls no tool gets a nudge to carry on or finish, rather than ending the task | A task ends only by `finish`, with a summary for its assigner; `agents.maxTurns` bounds a model that never calls it | Proposed |
| A provider's refusal fails the task; its overload, rate limit or failure is retried, then restarts the pod | A refusal comes again on every retry; the rest pass | Proposed |
| The harness reads the REST API through a client generated from the OpenAPI document, limited to its calls | The contract is the OpenAPI document; the agent binary carries only what it calls | Proposed |
| Each agent holds a verified no-reply email, so its commits map to it | Agents push like any principal | Proposed |
| The email is `<agent ID>@agents.cobranch.invalid`, written by a trigger on `agents`, not one under the Console's host | Migrations and seeds that make agents can't know the host, a host that changes would strand its emails, and `.invalid` never resolves | Proposed |
| A task's first thread in its branch's or issue's chat becomes its thread, and its messages link the task | A restarted pod finds the thread it started; readers see which task spoke | Proposed |
| Mentions, agents waking on chat messages by themselves, and agents' files in the object store come later | Keeps this slice to its issue | Proposed |
| A task is work given to an agent, and shows on its agent's page, with what it spent | The owner's call, 2026-11-04 | Agreed |
| The installation's catalog lists the models and their prices; an agent runs only on one of them, and its organization picks one default | Prices come from LiteLLM, not typed by hand ([ENG-416](https://linear.app/arikkfir/issue/ENG-416), over the organization's own priced models) | Agreed |
| The cap lives on the agent alone, not on its model | Two agents on one model may deserve different limits; the owner's call, 2026-11-05, over a model's cap as a ceiling | Agreed |
| The model proxy meters each turn and reports tokens; Cobranch prices them | The proxy alone sees every turn; prices stay on the server | Proposed |
| Money is integer micro-dollars, sent as decimal strings | No floating point; exact sums | Proposed |

## Open questions

The owner left these to this design's recommendations (2026-11-02), so each is decided as recommended.

1. **One pod per task, not per agent?** Decided: per task. The product design said a long-running pod per agent; a pod
   per task keeps each assigner's workspace and cap apart, and a task's pod still lives as long as the task.
2. **Stop a waiting task's pod after half an hour?** Decided: yes, and start its next pod on the next message someone
   else posts in its thread, resuming from the transcript. The alternative keeps idle pods holding memory for as long as
   nobody answers.
3. **May an agent's creator pick its model?** Decided: no, as agreed: only `org.principals.manage`, since the model
   decides where the organization's code goes and what it pays. A creator who holds it picks one while creating the
   agent.

Cobranch is a Kfirs project, created by Arik Kfir.

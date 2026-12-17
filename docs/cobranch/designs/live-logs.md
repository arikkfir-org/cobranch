# Cobranch live logs

> **Snapshot.** This design lives in its [live logs page](https://claude.ai/artifact/TCQCKi3ma6wZfwB6Tv3FXq), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-17, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-17 · Replaces the 5-second reads of [run logs](jobs.md#pods-and-scripts) and [delivery
logs](delivery.md#the-console-and-apis) · Served by the REST and GraphQL servers; no new workload · Three slices:
[ENG-450](https://linear.app/arikkfir/issue/ENG-450), [ENG-451](https://linear.app/arikkfir/issue/ENG-451),
[ENG-452](https://linear.app/arikkfir/issue/ENG-452)

A page that shows a running job subscribes to its log when it opens and unsubscribes when the viewer leaves. While the
page is subscribed, the server follows the pod’s log in Kubernetes and sends each line as soon as it is written. When
the page unsubscribes, the server stops following.

## Scope

A running job's page is not live today. The run page and the delivery page read everything again every 5 seconds. The
REST server then reads each container's whole log from Kubernetes, from its first line. So a log moves in 5-second
jumps, and every viewer costs the cluster a full read of every log every 5 seconds. The owner asked on 2026-12-17 for a
real live log: the page subscribes when it opens, the server follows the pod's log while the page is subscribed, and
both stop when the viewer leaves.

**Today the page asks again every 5 seconds; with a stream, each line arrives once, as it is written**

![Today the page asks again every 5 seconds; with a stream, each line arrives once, as it is written](live-logs/today.svg)

A line shows within a fraction of a second, instead of up to 5 seconds later and with the whole log drawn again.

- **In scope:** the logs of pod and script runs on the run page, the logs of a delivery's roots on the delivery page,
  and the transcripts of agent runs on the run page and the task page. A REST stream for each, the same as a GraphQL
  subscription, and the server's side: follow the pod while subscribed, stop when unsubscribed.
- **Out of scope:** the logs of runs that ended. They come from the archive, as today. The MCP server's tools also stay
  as they are: a tool answers once.

## The stream

A page opens one stream for the run or the delivery it shows. The stream carries everything the page needs while the job
runs: its state, its steps and the lines of all of its logs. So switching to another step of a run needs no new stream.

**Subscribing: the server starts following the pod when the page opens the stream**

![Subscribing: the server starts following the pod when the page opens the stream](live-logs/subscribe.svg)

Following a log needs only the read access the REST server already has. Watching the pod needs list and watch on pods in
job namespaces.

- **One request.** `GET /v1/orgs/{org}/repos/{repo}/runs/{number}/log-stream` answers `text/event-stream` (server-sent
  events). It stays open until the run ends, the client closes it, or an hour passes.
- **The same rules as the logs.** Whoever may read a run's logs today may open its stream, visitors of a public
  repository included. The values the run masks are hidden in the same way.
- **A run that hasn't started yet** can be streamed too. The stream sends its state when it starts, then its lines.
- **A run that has ended** answers its state and `end` at once. The page reads its archived logs, as today.
- **Whole lines only.** The server sends a line once its newline arrives, or when its container ends. A masked value is
  never split across two sends, so it can never slip out in halves.
- **Batched.** Lines that arrive within 100 ms go out as one event per log. A burst of output costs a few events, not
  thousands.
- **Times.** A run's lines carry the time Kubernetes logged them, as the run's logs do today. A delivery's lines carry
  none, as today.
- **Size.** A log stops at `jobs.logs.maxBytes` (10 MiB by default), as today.

## Events

| Event | Holds | Sent |
| --- | --- | --- |
| `state` | The run or the delivery, as its `GET` answers it | When the stream opens, and each time it changes |
| `steps` | A run's steps, as `…/steps` answers them | When the stream opens, and each time a container starts or ends |
| `roots` | A delivery's roots, as `…/roots` answers them | When the stream opens, and each time a root's state changes |
| `lines` | One log's new lines: its container (and root), the number of its first line, the lines' text and times | As lines are written, at most every 100 ms per log |
| `end` | The final state | Once the run or the delivery has ended. The server then closes the stream |

Every `lines` event has an `id` that counts the lines sent so far of each log, such as `main:120,cobranch-checkout:14`.
A client sends it back as `Last-Event-ID` to carry on where it stopped. The server also sends a comment every 15 seconds
while nothing else is sent, so that no proxy closes a quiet stream.

## Leaving and coming back

Closing the stream is unsubscribing. The server ties everything it opened for the stream to the request. When the
request ends, all of it stops: each log read, the pod watch, and the listen for the run's changes.

**Unsubscribing: closing the stream stops every read the server holds for it**

![Unsubscribing: closing the stream stops every read the server holds for it](live-logs/unsubscribe.svg)

Leaving the page ends the stream for good. A hidden tab ends it until the tab shows again.

| What happens | The stream | Comes back |
| --- | --- | --- |
| The viewer goes to another page | Closed | No |
| The viewer closes the browser tab | Closed (the connection drops) | No |
| The viewer switches to another browser tab, or hides the window | Closed | When the tab shows again, from its last line |
| The network drops | Closed | After 1 second, then longer each time, up to a minute, from its last line |
| The REST server stops, as in a rollout | The server ends every stream at once | At once, on another replica, from its last line |
| An hour passes | The server ends it | At once, from its last line. The viewer's sign-in is checked again |

**Carrying on from the last line.** Kubernetes cannot read a log from the middle. So on a reconnect, the server reads
each log again from its start and skips the lines the client already has. A log only grows, so counting lines is exact.
This reread happens only on a reconnect, never while a stream is live.

## In the Console

**A stream in the Console: open, live, paused while hidden, retried when it drops, ended with the run**

![A stream in the Console: open, live, paused while hidden, retried when it drops, ended with the run](live-logs/lifecycle.svg)

The page shows no new state: the log card and its Live badge stay as they are, and lines simply arrive.

- **One stream per page,** opened when the page shows an active run or delivery, and closed through the page's existing
  stop signal (`follows(stop, "own")`), which every page change triggers. The 5-second reads go away.
- **Lines are added in place.** New lines are added to the end of their log. The page does not draw the log again, so
  the viewer's selection and place stay put.
- **It follows the end.** A viewer who is at the bottom of the page stays at the bottom as lines arrive. A viewer who
  scrolled up stays where they are.
- **Colours carry over.** The Console keeps each log's colour state from one event to the next, so a colour that one
  line sets carries to the next, as it does today.
- **Read with `fetch`, not `EventSource`.** `fetch` sends the preview header, stops with the page's abort signal, and
  lets the page send its own `Last-Event-ID`. The format on the wire is standard, so `EventSource` and `curl -N` read it
  too.
- **No new screen.** The log card and its Live badge stay as they are in Figma. Lines simply arrive sooner.

## Deliveries

A delivery runs its roots as a graph, so several roots can run at once. Its stream follows the pod of each root while
that root runs or applies. It learns that a root started or ended from PostgreSQL, through the same `cobranch_changes`
notifications that the Console's live lists use.

**A delivery’s stream follows each root’s pod while it runs, several at once**

![A delivery’s stream follows each root’s pod while it runs, several at once](live-logs/delivery.svg)

A visitor’s delivery stream carries the delivery’s state alone, as a visitor reads no roots and no logs today.

- **`GET /v1/orgs/{org}/repos/{repo}/deliveries/{number}/log-stream`**, with `roots` events in place of `steps`. Each
  `lines` event names its root and its container. Its `id` names each log by root and container, such as
  `network/terraform:120`.
- **An ended root sends what was kept.** A root's pod is deleted once the root ends. So once a root has ended, the
  stream sends the lines the controller kept of each of its logs, after the lines the client already has. For a log the
  stream followed, these are the lines its follow did not send, as when the follow ended early. A root that ended before
  the page opened shows its logs this way. The controller keeps a root's logs before it records that the root ended. So
  a stream that sees a root ended always finds its logs kept.
- **`delivery_roots` notifies.** A migration adds the `notify_changes` trigger to `delivery_roots`, naming its
  organization and repository. Today only `deliveries` notifies.
- **Visitors** get `state` and `end` alone, since a visitor reads no roots and no logs today.

## Agents' runs

An agent's run has no log to follow. Its page shows the task's transcript, which the task runner records in PostgreSQL.
The task's stream sends the task (`state`) when it opens and each time it changes. It sends each transcript entry as it
is recorded (`entries`), and `end` once the task ended. An `entries` event's `id` is the number of its last entry. A
migration adds the `notify_changes` trigger to `agent_task_entries`, which doesn't notify today, so a new entry wakes
the stream. The run page of an agent run and the task page both use it, and their 5-second reads go away.

- **Who gets what.** Whoever reads the task may open its stream. Only who reads its transcript gets its entries. The
  others get `state` and `end` alone, as a delivery's visitors do.
- **Steps are added in place.** The page adds each new step to the end of the transcript. It draws a step again only
  when the step changes, as a tool's call once it answers.
- **Before and after the task.** An agent's run starts its task as it starts, and ends a moment after its task ends.
  Before the task starts and once it ended, the run page follows the run's own stream. For an agent's run, that stream
  sends only `state` and `end`, since the run has no pod.

## APIs

| Operation | What it does |
| --- | --- |
| `GET …/runs/{number}/log-stream` | A run's stream (server-sent events). `Last-Event-ID` carries on from the lines the client has |
| `GET …/deliveries/{number}/log-stream` | A delivery's stream |
| `GET /v1/orgs/{org}/tasks/{number}/transcript-stream` | A task's transcript as it is recorded. `Last-Event-ID` is the last entry's number, as `after` is for `…/transcript` |
| GraphQL `subscription { runLog(…) }`, `deliveryLog(…)`, `taskTranscript(…)` | The same events, over the GraphQL server's WebSocket. Unsubscribing (`complete`) ends it, as closing the REST stream does |
| MCP tools | No change: a tool answers once. `read_run_log` and `read_delivery_log` read by line range as today |

```sh
curl -N -H "Authorization: Bearer $COBRANCH_TOKEN" \
  https://api.cobranch.example.com/v1/orgs/acme/repos/api/runs/42/log-stream
```

Both servers build on one service method per kind, such as `code.FollowRunLog`. It answers a channel of events, and it
stops everything it opened when its context ends. The REST handler writes the channel as server-sent events and the
GraphQL resolver as a subscription, so both behave the same.

## On the server

- **Following a log.** The job cluster adapter (`jobcluster`) gains `FollowLog`. It reads one container's log with
  `follow=true`, so Kubernetes sends the log so far and then each new line, until the container ends or the context
  ends. Reading a log needs `get` on `pods/log`, which the servers already have.
- **Watching the pod.** It also gains `WatchPod`, which watches the one pod and answers its steps each time a container
  starts or ends. The server uses it to start following each container in turn, and to send `steps`. The servers'
  ClusterRole `<installation>-jobs-logs` gains `list` and `watch` on pods. It already has `get` on pods, their logs and
  their Secrets.
- **Masking.** The values to hide are read from the run's Secret once. The stream reads them when it starts to follow
  the first container, since the Secret exists only once the pod does. They apply to each whole line.
- **Limits.** A caller may hold 10 streams at once (a session or an API key, or an address for a visitor). The 11th is
  refused with 429 `log_stream.limit`, and the Console retries it later. This bounds what anyone can ask of the
  Kubernetes API.
- **Through proxies.** The server flushes after each event and sends `Cache-Control: no-store` and
  `X-Accel-Buffering: no`, so no proxy holds lines back. Over HTTP/2, which the hub's gateway serves, a browser's
  streams share one connection.
- **Shutting down.** A server that stops ends its streams at once, instead of waiting for them to finish, which they
  never would. Clients reconnect to another replica from their last line.

## Load

| | Today, per viewer of a running run | With a stream |
| --- | --- | --- |
| Requests from the page | 3 every 5 seconds | 1, held open |
| Reads of the Kubernetes API | The pod, its Secret and every container's whole log, every 5 seconds | One pod watch and one Secret read per stream, and one open log read per running container |
| Log bytes read | Up to 10 MiB per container, every 5 seconds | Each byte once |
| Time until a line shows | Up to 5 seconds | Under a second |

## Rollout

**Three slices, each live on its own**

![Three slices, each live on its own](live-logs/rollout.svg)

Each slice removes its page’s 5-second reads. Nothing changes for pages that are not streamed yet.

1. **Runs** ([ENG-450](https://linear.app/arikkfir/issue/ENG-450)): `FollowLog` and `WatchPod`, the ClusterRole's `list`
   and `watch`, `code.FollowRunLog`, the REST stream, the GraphQL subscription, and the run page for pod and script
   runs.
2. **Deliveries** ([ENG-451](https://linear.app/arikkfir/issue/ENG-451)): the `delivery_roots` trigger,
   `code.FollowDeliveryLog`, the REST stream, the GraphQL subscription, and the delivery page.
3. **Agents' runs** ([ENG-452](https://linear.app/arikkfir/issue/ENG-452)): the `agent_task_entries` trigger, the
   transcript stream, the GraphQL subscription, the run page of an agent run and the task page.

They run as one Linear project,
[P-ENG-23](https://linear.app/arikkfir/project/logs-show-live-as-jobs-write-them-ba640bbb643d), an issue per slice. Each
slice updates the jobs and delivery designs and the Console's "Live pages" in the same pull request.

## Risks

- **Many viewers of one run** each hold their own log read. Viewers per run are few, and the per-caller limit caps a
  flood. If it is ever needed, one read per replica can be shared by its viewers, with no change to the API.
- **A proxy that buffers** would hold lines back until it flushes. The headers above stop the common ones. An
  installation that puts its own proxy in front must not buffer `text/event-stream`.
- **A container that writes a very long line without a newline** shows it only when the line ends or the container ends.
  This keeps masked values whole.
- **A reconnect rereads each log** from its start to skip the lines the client has. It happens only on a reconnect, and
  only up to `jobs.logs.maxBytes` per log.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| Server-sent events on REST | The stream goes one way. It is plain HTTP through any proxy, can carry on with `Last-Event-ID`, and `curl` reads it | Agreed 2026-12-17 |
| The same events as a GraphQL subscription | Run and delivery logs are in both APIs today. The GraphQL server already serves subscriptions over WebSocket | Agreed 2026-12-17 |
| One stream per page, carrying all of its logs | The page is what the viewer looks at. It keeps connections few, and switching a run's step needs no new stream | Agreed 2026-12-17 |
| Close the stream while the tab is hidden | The owner asked to unsubscribe on leaving the tab. The server holds nothing for a tab nobody looks at | Agreed 2026-12-17 |
| One log read per viewer, not shared | Kubernetes already holds the log, and viewers per run are few. A shared read can come later without changing the API | Agreed 2026-12-17 |
| Carry on by counting lines | Kubernetes can't read a log from an offset. A log only grows, so a count is exact, and a delivery's lines have no times to go by | Agreed 2026-12-17 |
| The Console reads with `fetch` | It sends the preview header and its own `Last-Event-ID`, and stops with the page's abort signal | Agreed 2026-12-17 |

**Rejected options**

| Option | Why not |
| --- | --- |
| Long polling by line number (`waitSeconds` and a `fromLine`) | Kubernetes reads a log from its start every time. Each wait would reread the whole log, as today |
| WebSocket on REST | Nothing goes from the page to the server once the stream is open. GraphQL already offers WebSocket for clients that want it |
| The controller follows every pod and publishes the lines | Every line would pass through PostgreSQL or a new broker, and Cobranch has no broker ([architecture](architecture.md#why-no-broker)). Logs nobody watches would be read for nothing |

Cobranch is a Kfirs project, created by Arik Kfir.

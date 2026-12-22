# Cobranch in Claude Code

> **Snapshot.** This design lives in its [Claude Code page](https://claude.ai/artifact/A7DYNJfqo9x3JbLVKD52x9), linked
> with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-19, and synced again
> once Cobranch's shape settles.

**Status**: Agreed 2026-12-16 · [ENG-231](https://linear.app/arikkfir/issue/ENG-231) · Builds on [the MCP
server](mcp-server.md) · One plugin: the connection, skills and a mod · Updates itself from Cobranch’s repository ·
Events over MCP, by polling · Live events and turns in local sessions · Four slices, in Linear project “Integration with
external agents”

One Claude Code plugin connects a person to their Cobranch installation, teaches Claude how work goes there, and shows
the branches a session works on. In a session on the person’s computer it follows their events and gives Claude a turn
when one needs it. It is published from Cobranch’s own repository and updates by itself, and the MCP server learns to
say what happened so a session need not ask.

## Scope

[The MCP server](mcp-server.md) gives Claude Cobranch's tools. This page designs what sits on Claude Code's side of it:
one plugin, named `cobranch`, that brings the connection, the know-how and a view of the work, and events that tell a
session what happened.

**One plugin from Cobranch’s repository; everything it does goes through the installation’s MCP server**

![One plugin from Cobranch’s repository; everything it does goes through the installation’s MCP server](claude-code/parts.svg)

Claude Code installs and updates the plugin from the repository. The plugin holds no key; its connection is
cobranch.app’s unless a person adds their own. The mod has no path to Cobranch but the connection the person signed in
to.

- **One plugin, three parts.** The connection to an installation's MCP server, skills that teach Claude how work goes in
  Cobranch, and a mod that shows the session's branches and what waits for you, follows their events, and gives Claude a
  turn when an event needs it.
- **Published from Cobranch's own public repository,** which is also a plugin marketplace. One source serves a terminal,
  the desktop app, VS Code and a claude.ai account, and so sessions in the cloud ([Installing](#installing)).
- **It updates by itself** once a person or their organization turns updates on for that marketplace
  ([Updates](#updates)).
- **No second credential.** The mod reads Cobranch through the session's own connection, as the person who signed in.
- **Events over MCP,** so a session hears that a run ended or a review arrived ([Events](#events)).
- **Claude Code only.** Other clients keep the MCP server's tools and webhooks; nothing here is built for them.

## Installing

| Where Claude Code runs | How the plugin gets there | The connection |
| --- | --- | --- |
| A terminal, the desktop app, VS Code | `/plugin marketplace add <cobranch's repository>`, then `/plugin install cobranch@cobranch` | The plugin's connection to `https://cobranch.app/mcp`, signed in with OAuth; another installation's server added by hand, the plugin's turned off |
| `claude -p`, in a script | The same install, or the organization's managed settings | The same, or an API key in a header |
| Sessions in the cloud, project threads, scheduled tasks | Added once to the claude.ai account: **Customize > Plugins > Add marketplace** | The plugin's connector, connected from its page on the account, or the account's own Cobranch connector |
| A whole organization | Its managed settings name the marketplace and enable the plugin | As above, per person |

- **The marketplace is the repository.** `.claude-plugin/marketplace.json` at its root lists one plugin, whose files are
  in `claude/plugin/`. claude.ai adds a marketplace only from a Git repository on GitHub, GitLab or Bitbucket, never
  from a URL an installation serves, which is why the plugin isn't served by the installation.
- **The connection is cobranch.app's.** The plugin's server entry is the literal address `https://cobranch.app/mcp`, the
  owner's choice of default and the one place the product names an installation. Claude's chat, Cowork and the desktop
  app read only that address: they ignore a plugin's settings, and put a setting's raw variable into the connector
  dialog's Server URL. On another installation, a person adds its server as their own connector, or with
  `claude mcp add`, and turns the plugin's off; the skills work with either.
- **Signing in is OAuth's flow as it is today.** Claude Code finds the Auth server from the MCP server's answer and
  opens the consent page; the plugin holds no key.
- **A connector already at that address** makes Claude refuse the plugin's as a duplicate: the guide says to remove it
  first, or cancel and keep it, which the skills use the same way. A person who has both on a computer sees the tools
  twice; the guide tells them to keep the plugin's.

## Updates

**A merge to Cobranch’s repository reaches every Claude Code that turned updates on**

![A merge to Cobranch’s repository reaches every Claude Code that turned updates on](claude-code/update.svg)

Nobody publishes a package: the repository is the marketplace, and the commit is the version.

- **A change to the plugin is a change to the repository,** reviewed and merged like code. The plugin's version is left
  out of its manifest, so its version is the repository's commit: Claude Code fetches it again whenever the repository
  moved.
- **Updates are off until someone turns them on** for a marketplace that isn't Anthropic's: each person in `/plugin`, or
  an organization in its managed settings. A marketplace added from claude.ai syncs when the person turns on **Sync
  automatically** there. The guide says so in its first step.
- **It follows the product, not an installation.** An installation that runs an older Cobranch gets skills written for a
  newer one. The API only grows within `/v1`, so a newer skill names tools an older server may lack; each skill says
  which Cobranch version it needs and tells Claude to check `get_version` first.
- **Rejected: skills served by the MCP server.** They would always match the installation, but Claude Code doesn't load
  them in `claude -p`, scheduled tasks or project threads, and Team and Enterprise organizations must turn them on.

## Skills

A skill is a page of instructions Claude reads when a task matches it. These are the know-how a person learns in their
first week on Cobranch.

| Skill | When Claude reads it | What it teaches |
| --- | --- | --- |
| `working-in-cobranch` | Any task in a repository whose remote is a Cobranch installation | The model: organizations, repositories, branches that merge into main, no pull requests. Git for Git: ask for a Git credential, clone, commit, push. Tools for everything else |
| `ship-a-branch` | Pushing work and getting it merged | Name and describe the branch, follow its runs, read failed logs by line range, request a review, answer and resolve threads, add the branch to the merge queue with auto-merge |
| `review-a-branch` | Asked to review someone's branch | Read the diff and its conversation, leave line comments, submit a review with its verdict |
| `work-an-issue` | Starting from an issue | Read the issue and its thread, link the branch to it, report back on it |
| `follow-a-delivery` | After a merge, or when an environment is wrong | Environments, deliveries and their roots, logs, redeliver, pause and resume |

- **Skills name tools, and a test holds them to it.** Every tool a skill names must be a tool the MCP server offers; the
  test reads the skills and the tool list from the same repository, so renaming a tool fails the build until the skill
  follows.
- **They say what to do, not what an installation is.** No organization, repository or address appears in one.
- **A repository's own rules still win.** `working-in-cobranch` tells Claude to read the repository's `CLAUDE.md` after
  cloning, because a thread without a GitHub repository starts before the clone.

## The mod

A mod is code that runs inside Claude Code and draws in it. Cobranch's shows the state of the work without anyone
asking, and tells Claude when something happens that needs it. **It works only in sessions on the person's own computer:
the Mac app's Code tab and a terminal, not cloud sessions or project threads.** The live part was tried first as an
experiment, [Cobranch, live in a local Claude Code session](https://claude.ai/artifact/Vk1Lg83DWGNisxvnCg7EL9), and
folded in by [ENG-475](https://linear.app/arikkfir/issue/ENG-475).

```text
 website · fix-footer · runs 3/4 ✗ lint · changes requested · 2 threads · not delivered
```

- **A band above the prompt,** one line, when the session's directory is a clone of a repository on the configured
  installation: the branch, its runs, its review, open threads and its delivery. Elsewhere the band draws nothing. The
  mod knows a clone, and where the Console is, from the installation's own addresses, which `get_installation` answers.
- **The session's branches:** the branch the session's folder checks out, and each branch Claude pushes from it. The mod
  looks at the folder's branch after each of Claude's git commands, at the end of each turn, after each read of events
  and every 15 seconds, so a new branch or upstream shows within seconds. The Mac app's sessions were seen not to run
  the 15-second clock, and a clock the host stopped starts again at the next turn.
- **The session's tags:** each tag Claude pushes from the folder, which a push's event moved to the object the folder's
  own tag of that name is at. A tag has no branch, so the mod gives a turn for the deliveries an environment of tags
  makes of it ([delivery](delivery.md#tags)), under `tag <name>`, and for nothing else.
- **A pane, opened with `/cobranch`,** with three tabs: **Branches** (a card for each of the session's branches, each
  run and thread a row, and the last event), **Attention** (branches that wait for you, from
  `list_branches_needing_attention`) and **Issues** (open issues assigned to you). Each row links to its page in the
  Console. Its footer counts the last hour's reads, events and turns, and holds a switch that turns the turns off.
- **It follows events with one held read per repository.** The read waits up to 15 seconds for the next event, and the
  next read starts as soon as it answers, so an event reaches the session in about a second. An event makes the mod read
  only what it touched, each read with its last `etag`. Every 5 minutes it reads the session's branches in full, for
  anything an event missed. An idle hour costs under 300 small reads.
- **It gives Claude a turn** for someone else's push, a failed run, a review, a message in the branch's chat, the
  branch joining the [merge queue](merge-queue.md#apis) or leaving it short of a merge, a merge,
  and a delivery that failed or that succeeded in delivering a commit. The branch leaves the queue short of a merge
  when it no longer stands Ready with auto-merge still on, or when its auto-merge goes off because the queue ejected
  it, its merge was refused or its holder may no longer merge; an auto-merge someone turned on, off or took over gives
  no turn. A delivery is one of the session's when it
  delivered one of its branches, or `main` with the merge of one: its event names the branches whose merges it carries
  ([Events](mcp-server.md#events)), so the session that merged a branch is told when its change is live, and where,
  without polling. One that delivered a tag the session pushed is the session's too. A delivery that was cancelled, and a dry run or a teardown that succeeded, give no turn; a failed one does, named as
  what it was. A run, a delivery, a delivery's root or an agent's task on the branch that Cobranch can't start gives one turn when it has failed for
  ten minutes (`run.stalled`, `delivery.stalled`, `task.stalled`): it says what waits and why, that Cobranch keeps trying, and that
  nothing in the branch is at fault, so Claude tells its person instead of changing the branch; its start after that
  gives none ([a start that fails](jobs.md#a-start-that-fails)). An installation older than these kinds refuses
  them, and the mod then follows the rest, leaving out `task.stalled`, the newest, first. Events within 3 seconds, or while Claude works, come in one turn. An approval says to merge
  only a branch the person asked Claude to ship. Claude's own pushes, messages and reviews, its review's comments
  included, give no turn, nor do those of the other sessions on the same computer.
- **It reads, and acts only by starting turns.** The mod calls read tools only, through the session's connection
  (`$.mcp`), so it sees what the person may see and needs no credential. A test lists the tools it may call. It approves
  no tool call, rewrites no prompt and makes no network request of its own. Claude does the rest with its tools, under
  the person's permission mode.
- **It recovers by itself.** A read that fails, or doesn't answer within 30 seconds, is tried again after 1, 2, 4
  seconds and so on, up to 15, from the same cursor. A cursor older than a day reads everything again and gives Claude
  one turn that says where each branch stands. The Mac app pauses a session after an idle hour; the mod reads on from
  its cursor when the session opens again.
- **Where it works:** a terminal and the Mac app's Code tab. It starts when the session first draws, which in the Mac
  app is when the app attaches. In `claude -p` nothing starts, and `/cobranch` reads once. In a cloud session it follows
  no events and starts no turns, and the skills and tools work as before.
- **What it may do is listed before install:** `claude plugin validate` prints a mod's events and calls, and the
  repository's checks fail if that list grows beyond `mcp.connect` and `mcp.call`, `process.run` (for `git`),
  `session.cwd`, `session.id`, `session.info` and `session.surfaces`, `clock.every`, `clock.after` and `clock.now`,
  `command.register`, `prompt.submit`, `ui` and `store`.

## Events

**A session asks what happened since its cursor, and starts working when something did**

![A session asks what happened since its cursor, and starts working when something did](claude-code/events.svg)

The MCP server remembers nothing between polls; the cursor is the whole subscription.

MCP has an extension for events: a server lists the kinds it has, and a client subscribes to one with arguments.
Cobranch already knows its events, because [webhooks](mcp-server.md#events) send them.

- **The same kinds as webhooks:** a push, a branch merged, a branch's status changed, a review submitted, a message
  posted, an issue changed, a run ended, a delivery ended, auto-merge changed. A subscription narrows one to an
  organization, a repository or a branch.
- **By polling first.** The MCP server keeps no state, and polling needs none: the client asks again with the cursor it
  was given. The stream and webhook modes of the extension come later, if a client needs them.
- **A new read in the REST API feeds it:** the events a caller may see, after a cursor. The MCP server stays a client of
  the API. Events are kept for a day; an older cursor is answered as cut short, so the client knows to read the state
  again.
- **A caller hears only what it may read,** checked when it subscribes and again on every answer, by the rule webhooks
  follow. An event is thin: what happened and where, never content. Claude fetches the rest with tools, under its own
  permissions.
- **What Claude Code does with it today:** a session in a terminal, started with a flag, on a server the person added
  themselves. Connectors from claude.ai, and so sessions in the cloud, can't subscribe yet. For those, a webhook into a
  scheduled task stays the way to start Claude.

### Waking threads until then

Threads of a claude.ai project can't subscribe. A thread's machine stops when its turn ends, so nothing in it can hear
an event. The project's coordinator wakes it instead. [Events in cloud threads](claude-code-cloud-events.md) has the
whole design, tested on 2026-12-19.

- **One scheduled task per project, fed by a webhook per organization.** Each post starts a short run of the task. The
  run can't message a thread, so it posts one line about the event in the project chat.
- **The coordinator passes the line on.** It reads the project's note of watching threads and messages each thread that
  watches the event's branch or issue. The message wakes the thread, and reopens it if it was resolved. About 15 seconds
  from event to thread, measured.
- **A branch can have several watching threads, and a resolved thread stays listed for 30 days,** so a reopened issue, a
  new message or a delivery of its merge reaches the thread that did the work. A thread writes its branch's merge
  commit on its row, so a run of that merge is matched too. Cobranch sends main's run of the merge as the merged
  branch's, and a delivery of main names the branches whose merges it carries, so the webhook needs no main.
- **The list lives in the project, not in Cobranch.** A thread ID is Claude's, and the product names no client. The
  webhook's branches and issues follow the list, so unwatched events never start the task.
- **The plugin sets it up.** The first thread of a project that works on a Cobranch branch creates the task, the webhook
  and the coordinator's rule. The person makes the task's token once, on claude.ai, and pastes it into the webhook.
- **Within a turn a thread waits with the tools.** A read holds up to 50 seconds and answers when the branch changes.
  Between turns the coordinator wakes it.

## Slices

**Four more slices; each ships alone**

![Four more slices; each ships alone](claude-code/slices.svg)

The order is a preference, not a dependency: slice 10 touches only the servers, and slice 11 only the plugin. Slice 12
builds on the mod of slice 11.

| Slice | Ships | Done when |
| --- | --- | --- |
| 9. The plugin, its connection and skills | The marketplace file, the plugin with its server entry and five skills, the rule and the scheduled task's prompt that [wake threads](#waking-threads-until-then), the test that holds skills to tools, the guide | One install on a computer, and one add on claude.ai, give Claude the tools and the skills; Claude pushes a branch, follows it and merges it without being told how |
| 10. Events over MCP | The REST read, the extension's `events/list` and `events/poll`, the guide | A terminal session subscribed to a run's end starts working when the run ends |
| 11. The mod | The band, the pane, `/cobranch`, the checks on what it calls | In a clone of a Cobranch repository the band shows the branch's state, and the pane lists what waits for you |
| 12. Live events in the mod | Held reads of events, turns for Claude, the switch, the guide's local-only limits | In a local session the pane follows the session's branches as things happen, and Claude answers the events that need it |

Each slice ships alone. Slice 9 is [ENG-231](https://linear.app/arikkfir/issue/ENG-231); slice 10 is
[ENG-436](https://linear.app/arikkfir/issue/ENG-436), slice 11 [ENG-437](https://linear.app/arikkfir/issue/ENG-437) and
slice 12 [ENG-475](https://linear.app/arikkfir/issue/ENG-475), after the experiment
[ENG-474](https://linear.app/arikkfir/issue/ENG-474), in the same project.

## Risks

- **A mod is code with the person's permissions.** Ours is small, reads only, and its calls are checked in the
  repository. A person who doesn't want it disables mods and keeps the skills.
- **Skills can run ahead of an old installation.** Each names the version it needs and checks it; the guide says which
  Cobranch versions a plugin release was written for.
- **Updates are a switch people must turn on.** Until they do, they keep the version they installed. The guide's first
  step is the switch.
- **Claude Code's support moves.** Events are in beta behind a flag, and mods draw in some places only. Each part of the
  plugin works without the others, so a part Claude Code doesn't load takes nothing else with it.
- **The plugin lives in a repository on GitHub,** which a person who uses Cobranch alone may not expect. It is where the
  product's source already is; a mirror on another host works for Claude Code on a computer, not for claude.ai.

## Decisions

| Decision | Why | When |
| --- | --- | --- |
| The plugin carries the skills; the MCP server serves none | Plugin skills load in `claude -p`, scheduled tasks and project threads, where skills over MCP don't, and need no organization switch | Decided 2026-12-16 |
| Claude Code is the client this is built for | Its plugins, mods and events are what make the difference; other clients keep the tools and webhooks | Decided 2026-12-16 |
| Published from Cobranch's public repository, not served by each installation | claude.ai adds a marketplace only from a Git repository, and sessions in the cloud load plugins only from the claude.ai account | Decided 2026-12-16 |
| The plugin's connection is the literal `https://cobranch.app/mcp`, with no setting; it stays in the plugin | Claude's apps put the server entry's address as written into the connector dialog and ignore plugin settings; the owner chose cobranch.app as the default | Decided 2026-12-16 (owner) |
| The mod reads through the session's connection, and acts only by starting Claude's turns | No second credential. Claude acts in the turn, under the person's permission mode, so nothing happens that their session wouldn't allow | Decided 2026-12-16; turns added 2026-12-19 (owner) |
| A session skips the pushes and posts of the sessions on its own computer, not every one its person makes | Cobranch can't tell a post from the Console from one made through a connector, so skipping the person's posts would hide their own messages to Claude | Decided 2026-12-19 |
| The live mod works in local sessions only | Only a session on the person's computer keeps a read open and can start a turn; the owner accepted local sessions for this | Decided 2026-12-18 (owner) |
| Events by polling first | The MCP server keeps no state | Decided 2026-12-16 |
| Until Claude Code's threads take events, one scheduled task per project, fed by one webhook per organization, posts each event in the project chat, and the coordinator passes it to the threads watching its branch or issue, listed in the project's memory | No task per branch, several threads per branch, resolved threads reopened by a regression, and no Claude thread IDs in Cobranch. A task's run can't message a thread, so the coordinator does | Decided 2026-12-16; the coordinator route chosen 2026-12-19 (owner) |

## Left out

- **No Console page shows how to add the plugin.** The guide covers it.
- **The pane doesn't act.** It has no rerun; Claude acts, in the turns events give it.
- **Issues and the Attention list** keep their reads every 15 seconds while shown. Only the session's branches follow
  events.

Cobranch is a Kfirs project, created by Arik Kfir.

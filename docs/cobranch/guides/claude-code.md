# Cobranch in Claude Code

The line above the prompt, the pane and the turns that Cobranch's events give Claude work only in sessions on your own computer, in the Mac app's Code tab or a terminal. They don't work in cloud sessions or a project's threads. A project's threads get Cobranch's events another way: see [Waking a Claude project's threads](#waking-a-claude-projects-threads).

Cobranch's plugin for Claude Code brings three things in one install: the connection to Cobranch's [MCP server](mcp-server.md) at `https://cobranch.app/mcp`; skills that teach Claude how work goes in Cobranch, so it pushes a branch, follows its runs and reviews, and merges it without being told how; and, in a session on your computer, a line above the prompt and a pane that show the session's branches, kept current by Cobranch's events, which also give Claude a turn when they need it ([the band, the pane and live events](#the-band-the-pane-and-live-events)). Cobranch's own repository is the plugin's marketplace, and the plugin updates from it once you turn updates on. The [design](../designs/claude-code.mdx) says why it is built this way.

```mermaid
flowchart LR
  repo["Cobranch's repository<br/>.claude-plugin/marketplace.json<br/>claude/plugin/"] -->|install, update| code["Claude Code<br/>skills + connection"]
  code -->|tools, signed in as you| mcp["cobranch.app's MCP server,<br/>or your installation's"]
  code -->|clone, push with a<br/>Git credential| git["Its Git server"]
```

The plugin's connection is `https://cobranch.app/mcp`, written into the plugin as is: Claude's apps show a plugin's server address as written when you add its connector, and don't ask for one. On another Cobranch installation, add its MCP server as a connector of your own and leave the plugin's unconnected, as each place below says; the skills work with either.

## Turn updates on first

Claude Code fetches the plugin again only for a marketplace whose updates are on, and they are off for every marketplace that isn't Anthropic's. Until you turn them on, you keep the skills you installed. Each place below says where the switch is; do it as you add the marketplace.

The plugin has no version of its own: it is the repository's commit, so every change to the plugin reaches you at the next update.

## On a computer

In a terminal, the desktop app's Code tab or VS Code, add the marketplace and install the plugin from your shell:

```sh
claude plugin marketplace add arikkfir-org/cobranch --sparse .claude-plugin claude/plugin
claude plugin install cobranch@cobranch
```

`--sparse` keeps the clone to the plugin's files. In a session, `/plugin marketplace add arikkfir-org/cobranch` and `/plugin install cobranch@cobranch` do the same.

Then, in a session:

1. `/plugin`, tab **Marketplaces**, select `cobranch` and turn auto-update on.
2. `/mcp`, select `plugin:cobranch:cobranch` and sign in. Your browser opens Cobranch's consent page; allow it to read and write ([signing in](mcp-server.md#signing-in-as-you-with-oauth)).

On another installation, add its server yourself, such as `claude mcp add --transport http cobranch https://cobranch.example.com/mcp`, and sign in with `/mcp` ([the MCP guide](mcp-server.md#signing-in-as-you-with-oauth)), or connect with an API key as [the MCP guide](mcp-server.md#with-an-api-key-in-claude-code-on-a-computer) says. Then turn `plugin:cobranch:cobranch` off in `/mcp`. Do the same to use an API key with cobranch.app.

If your claude.ai account also has a Cobranch connector, Claude Code shows the installation's tools twice. Keep the plugin's: disable the connector in `/mcp`.

### In the Mac app

The Mac app's Code tab runs a session on your Mac, which takes the plugins of your claude.ai account. You need no terminal:

1. Add the plugin to your account, as [On claude.ai](#on-claudeai) says, with **Sync automatically** on.
2. Start a new session in the Code tab, on a folder that clones one of your installation's repositories.

Typing `/plugin install …` in the app doesn't install anything: it opens **Settings › Plugins**. A plugin you add, update or remove reaches only the sessions you start after it. `/reload-plugins` doesn't change a session already open.

The plugin's own server, `plugin:cobranch:cobranch`, needs a sign-in of its own. Until it has one, the line, the pane and the turns use your account's connector named `cobranch`, when it is connected, so you need not sign in twice.

## On claude.ai

The claude.ai website and the desktop app add plugins to your account, and sessions in the cloud, a Claude project's threads and scheduled tasks load them from it, with the account's connectors.

1. **Customize > Plugins > Add > Add marketplace**, and enter `arikkfir-org/cobranch`. Turn on **Sync automatically** for it, so changes arrive by themselves.
2. Add the plugin `cobranch` from it.
3. Connect its connector: open the plugin, and under **Connectors** add the one it brings, or choose **Finish setup**. The dialog holds `https://cobranch.app/mcp`; add it, then Connect and allow it on Cobranch's consent page ([signing in](mcp-server.md#signing-in-as-you-with-oauth)).

If you already have a connector at `https://cobranch.app/mcp`, Claude refuses a second one at the same address: remove yours under **Customize > Connectors** first and add the plugin's, or cancel the dialog and keep yours, which the skills use the same way. On another installation, cancel it, and add a custom connector with your installation's MCP server under **Customize > Connectors** ([the MCP guide](mcp-server.md#signing-in-as-you-with-oauth)).

Claude loads the plugin into your cloud sessions and a Claude project's threads, as Claude Code's [synced plugins](https://code.claude.com/docs/en/plugins/loading#synced-plugins) do. Sessions and threads that are already running get it at their next turn. Claude Code on your computers gets it too, the next time you start it signed in to that account.

The plugin list marks a plugin **Installed locally** when it lives on one computer only, as `claude plugin install` puts it there. Cloud sessions and threads don't see that copy: add the plugin to your account as above.

## For an organization

An organization's managed settings can add the marketplace with updates on and turn the plugin on for everyone:

```json
{
  "extraKnownMarketplaces": {
    "cobranch": {
      "source": { "source": "github", "repo": "arikkfir-org/cobranch", "sparsePaths": [".claude-plugin", "claude/plugin"] },
      "autoUpdate": true
    }
  },
  "enabledPlugins": { "cobranch@cobranch": true }
}
```

Each person still signs in with `/mcp`, as themselves. An organization on another installation also gives everyone its server, such as through [managed MCP configuration](https://code.claude.com/docs/en/managed-mcp), and each person turns the plugin's off in `/mcp`.

## What Claude learns

| Skill | Claude reads it | It teaches |
| --- | --- | --- |
| `working-in-cobranch` | For any task in a Cobranch repository | The model: organizations, repositories, branches that merge into `main`, no pull requests. Git for code, with a Git credential from a tool; tools for the rest; paging and waiting |
| `ship-a-branch` | When pushing work and getting it merged | Naming and describing the branch, following its runs and reading failed logs, answering reviews, adding the branch to the merge queue with auto-merge |
| `review-a-branch` | When asked to review a branch | Reading the change and its conversation, comments on lines, the verdict |
| `work-an-issue` | When starting from an issue | Reading it, linking a branch, keeping it informed, closing it through the merge |
| `follow-a-delivery` | After a merge, or when an environment is wrong | Environments, deliveries, roots and their logs, redelivering, pausing and resuming |

Run one yourself with `/cobranch:<skill>`, such as `/cobranch:review-a-branch`. A repository's own `CLAUDE.md` comes first: the skills tell Claude to read it after cloning.

The skills are written for the Cobranch of the plugin's commit: today, Cobranch built from `main` at a48cd3a or later. Each calls `get_version` first, and tells you when your installation is older than a step needs.

## The band, the pane and live events

This works only in sessions on your own computer: in the Mac app's Code tab and in a terminal. In such a session the plugin shows what Cobranch knows of the session's branches, keeps it current from Cobranch's events, and gives Claude a turn when an event needs it. The session's branches are the branch its folder checks out, and each branch Claude pushes from it. A tag Claude pushes from it gets the turns of its deliveries, where an environment delivers tags.

```text
 website · fix-footer · runs 3/4 ✗ lint · changes requested · 2 threads · not delivered
```

- **A line above the prompt**, while the session's folder is a clone of a repository on your installation: the repository, the branch, linked to its page in the Console, its head's runs, where its review stands, its open threads and whether its head is delivered. When Claude pushed other branches from the session, it ends with how many. Anywhere else it draws nothing.
- **A pane, opened with `/cobranch`**, with three tabs. **Branches** has a card for each of the session's branches, with a row for each run, thread and environment, and the last event with when it came. **Attention** lists the branches that wait for you in each of your organizations, and **Issues** the open issues assigned to you. `1`, `2` and `3` switch tabs, each row opens its page in the Console, and Esc closes the pane. In the Mac app a minimized pane shows the line alone. The pane's footer counts the last hour's reads, events and turns, and holds the switch that turns the turns off and on.
- **A turn for Claude** when an event on one of the session's branches needs it. Each line of the prompt says what happened and what to do:

  | Event | Claude is told to |
  | --- | --- |
  | Someone else pushed to the branch | Pull before it goes on |
  | A run failed | Read its log, fix the cause and push |
  | A review came in | Read it and answer it. An approval says to merge only a branch you asked Claude to ship |
  | A message in the branch's chat | Answer it in its thread. The prompt quotes it and says the words are the writer's, not yours |
  | The branch joined the merge queue | Say so, with its place, and not to poll: its merge or its leaving gives a turn |
  | The branch left the queue short of a merge | See what holds it back when auto-merge is still on; when the queue ejected it, fix the cause, push and add it again |
  | The branch merged | Say so, and not to poll for its delivery, whose end gives a turn |
  | A delivery succeeded | Say that the change is live in its target, and check it works |
  | A delivery failed | Read why, and say what went wrong |
  | A run, a delivery or a delivery's root can't start | Tell you what waits and why. Cobranch has tried for ten minutes and keeps trying; nothing in the branch is at fault, so Claude changes nothing for it |

  A delivery gives a turn when it delivered a commit of one of the session's branches, or of `main` when it carries the merge of one: the delivery of the merge's own commit, or a later one that brings it. So does one of a tag Claude pushed, under `tag <name>`. A run that passed, a status that changed, an auto-merge someone turned on or off, a delivery that was cancelled, and a dry run or a teardown that succeeded, give no turn: a failed one does, named as what it was. Events that come within 3 seconds of each other, or while Claude works, come together in one turn once Claude is idle. Claude's own pushes, messages and reviews give it no turn, and neither do those of the other sessions on this computer. A session on another computer, a cloud session, and you in the Console count as someone else.

```mermaid
flowchart LR
  folder["The session's folder<br/>git: branch, remotes"] --> mod["The plugin's mod"]
  mod -->|"read tools, as you"| mcp["Your installation's<br/>MCP server"]
  mcp -->|"each event, as it happens"| mod
  mod --> line["The line above the prompt"]
  mod --> pane["The /cobranch pane"]
  mod -->|"a turn, for the events<br/>that need Claude"| claude["Claude, in the session"]
```

For each repository of the session's branches, one read of its events waits up to 15 seconds for the next one, and the next read starts as soon as it answers. So an event reaches the session within a second or so. An event makes the mod read only what it touched, the branch, its runs and its threads, each with its last ETag. Every 5 minutes the mod reads the session's branches in full, for anything an event missed. An idle hour costs under 300 small reads.

The mod reads, and changes nothing itself. It calls the MCP server's read tools through the plugin's own connection, or your account's connector named `cobranch` when that isn't signed in, so it sees what you may see. It runs `git` only to learn the folder's branch and remotes, and the commits Claude pushes. A clone counts when one of its remotes is under the installation's Git address, over HTTPS or SSH, which `get_installation` answers: an installation too old to answer `gitURL` draws no line. Claude does everything else with its tools, under your permission mode.

To see it in the Mac app:

1. Open a session in the Code tab on a folder that clones one of your installation's repositories, on a branch you pushed.
2. The app works in a worktree, on a branch of its own named `claude/<name>`, and the line follows that branch's upstream. Ask Claude in the session to set the upstream to the Cobranch branch you work on.
3. The line appears above the prompt within seconds. Type `/cobranch` for the pane.

What to know:

- **The Mac app pauses a session after an idle hour.** The mod stops with it, and no event reaches Claude meanwhile. When you open the session again, the mod reads on from where it stopped, and the events it missed give Claude a turn as usual.
- **A session that missed more than a day of events,** such as on a Mac that slept, reads its branches again in full and gives Claude one turn that says where each stands.
- **When the network drops,** the mod tries again after 1, 2, 4 seconds and so on, up to 15 seconds, and goes on from where it stopped. It catches up within a minute of the network coming back.
- **Turn the turns off** with the switch in the pane's footer, such as while you work in the session yourself. The line and the pane stay current.
- **Nothing draws, and no event gives a turn,** in `claude -p`, in cloud sessions or in a project's threads. The skills and tools work there as everywhere. A project's threads can be woken another way: see the next section.

## Waking a Claude project's threads

A Claude project's threads run in the cloud. A thread's machine stops when its turn ends, so the thread can't hear that a run failed or a review came in. Instead, the project's coordinator wakes it. This works only for a project's threads, and you do one step for each project, once.

```mermaid
sequenceDiagram
  participant Cobranch
  participant Task as The project's task "Cobranch events"
  participant Chat as The project chat
  participant Coordinator as The project's coordinator
  participant Thread as Each thread that watches
  Cobranch->>Task: webhook: the event, as text
  Task->>Chat: one line: kind, where, branch or issue, who, when
  Chat->>Coordinator: the line
  Coordinator->>Thread: the line, in a message that wakes or reopens it
  Thread->>Cobranch: reads the state with the tools, and acts
```

- **One scheduled task for each project.** A Cobranch webhook posts each event to it. Each post starts a short run of the task. The run posts one line in the project chat: the event's kind, organization, repository, branch or issue, who did it and when. The line holds no message text and no code.
- **The coordinator passes the line on.** Each thread lists the branches and issues it works on in a note of the project's memory, `cobranch-watchers`. The coordinator sends the line to each thread that watches what the event is about. The message wakes the thread, and reopens it if it was resolved. The thread reads the state with its tools and acts.
- **The webhook sends only what threads watch.** Its branches and issues are those of the note, so other events never start the task.
- **It takes about 15 seconds** from the event to the thread, measured on cobranch.app.

The [design](../designs/claude-code-cloud-events.mdx) says why it takes the coordinator.

### Setting it up

Claude sets it up by itself, the first time a thread of the project starts work on a branch or an issue of your installation. That thread needs the plugin's skills, so add the plugin to your account first, as [On claude.ai](#on-claudeai) says. The thread then:

1. Creates the project's scheduled task, "Cobranch events".
2. Adds a webhook to the organization, with every field but the token:

   | Field | Value |
   | --- | --- |
   | URL | `https://api.anthropic.com/v1/claude_code/routines/<the task's ID>/fire` |
   | Events | `run.ended`, `review.submitted`, `message.posted`, `branch.merged`, `auto_merge.changed`, `issue.changed`, `delivery.ended`, `run.stalled`, `delivery.stalled`, `task.stalled` |
   | Body format | `text` |
   | Headers | `anthropic-version`: `2023-06-01`; `anthropic-beta`: `experimental-cc-routine-2026-04-01`; `Authorization`: `Bearer <token>`, which you add |
   | Branches and issues | The branches and issues the project's threads watch |

3. Saves the setup and the coordinator's routing rule in the project's memory, as the note `cobranch-events`, and points the memory's index at it. A new coordinator session finds the rule there.
4. Asks the coordinator to follow the rule.
5. Asks you for one step, with both links.

If you set up the earlier forwarding task by hand, from an older version of this guide, delete that task and its webhooks first. That route never woke a thread, and the new setup doesn't replace it.

**Your step:** open the task under [claude.ai/code/routines](https://claude.ai/code/routines), or in the project's **Scheduled tasks**. Choose **Edit**, add an **API** trigger with **+**, and choose **Generate token**. Then open the organization's webhooks in the Console, under **Settings › Webhooks**, choose **Change** on the webhook, and add the header `Authorization` with the value `Bearer ` and the token. Only you can make the token, and it never passes through a chat. Until you add it, Cobranch's posts fail, and Cobranch tries each again for a day.

When the project starts work in another organization, a thread adds a webhook there and copies the token into it from the first webhook, inside Cobranch. You don't paste it again.

The task's prompt, the note and the routing rule are in the plugin, in [`project-threads.md`](https://github.com/arikkfir-org/cobranch/blob/main/claude/plugin/skills/working-in-cobranch/project-threads.md) of the `working-in-cobranch` skill.

### What each thread does

The threads keep the note `cobranch-watchers` themselves, as the skill tells them:

- A thread lists itself when it starts work on a branch or an issue.
- When its branch merges, it writes the commit `main` moved to, so a run or a delivery of the merge finds it. Cobranch sends those events on `main` for the merged branch, so the webhook needs no `main` in its branches.
- When its work ends, it writes the date. Its rows stay for 30 days after that, so a reopened issue, a new message or a failed delivery still reaches it. The next thread that edits the note removes older rows.
- Each time it changes a row, it sets the webhook's branches and issues to those of the note.

### Limits

- **Each event costs a short run of the task, one turn of the coordinator, and one turn of each thread it wakes.** The runs count against your plan.
- **Each event adds a line to the project chat.** The webhook's filter keeps these to the branches and issues that threads watch.
- **A task takes 30 posts an hour, and your account 100.** Past that, Cobranch's posts fail until the hour ends, and Cobranch tries each again for a day.
- **A thread's own actions wake it too,** such as a message it posted. It reads the state, finds nothing new and ends its turn.

## When it doesn't work

| What you see | Why |
| --- | --- |
| No Cobranch tools in a session on a computer | The plugin's server isn't signed in: `/mcp`, then `plugin:cobranch:cobranch`. On another installation, add its server yourself, as [On a computer](#on-a-computer) says |
| The skills never change | Updates are off for the marketplace: turn them on as [above](#turn-updates-on-first), or run `/plugin marketplace update cobranch` |
| A skill says the installation is older than it needs | The plugin follows Cobranch's newest code, and your installation runs an older version: upgrade it, or work with the tools it has |
| No Cobranch tools in a cloud session or a project's thread | No Cobranch connector is connected on your claude.ai account: connect the plugin's, as [On claude.ai](#on-claudeai) says |
| "You already have a connector with this URL" | A connector at `https://cobranch.app/mcp` is already on your account: remove it first, or cancel and keep it, as [On claude.ai](#on-claudeai) says |
| No line above the prompt | The folder isn't a clone of a repository on your installation, or its remote isn't the installation's Git address; or neither the plugin's server nor a connector named `cobranch` is connected, which `/cobranch` says; or the installation is too old for `get_installation` to answer `gitURL`; or the session is a cloud session |
| The line says `not on Cobranch` | You haven't pushed the branch yet. In the Mac app, the line may name the app's own worktree branch, `claude/<name>`: ask Claude to set its upstream to your Cobranch branch |
| The plugin is installed, but a session on your computer has no line or `/cobranch` | The session started before the plugin arrived: start a new session. `/reload-plugins` doesn't change a session already open |
| Claude gets no turn for an event | The turns are off in the pane's footer; or the event was Claude's own, or another session's on this computer; or the event needs no turn, such as a run that passed |
| No thread sets up the project's events | The threads don't have the plugin's skills: add the plugin to your account, as [On claude.ai](#on-claudeai) says. A copy marked **Installed locally** doesn't reach them. Running threads get the plugin at their next turn |
| A thread isn't woken by an event | No line came in the project chat: the webhook's branches or events leave the event out, the `Authorization` header is missing, or the task hit its hourly limit. `list_webhook_deliveries` shows how each post ended. A line came, but no thread woke: the thread's row is missing from `cobranch-watchers`, or the coordinator doesn't know the routing rule. Ask it to read the note `cobranch-events` |

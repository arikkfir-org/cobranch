# Cobranch in Claude Code

The line above the prompt and the pane work only in sessions on your own computer, in the Mac app's Code tab or a terminal. Waiting for Cobranch's events works in every session, a cloud session and a project's thread included: see [Waiting for events](#waiting-for-events).

Cobranch's plugin for Claude Code brings three things in one install: the connection to Cobranch's [MCP server](mcp-server.md) at `https://cobranch.app/mcp`; skills that teach Claude how work goes in Cobranch, so it pushes a branch, follows its runs and reviews, and merges it without being told how, with the script a session waits for Cobranch's events with ([waiting for events](#waiting-for-events)); and, in a session on your computer, a line above the prompt and a pane that show the session's branches, kept current by Cobranch's events ([the band and the pane](#the-band-and-the-pane)). Cobranch's own repository is the plugin's marketplace, and the plugin updates from it once you turn updates on. The [design](../designs/claude-code.mdx) says why it is built this way.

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

1. Add the plugin to your account, as [On claude.ai](#on-claudeai) says, with **Sync automatically** on. After a change to the plugin, select **Check for updates** there too.
2. Start a new session in the Code tab, on a folder that clones one of your installation's repositories.

Typing `/plugin install …` in the app doesn't install anything: it opens **Settings › Plugins**. A plugin you add, update or remove reaches only the sessions you start after it. `/reload-plugins` doesn't change a session already open.

The plugin's own server, `plugin:cobranch:cobranch`, needs a sign-in of its own. Until it has one, the line and the pane use your account's connector named `cobranch`, when it is connected, so you need not sign in twice.

## On claude.ai

The claude.ai website and the desktop app add plugins to your account, and sessions in the cloud, a Claude project's threads and scheduled tasks load them from it, with the account's connectors.

1. **Customize > Plugins > Add > Add marketplace**, and enter `arikkfir-org/cobranch`. Turn on **Sync automatically** for it. Don't count on it yet to bring the plugin's changes: `arikkfir-org/cobranch` is a mirror of Cobranch's repository on cobranch.app, and claude.ai was seen to miss the mirror's pushes on both days it was watched, once for 17 hours. After a change to the plugin, select **Check for updates** in the marketplace's menu, under **Add > Manage marketplaces**.
2. Add the plugin `cobranch` from it.
3. Connect its connector: open the plugin, and under **Connectors** add the one it brings, or choose **Finish setup**. The dialog holds `https://cobranch.app/mcp`; add it, then Connect and allow it on Cobranch's consent page ([signing in](mcp-server.md#signing-in-as-you-with-oauth)).

If you already have a connector at `https://cobranch.app/mcp`, Claude refuses a second one at the same address: remove yours under **Customize > Connectors** first and add the plugin's, or cancel the dialog and keep yours, which the skills use the same way. On another installation, cancel it, and add a custom connector with your installation's MCP server under **Customize > Connectors** ([the MCP guide](mcp-server.md#signing-in-as-you-with-oauth)).

Claude loads the plugin into your cloud sessions and a Claude project's threads, as Claude Code's [synced plugins](https://code.claude.com/docs/en/plugins/loading#synced-plugins) do. A session or a thread downloads it when it starts, and keeps that copy for as long as it runs: one that is already running gets neither the plugin nor a later update of it, so start a new one. Claude Code on your computers gets it too, the next time you start it signed in to that account.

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

The skills are written for the Cobranch of the plugin's commit: today, Cobranch built from a `main` that has commit 08be671. Each calls `get_version` first, and tells you when your installation is older than a step needs.

## The band and the pane

This works only in sessions on your own computer: in the Mac app's Code tab and in a terminal. In such a session the plugin shows what Cobranch knows of the session's branches and keeps it current from Cobranch's events. The session's branches are the branch its folder checks out, and each branch Claude pushes from it. It tells Claude nothing: Claude hears of an event by [waiting for it](#waiting-for-events).

```text
 website · fix-footer · runs 3/4 ✗ lint · changes requested · 2 threads · not delivered
```

- **A line above the prompt**, while the session's folder is a clone of a repository on your installation: the repository, the branch, linked to its page in the Console, its head's runs, where its review stands, its open threads and whether its head is delivered. When Claude pushed other branches from the session, it ends with how many. Anywhere else it draws nothing.
- **A pane, opened with `/cobranch`**, with three tabs. **Branches** has a card for each of the session's branches, with a row for each run, thread and environment, and the last event with when it came. **Attention** lists the branches that wait for you in each of your organizations, and **Issues** the open issues assigned to you. `1`, `2` and `3` switch tabs, each row opens its page in the Console, and Esc closes the pane. In the Mac app a minimized pane shows the line alone. The pane's footer counts the last hour's reads and events.

```mermaid
flowchart LR
  folder["The session's folder<br/>git: branch, remotes"] --> mod["The plugin's mod"]
  mod -->|"read tools, as you"| mcp["Your installation's<br/>MCP server"]
  mcp -->|"each event, as it happens"| mod
  mod --> line["The line above the prompt"]
  mod --> pane["The /cobranch pane"]
```

For each repository of the session's branches, one read of its events waits up to 15 seconds for the next one, and the next read starts as soon as it answers. So an event reaches the session within a second or so. An event makes the mod read only what it touched, the branch, its runs and its threads, each with its last ETag. Every 5 minutes the mod reads the session's branches in full, for anything an event missed. An idle hour costs under 300 small reads.

The mod reads, and changes nothing. It calls the MCP server's read tools through the plugin's own connection, or your account's connector named `cobranch` when that isn't signed in, so it sees what you may see. It runs `git` only to learn the folder's branch and remotes, and the commits Claude pushes. A clone counts when one of its remotes is under the installation's Git address, over HTTPS or SSH, which `get_installation` answers: an installation too old to answer `gitURL` draws no line. It starts no turn for Claude.

To see it in the Mac app:

1. Open a session in the Code tab on a folder that clones one of your installation's repositories, on a branch you pushed.
2. The app works in a worktree, on a branch of its own named `claude/<name>`, and the line follows that branch's upstream. Ask Claude in the session to set the upstream to the Cobranch branch you work on.
3. The line appears above the prompt within seconds. Type `/cobranch` for the pane.

What to know:

- **The Mac app pauses a session after an idle hour.** The mod stops with it. When you open the session again, the mod reads on from where it stopped.
- **A session that missed more than a day of events,** such as on a Mac that slept, reads its branches again in full.
- **When the network drops,** the mod tries again after 1, 2, 4 seconds and so on, up to 15 seconds, and goes on from where it stopped. It catches up within a minute of the network coming back.
- **Nothing draws** in `claude -p`, in cloud sessions or in a project's threads. The skills, the tools and waiting for events work there as everywhere.

## Waiting for events

When Claude's work waits on Cobranch (a job, a review, an answer, the merge queue, a delivery), Claude waits with a script the plugin ships, in the background. The script reads the events of the branch Claude names and calls no model, so the wait costs nothing. It ends when something Claude named happens, and its end gives Claude a turn. This is the one way a session hears of an event, and it is the same in a terminal, the desktop app, a cloud session and a Claude project's thread.

```mermaid
sequenceDiagram
  participant Claude as Claude, in the session
  participant Script as The script, in the background
  participant Cobranch
  Claude->>Cobranch: push, with the tools and Git
  Claude->>Script: start: the branch, from before the push
  Note over Claude: sets an hourly reminder, ends its turn
  loop no model call
    Script->>Cobranch: events of the branch, wait 15 s
    Cobranch-->>Script: none yet
  end
  Cobranch-->>Script: a review was submitted
  Script-->>Claude: one line for the event, and where to wait from: a turn
  Claude->>Cobranch: read the review
  Note over Claude: tells you: 2 comments, fixing both
  Claude->>Cobranch: push the fixes, answer the comments
  Claude->>Script: start again, from there
```

- **Claude says what it waits for.** The skill `working-in-cobranch` teaches it: the script is `scripts/wait-for-events.sh` beside that skill, and takes the repository, the branch, where to read from and the names of what ends the wait.

  | Name | Ends the wait when |
  | --- | --- |
  | `failed` | A job's run on the branch failed |
  | `review` | A review of the branch was submitted |
  | `message` | A person posted in the branch's chat |
  | `merged` | The branch merged |
  | `unqueued` | The branch left the merge queue without merging |
  | `delivery` | A delivery of the branch, or of `main` with the branch's merge, failed, or delivered a commit |
  | `stalled` | Cobranch has failed to start a run, a delivery or an agent's task for ten minutes |
  | `push` | Someone pushed to the branch, or deleted it. Only when named |
  | `ready` | The branch met everything `main` requires. Only when named |

  Everything else passes in silence: a run that passes, an agent's messages, a delivery that was cancelled, and a dry run or a teardown that succeeded.
- **Nothing is posted outside the session.** No webhook, no scheduled task, no line in a project's chat. The script's lines go to the session that started it, and what Claude tells you of them stays in that session, or in its thread.
- **Claude holds its place.** The script keeps nothing, and prints where to wait from each time it ends. A wait that vanished, such as when a cloud session's machine was replaced, starts again from the same place and misses nothing.
- **Claude tells you what happened** each time an event ends a wait, in a line: that a review came with two comments and it is fixing them, that the branch merged, that the change is live.
- **An hourly reminder is the safety net,** which Claude sets for itself where the session has a tool for one. It checks that the wait still runs.
- **The script needs `bash`, `curl` and `jq`,** and a token, below.

The [design](../designs/claude-code-events.mdx) says why it is built this way, and what was tested.

### A token for waiting

The script reads Cobranch's REST API, and the session's connection can't lend it its sign-in. So it reads with a personal token of yours that only reads. Claude still does all its work through the connection.

1. **Make the token.** In the Console, under **Account**, make a personal token named `Claude Code`. Tick only `org.view`, `org.read`, `repo.read` and `issues.read`, and untick everything else: a token acts as you, with only the permissions it has, so these four read what you read and change nothing. Pick when it expires: Cobranch ends every token within a year. The Console shows the token once. Never paste it into a chat.
2. **Put it where the script finds it:**

   | Session | Where |
   | --- | --- |
   | On a computer | `COBRANCH_TOKEN`, under `env` in your own settings, `~/.claude/settings.json`: `{ "env": { "COBRANCH_TOKEN": "<the token>" } }`. Never in a project's `.claude/settings.json`, which is committed. Sessions started after that have it |
   | In the cloud, a project's threads included | A network secret of the cloud environment, in its settings: type `Bearer`, allowed website your installation's host, exactly (`cobranch.app`), header `Authorization`, prefix `Bearer`, and the token as its value. The environment adds it to what the machine sends there, so no session ever sees it |

3. **On another installation,** also set `COBRANCH_URL` to its REST API, where its operator serves it (the chart's `urls.rest`), such as `https://cobranch.example.com/api`: the same way as the token on a computer, or as an environment variable of the cloud environment. Without it the script reads cobranch.app.

Anything that runs in the session can read Cobranch with the token, not only Claude, so keep it to these four permissions. Before it expires, make a new one, put it in place, and revoke the old one in the Console. Without a working token the script says what Cobranch answered, `401`, `403` or `404`; Claude tells you once, and reads the branch with its tools from time to time until you fix it.

### What it replaced

Until 2026-12-24 the plugin told Claude of events in two other ways. Both are gone.

- **Turns from the mod,** in sessions on a computer, with a switch in the pane's footer.
- **The coordinator of a Claude project,** fed by a scheduled task "Cobranch events" and a webhook in each organization, with the notes `cobranch-events` and `cobranch-watchers` in the project's memory. If your project has them, delete the task under [claude.ai/code/routines](https://claude.ai/code/routines) and the webhook in the Console, under the organization's **Settings › Webhooks**. Nothing uses them.

## When it doesn't work

| What you see | Why |
| --- | --- |
| No Cobranch tools in a session on a computer | The plugin's server isn't signed in: `/mcp`, then `plugin:cobranch:cobranch`. On another installation, add its server yourself, as [On a computer](#on-a-computer) says |
| The skills never change | Updates are off for the marketplace: turn them on as [above](#turn-updates-on-first), or run `/plugin marketplace update cobranch` |
| A new cloud session or thread has an older plugin | claude.ai hasn't synced the marketplace yet, as [On claude.ai](#on-claudeai) says: **Customize > Plugins > Add > Manage marketplaces**, and **Check for updates** in the menu beside `cobranch`. claude.ai numbers each copy it syncs (`v21`), and the plugin's **Files** tab then shows a higher number |
| A skill says the installation is older than it needs | The plugin follows Cobranch's newest code, and your installation runs an older version: upgrade it, or work with the tools it has |
| No Cobranch tools in a cloud session or a project's thread | No Cobranch connector is connected on your claude.ai account: connect the plugin's, as [On claude.ai](#on-claudeai) says |
| "You already have a connector with this URL" | A connector at `https://cobranch.app/mcp` is already on your account: remove it first, or cancel and keep it, as [On claude.ai](#on-claudeai) says |
| No line above the prompt | The folder isn't a clone of a repository on your installation, or its remote isn't the installation's Git address; or neither the plugin's server nor a connector named `cobranch` is connected, which `/cobranch` says; or the installation is too old for `get_installation` to answer `gitURL`; or the session is a cloud session |
| The line says `not on Cobranch` | You haven't pushed the branch yet. In the Mac app, the line may name the app's own worktree branch, `claude/<name>`: ask Claude to set its upstream to your Cobranch branch |
| The plugin is installed, but a session on your computer has no line or `/cobranch` | The session started before the plugin arrived: start a new session. `/reload-plugins` doesn't change a session already open |
| Claude doesn't act on an event | Claude isn't waiting: ask it to wait for the branch, as the skill `working-in-cobranch` says. Or the event ends no wait, such as a run that passed, or Claude left its name out. Or the session's machine was replaced, and Claude's hourly reminder hasn't come yet |
| The script says Cobranch answered `401` or `404` | No token reaches Cobranch, or it expired, was revoked or may not read the repository: see [A token for waiting](#a-token-for-waiting). On a computer, a session started before you set `COBRANCH_TOKEN` doesn't have it. On another installation, `COBRANCH_URL` isn't its REST API |
| The script says Cobranch answered `403` | The token lacks one of its four permissions, most often `issues.read`, which a person's messages need: make a new token with all four |
| The script says Cobranch answered `400` | The installation is older than the plugin's skills need: upgrade it |
| Claude can't find the script | The session's plugin is older than the script. On a computer, turn updates on, as [above](#turn-updates-on-first). For cloud sessions, select **Check for updates** for the marketplace [on claude.ai](#on-claudeai), then start a new session or thread: a running one keeps the plugin it started with |

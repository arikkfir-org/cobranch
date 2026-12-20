# Cobranch events in cloud project threads

> **Snapshot.** This design lives in its [events in cloud threads
> page](https://claude.ai/artifact/T9vDe9es4VqXJ7doNKxw6y), linked with Cobranch's other designs; this file is generated
> from it, with its diagrams, as of 2026-12-19, and synced again once Cobranch's shape settles.

**Status**: Route chosen 2026-12-19, build proposed · Cloud project threads, where you work · One step from you per
project, done once · Event to thread in about 15 s, measured · The coordinator routes each event to the threads that
watch it · Resolved threads reopen on their events · No polling

Cobranch’s webhook fires one scheduled task per project. Each fire starts a short Claude run, which posts the event as
one line in the project chat. The coordinator messages each thread that watches the event’s branch or issue. Claude sets
it all up, except one token you make once.

## Scope

**This works in cloud project threads, where you work. It needs one step from you per project, done once.** Everything
else, Claude sets up by itself.

You chose this on 2026-12-19: one token per project, and the coordinator passes each event to the threads that watch it.
Live events in local Code-tab sessions stay as they are ([Cobranch, live in a local Claude Code
session](https://claude.ai/artifact/Vk1Lg83DWGNisxvnCg7EL9)).

## Why it takes the coordinator

A cloud thread's machine stops when its turn ends, and starts again on the next wake. Between turns nothing runs, so
nothing can hear an event. Something outside the thread has to wake it. We tested each way on `kfirs/live-test` on
2026-12-19.

| What can wake a cloud thread | Fits? |
| --- | --- |
| A scheduled task's API trigger, fired by Cobranch's webhook | **Yes, for the first hop.** But each fire starts a short new run, even when the task belongs to a thread and that thread is idle |
| That short run messages the thread | **No.** It has no tool to message a thread or to fire another task. It can only post in the project chat |
| The coordinator, on that line in the project chat | **Yes.** It messages each watching thread. The message wakes the thread, and reopens it if it was resolved |
| A task per thread | No. Each would need its own token from you, and its fires start new runs too |
| A task that starts a new thread per run | No. Every event would add a thread to your project |
| The plugin's hooks | No. They run only while the thread's machine runs |
| Threads that wake on a timer and read Cobranch | No. You chose events over polling |

## How an event reaches a thread

**An event wakes the threads that watch its branch**

![An event wakes the threads that watch its branch](claude-code-cloud-events/route.svg)

Measured on kfirs/live-test: 11 s to the line in the chat, 1 s to the coordinator, 3 s to the thread. About 15 s in all.

- **One scheduled task per project.** Cobranch's webhook fires it with the event. Each fire starts a short run on a
  small model, which posts the event as one line in the project chat.
- **The coordinator routes by the project's watchers note.** Each thread lists the branches and issues it works on in
  the note `cobranch-watchers`, as the `working-in-cobranch` skill already says. Resolved threads stay listed for 30
  days, so a regression reopens them.
- **The coordinator messages each watching thread** with the line. The message wakes the thread, and reopens it if it
  was resolved. The thread reads the state with its tools and acts.

The line names the event's kind, organization, repository, branch or issue, who did it, and when. It holds no message
text or code, since the project chat is the project's own record.

## Setup, with one step from you

**Claude sets everything up, and asks you for one token**

![Claude sets everything up, and asks you for one token](claude-code-cloud-events/setup.svg)

A second organization needs no second paste: Cobranch copies the token from the first webhook.

1. The first thread in a project that works on a Cobranch branch finds no setup in the project's memory.
2. It creates the project's scheduled task, and a webhook in each Cobranch organization the project works in. It sets
   every header but the token.
3. It saves the setup and the routing rule in the project's memory, as the note `cobranch-events`, and points the
   memory's index at it. It tells the coordinator to follow the rule. A new coordinator session finds the rule through
   the index.
4. **You do one step:** open the task, add an API trigger, generate its token, and paste it into the webhook. Claude
   gives you both links. The token never passes through chat.
5. Later threads find the setup and only list themselves in the watchers note.

The threads get the plugin's skills from your claude.ai account. Claude Code loads a plugin turned on there into each
cloud session, and into each thread Claude starts in a project. You add the plugin once, under Customize, Plugins.
Threads already running get it at their next turn. A copy installed on one computer only doesn't reach them.

If you made the earlier forwarding task by hand, from the old guide, Claude asks you to delete it and its webhooks.
Claude can't tell which project a webhook's task belongs to, so it doesn't touch them itself.

When the project starts work in another organization, Claude adds a webhook there and copies the token into it inside
Cobranch. You don't paste it again.

## What changes in Cobranch

- **A webhook can watch only some branches and issues.** Claude keeps that list equal to the watchers note. Unwatched
  events then never fire the task. That keeps the project chat to the lines that matter, saves turns, and keeps the task
  under its limit of 30 fires an hour.
- **A webhook can copy a header from another webhook.** The value is copied inside Cobranch and never shown. That is how
  a second organization gets the token without you.
- **A run or a delivery on main of a watched branch's merge counts as that branch's event** (your pick, 2026-12-19). The
  webhook sends it without main in its list. A run's line names main and the commit, and the coordinator matches the
  commit to the merge commit on the thread's row. A delivery's event names the branches whose merges it carries
  ([Events](mcp-server.md#events)), so its line names the thread's branch and how the delivery ended, also when a later
  merge's delivery brings the merge. A task made before that keeps its prompt, whose line names main alone, and still
  matches the delivery of the merge commit itself.

The first two changes keep a header's value when a webhook changes without naming it, as webhooks do today.

## Costs and limits

- **Speed: about 15 seconds from event to thread, measured.** A run ended at 22:28:19.6Z. The short run posted its line
  11 s later, the coordinator saw it 1 s after that, and the thread woke at 22:28:35Z.
- **Each event costs a short run** (about 1 cent, measured), **one coordinator turn, and one turn of each thread it
  wakes.**
- **Each event adds a line to the project chat.** The branch filter keeps these to the branches and issues that threads
  watch.
- **A task takes 30 fires an hour, and your account 100.** Past that, Cobranch tries each event again for a day. The
  branch filter keeps a project well under.
- **A thread's own actions wake it too,** such as its own message. It reads the state, finds nothing new, and ends its
  turn. Skipping these is a later step.

## Build

**Two parts, then the test with you**

![Two parts, then the test with you](claude-code-cloud-events/build.svg)

This project’s token already exists, from the test, so part 3 needs no step from you.

| Part | What |
| --- | --- |
| 1. Cobranch | Webhooks watch chosen branches and issues. A header can be copied from another webhook |
| 2. The plugin | The `working-in-cobranch` skill sets up the task, the webhook and the routing rule, and keeps the webhook's filter equal to the watchers note. The guide gets the route, and the `anthropic-beta` header the trigger needs |
| 3. The test with you | A failed run, a review and a message each wake a watching thread, a resolved one included. This project's token already exists, so you have no step to do |

## Open

- **The lines in the project chat are the cost of today's tools.** If Claude Code lets a task's run message a thread,
  the run messages the threads itself and the chat lines go.

Cobranch is a Kfirs project, created by Arik Kfir.

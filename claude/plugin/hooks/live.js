// What the mod makes of Cobranch's events: which of the session's branches an event touches, and what it is in a few
// words. Plain functions, without the mods API, that cobranch.js calls and its
// tests check.

// KINDS are the kinds of event the mod follows: all of a branch's. An issue's events name no branch.
export const KINDS = ['push', 'branch.merged', 'branch.status_changed', 'review.submitted', 'message.posted', 'run.ended', 'delivery.ended', 'auto_merge.changed', 'run.stalled', 'delivery.stalled', 'task.stalled']

// WAIT_SECONDS is how long one read waits for an event: the longest the server allows.
export const WAIT_SECONDS = 15

// MAX_BACKOFF_MS is the longest the mod waits before it reads again after reads that failed. It is short, so that the
// session catches up soon after the network comes back.
const MAX_BACKOFF_MS = 15_000

// ZERO_SHA is the commit a push names for a branch it creates or deletes.
const ZERO_SHA = '0000000000000000000000000000000000000000'

// backoffMs is how long the mod waits before its next read after failures reads in a row failed: 1, 2, 4 seconds and
// so on, up to 15 seconds.
export function backoffMs(failures) {
  return Math.min(1000 * 2 ** Math.max(failures - 1, 0), MAX_BACKOFF_MS)
}

// branchName is a ref's branch name, or '' for a ref that is no branch.
function branchName(ref) {
  return typeof ref === 'string' && ref.startsWith('refs/heads/') ? ref.slice('refs/heads/'.length) : ''
}

// eventBranches are the names of the branches an event happened to, once each.
export function eventBranches(event) {
  const names = []
  switch (event.kind) {
    case 'push':
      for (const ref of event.push?.refs || []) names.push(branchName(ref.name))
      break
    case 'review.submitted':
      for (const branch of event.review?.branches || []) names.push(branch.name)
      break
    case 'run.ended':
    case 'run.stalled':
      names.push(branchName(event.run?.ref))
      break
    case 'delivery.ended':
    case 'delivery.stalled':
      // A delivery of main names the branches whose merges it carries, before its environment's own.
      for (const branch of event.delivery?.branches || []) names.push(branch.name)
      names.push(event.delivery?.environment?.branch)
      break
    default:
      names.push(event.branch?.name)
  }
  return [...new Set(names.filter((name) => typeof name === 'string' && name !== ''))]
}

// pushedTo is the commit a push moved branch to: '' when it didn't move it, ZERO_SHA when it deleted it.
export function pushedTo(event, branch) {
  const ref = (event.push?.refs || []).find((r) => r.name === 'refs/heads/' + branch)
  return ref ? ref.new : ''
}

// ownPush reports whether a push event put on branch a commit the session's own clone holds: a push Claude made.
export function ownPush(event, branch, ownSHAs) {
  const sha = pushedTo(event, branch)
  return sha !== '' && sha !== ZERO_SHA && ownSHAs.has(sha)
}

// short is a commit's first 7 characters.
function short(sha) {
  return (sha || '').slice(0, 7)
}

// who is the name of the one who made an event, or someone.
function who(event) {
  return event.actor?.name || 'Someone'
}

// isPush reports whether a shell command pushes with Git. A backslash at a line's end joins it to the next line, as
// the shell does. Quoted strings are left out of the command first: a credential helper passed inline, as in
// git -c 'credential.helper=!f() { ...; }; f' push, holds the ; that ends a command elsewhere. A quoted string is then
// checked as a command of its own, as sh -c "git push" runs it, with the same steps, so a quoted string inside it is
// left out in turn.
export function isPush(command) {
  if (typeof command !== 'string') return false
  const singleLine = command.replace(/\\\r?\n/g, ' ')
  const quoted = /'[^']*'|"(?:[^"\\]|\\.)*"/g
  const spans = singleLine.match(quoted) || []
  if (/\bgit\b[^|;&\n]*\bpush\b/.test(singleLine.replace(quoted, "''"))) return true
  return spans.some((span) => isPush(span.startsWith('"') ? span.slice(1, -1).replace(/\\(["\\$`])/g, '$1') : span.slice(1, -1)))
}

// Counter counts what the mod did in the last hour: reads that waited for events, other reads and events.
export class Counter {
  constructor() {
    this.times = { waits: [], reads: [], events: [] }
  }

  // add counts one of kind at now, in milliseconds.
  add(kind, now) {
    this.times[kind].push(now)
  }

  // lastHour are the counts of the hour before now.
  lastHour(now) {
    const out = {}
    for (const [kind, list] of Object.entries(this.times)) {
      while (list.length && list[0] <= now - 3_600_000) list.shift()
      out[kind] = list.length
    }
    return out
  }
}

// agoText says how long before now a time was, in the largest whole unit.
export function agoText(at, now) {
  const seconds = Math.max(0, Math.round((now - Date.parse(at)) / 1000))
  if (!Number.isFinite(seconds)) return ''
  if (seconds < 60) return seconds + 's ago'
  if (seconds < 3600) return Math.floor(seconds / 60) + 'm ago'
  return Math.floor(seconds / 3600) + 'h ago'
}

// eventText names an event in a few words, for the pane's last event.
export function eventText(event, branch) {
  switch (event.kind) {
    case 'push':
      return 'push ' + short(pushedTo(event, branch))
    case 'run.ended':
      return `run #${event.run?.number} ${event.run?.state}`
    case 'review.submitted':
      return 'review ' + (event.review?.state || '').replace('_', ' ')
    case 'message.posted':
      return 'message from ' + who(event)
    case 'delivery.ended':
      return `delivery #${event.delivery?.number} ${event.delivery?.state}`
    case 'run.stalled':
      return `run #${event.run?.number} ${event.action === 'stalled' ? 'can’t start' : 'starts'}`
    case 'delivery.stalled':
      return `delivery #${event.delivery?.number} ${event.action === 'stalled' ? 'can’t start' : 'starts'}`
    case 'task.stalled':
      return `task #${event.task?.number} ${event.action === 'stalled' ? 'can’t start' : 'no longer waits'}`
    case 'branch.status_changed':
      return 'status ' + event.branch?.status
    case 'auto_merge.changed':
      return 'auto-merge ' + (event.action || 'changed')
    default:
      return event.kind
  }
}

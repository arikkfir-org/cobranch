// Cobranch's mod: a band above the prompt with the session's branches, and a pane, opened with /cobranch, with each of
// them in full, the branches that wait for the person and their open issues. It follows the events of each repository
// the session's branches are in, through one read that waits for the next event, to keep both current. A full read
// every 5 minutes is its safety net. It tells Claude nothing and starts no turn: a session waits for events with the
// script of the skill working-in-cobranch, the same way in every session.
//
// The session's branches are the branch checked out in the session's folder, and each branch the session pushed.
// It reads Cobranch through the session's own connection to the plugin's server, with read tools only, and changes
// nothing. In a session on Anthropic's hosted servers, a cloud session, where nothing draws, it follows no events.
//
// What it may call is held to a list by internal/adapters/mcpserver/mod_test.go: $.mcp.connect and $.mcp.call (read
// tools only, each named as a string), $.process.run (git only), $.session.cwd, $.session.id, $.session.info and
// $.session.surfaces, $.clock.every, $.clock.after and $.clock.now, $.command.register, $.ui and $.store.

import { bandLine, pane } from './draw.js'
import { Counter, KINDS, WAIT_SECONDS, backoffMs, eventBranches, eventText, isPush, ownPush } from './live.js'
import { answerOf, cloneOf, latestRuns, openThreads, withETag } from './summary.js'

// PANE is the pane's ID, and the command that opens it.
const PANE = 'cobranch'

// TICK_MS is how often the mod looks at the clone's branch, and reads the pane's Attention or Issues tab while it is
// shown.
const TICK_MS = 15_000

// FULL_READ_MS is how often the mod reads the session's branches in full, for anything an event missed.
const FULL_READ_MS = 300_000

// READ_TIMEOUT_MS is how long the mod waits for a read of events to answer before it gives up on it and reads again:
// the read's own wait and 15 seconds more. A read made just before the network dropped may never answer.
const READ_TIMEOUT_MS = WAIT_SECONDS * 1000 + 15_000

// SESSION_KEY starts the store's key of each session's record: the record of this session is SESSION_KEY and its ID.
const SESSION_KEY = 'session:'

// OWN_KEPT is how many of its own commits a session keeps in its record.
const OWN_KEPT = 200

// RECORD_KEPT_MS is how long the store keeps the record of a session that saved nothing since: 30 days.
const RECORD_KEPT_MS = 30 * 24 * 3_600_000

// SERVERS are the names the plugin's server may go by, in the order tried: its key in the plugin's .mcp.json, then
// the account connector the Claude apps show it as.
const SERVERS = ['cobranch', 'claude.ai cobranch']

// state is what the mod last read, which its drawings show.
const state = {
  // starting is the mod's start once it began: see start.
  starting: null,
  // live is whether the mod follows events: not in a session on Anthropic's hosted servers.
  live: false,
  server: null,
  // lastServer is the server the mod last connected, which it calls again when no server answers connected.
  lastServer: null,
  refusal: '',
  installation: null,
  clone: null,
  cloneRead: false,
  sessionID: '',
  // branches holds each of the session's branches by org/repo/branch.
  branches: new Map(),
  // pushed are the branches the session pushed, { org, repo, branch }, kept in the store.
  pushed: [],
  // follows holds the event reads, one per repository by org/repo.
  follows: new Map(),
  // ownSHAs are the commits the session's clone held when Claude pushed: a push of one puts its branch among the
  // session's.
  ownSHAs: new Set(),
  counter: new Counter(),
  work: blankWork(),
  tab: 'branch',
  // fullReadAt is when the next full read of the session's branches is due, in milliseconds.
  fullReadAt: 0,
  // clock is the timer of tick, and tickedAt when it last ran, in milliseconds.
  clock: null,
  tickedAt: 0,
  reading: false,
  // pending is the read asked for while one ran, { work, branches }, which runs once that one ends.
  pending: null,
}

// blankBranch is a branch's state before any read.
function blankBranch(org, repo, branch) {
  return {
    org, repo, branch, etag: '', value: null, missing: false, error: '', runs: { sha: '', etag: '', list: [] }, environments: { etag: '', list: [] },
    threads: new Map(), updatesCursor: '', lastEvent: null,
  }
}

// blankWork is the viewer's work across their organizations before any read.
function blankWork() {
  return { read: false, me: null, meETag: '', orgsETag: '', orgs: [], attention: new Map(), attentionETags: new Map(), issues: new Map(), issuesETags: new Map() }
}

// keyOf is the key of a repository's branch, or of a repository without branch.
function keyOf(org, repo, branch) {
  return branch === undefined ? org + '/' + repo : org + '/' + repo + '/' + branch
}

export function register(on) {
  on('session.start', async ($, e, next) => {
    // A terminal draws from the start. The Desktop app attaches later, and a session nothing draws for, as with
    // claude -p, never starts the mod.
    if (e.surface) await start($)
    try {
      await $.command.register({ name: PANE, description: 'Show your branches on Cobranch and what waits for you', immediate: true })
    } catch {
      // Another plugin or a built-in holds the name: the band still shows, without the pane's command.
    }
    return next(e)
  })

  on('session.attach', async ($, e, next) => {
    await start($)
    return next(e)
  })

  // /cobranch starts the mod too, but only where something draws: in claude -p it reads once, and follows no events.
  on('command.run', { command: PANE }, async ($) => {
    if (await isDrawing($)) await start($)
    await $.ui.open({ id: PANE, title: 'Cobranch', focus: true, closeOnEscape: true })
    read($, state.tab !== 'branch')
    return {}
  }).catch(async () => ({ text: 'The Cobranch pane could not open.' }))

  on('ui.render', { component: 'AbovePrompt' }, async ($, e, next) => {
    if (e.props.hasSurvey) return next(e)
    const line = bandLine($.ui.resolve(e), await view($))
    return line || next(e)
  })

  on('ui.render', { component: 'Pane' }, async ($, e, next) => {
    if (e.requestId !== PANE) return next(e)
    const onTab = (tab) => {
      state.tab = tab
      $.ui.invalidate('ui.render')
      if (tab !== 'branch') read($, true)
    }
    return pane($.ui.resolve(e), await view($), state.tab, onTab, e.props.placement)
  })

  // Claude's own pushes: the commits its clone holds when it pushes, so that the push's event puts its branch among
  // the session's. Any other git command may move the branch the folder checks out, or its upstream: the mod looks at it after.
  on('tool.call', { tool: 'Bash' }, async ($, e, next) => {
    if (!isPush(e.command)) {
      const result = await next(e)
      if (/\bgit\b/.test(e.command)) nudge($)
      return result
    }
    await noteOwnCommits($)
    await save($)
    const result = await next(e)
    await noteOwnCommits($)
    await save($)
    read($, false)
    return result
  })

  on('turn.complete', async ($, e, next) => {
    if (e.agentId === undefined) nudge($)
    return next(e)
  })
}

// start starts the mod once, when the session first draws somewhere: at its start in a terminal, when the Desktop app
// or another client attaches, or at /cobranch. A session the Mac app paused starts again the same way when it resumes.
// It reads what the store keeps of the session, then, unless the session runs on Anthropic's hosted servers, starts the
// clock and the first read, which starts the event reads.
async function start($) {
  if (!state.starting) state.starting = begin($)
  await state.starting
}

// begin is start's one run.
async function begin($) {
  state.live = !(await isHosted($))
  await restore($)
  if (!state.live) return
  state.fullReadAt = (await $.clock.now()) + FULL_READ_MS
  await startClock($)
  read($, false)
}

// startClock starts tick's clock, in place of the one before, if any. Nothing awaits between the cancel and the new
// clock, so two starts at once leave one clock.
async function startClock($) {
  const now = await $.clock.now()
  if (state.clock) state.clock.cancel()
  state.tickedAt = now
  state.clock = $.clock.every(TICK_MS, () => tick($))
}

// nudge looks at the clone's branch after something that may have moved it: a git command of Claude's, or the end of
// a turn. It also starts the clock again when the clock missed two ticks. The host ends a clock when it refuses one of
// its periods, and in the Mac app the clock was seen not to tick at all.
async function nudge($) {
  if (!state.starting) return
  await state.starting
  if (!state.live) return
  if ((await $.clock.now()) - state.tickedAt > 2 * TICK_MS) await startClock($)
  await checkClone($)
}

// checkClone looks at the branch that the session's folder checks out. When that branch moved, it reads the session's
// branches, and the read follows the events of the new branch's repository. Before any read has reached the
// installation, it only reads.
async function checkClone($) {
  if (!state.installation) {
    read($, false)
    return
  }
  const before = cloneKey()
  state.clone = await findClone($)
  if (cloneKey() !== before) read($, false)
}

// cloneKey is the key of the clone's branch, or '' with no clone.
function cloneKey() {
  return state.clone ? keyOf(state.clone.org, state.clone.repo, state.clone.branch) : ''
}

// isDrawing reports whether a terminal or an app draws the session, which nothing does in claude -p or the SDK.
async function isDrawing($) {
  try {
    return (await $.session.surfaces()).length > 0
  } catch {
    return false
  }
}

// isHosted reports whether the session runs on Anthropic's hosted servers, as a cloud session does.
async function isHosted($) {
  try {
    return (await $.session.info()).isHosted === true
  } catch {
    return false
  }
}

// view is what the drawings show of state.
async function view($) {
  const cards = sessionBranches().map((b) => ({
    clone: { org: b.org, repo: b.repo, branch: b.branch },
    branch: { value: b.value, missing: b.missing, error: b.error },
    runs: b.runs.list,
    threads: b.threads,
    environments: b.environments.list,
    lastEvent: b.lastEvent,
  }))
  const now = await $.clock.now()
  return {
    server: state.server,
    refusal: state.refusal,
    installation: state.installation,
    clone: state.clone,
    cloneRead: state.cloneRead,
    cards,
    work: state.work,
    now,
    counts: state.counter.lastHour(now),
  }
}

// sessionBranches are the states of the session's branches: the clone's first, then those it pushed, once each.
function sessionBranches() {
  const wanted = []
  if (state.clone) wanted.push(state.clone)
  wanted.push(...state.pushed)
  const out = []
  for (const w of wanted) {
    const key = keyOf(w.org, w.repo, w.branch)
    if (out.some((b) => keyOf(b.org, b.repo, b.branch) === key)) continue
    if (!state.branches.has(key)) state.branches.set(key, blankBranch(w.org, w.repo, w.branch))
    out.push(state.branches.get(key))
  }
  return out
}

// isSessionBranch reports whether a repository's branch is one of the session's.
function isSessionBranch(org, repo, branch) {
  return sessionBranches().some((b) => b.org === org && b.repo === repo && b.branch === branch)
}

// restore reads what the store keeps of this session: the branches it pushed, the event reads' cursors and its own
// commits. It also drops the records of sessions that saved nothing for 30 days.
async function restore($) {
  try {
    state.sessionID = await $.session.id()
    const kept = (await $.store.get(SESSION_KEY + state.sessionID)) || {}
    state.pushed = Array.isArray(kept.pushed) ? kept.pushed : []
    for (const [key, cursor] of Object.entries(kept.cursors || {})) {
      const [org, repo] = key.split('/')
      state.follows.set(key, newFollow(org, repo, cursor))
    }
    for (const sha of kept.own?.shas || []) state.ownSHAs.add(sha)
    await dropOldRecords($)
  } catch {
    // Nothing kept, or no store: the session starts from now.
  }
}

// dropOldRecords deletes the records of the sessions that saved nothing for 30 days, so that the store doesn't grow.
async function dropOldRecords($) {
  const now = await $.clock.now()
  for (const key of await $.store.keys()) {
    if (!key.startsWith(SESSION_KEY) || key === SESSION_KEY + state.sessionID) continue
    const kept = await $.store.get(key)
    if (!(kept?.savedAt > now - RECORD_KEPT_MS)) await $.store.delete(key)
  }
}

// save keeps what restore reads.
async function save($) {
  if (!state.sessionID) return
  const cursors = {}
  for (const [key, f] of state.follows) if (f.cursor) cursors[key] = f.cursor
  const own = { shas: [...state.ownSHAs].slice(-OWN_KEPT) }
  try {
    await $.store.set(SESSION_KEY + state.sessionID, { pushed: state.pushed, cursors, own, savedAt: await $.clock.now() })
  } catch {
    // The store refused: the session goes on, and forgets this after a restart.
  }
}

// tick looks at the clone's branch, reads the session's branches in full when that is due, and reads the pane's
// Attention or Issues tab while it is shown. It reads the branches before it asks which panes are shown. So a host that
// never answers that question doesn't stop the branches' reads.
async function tick($) {
  state.tickedAt = await $.clock.now()
  const before = cloneKey()
  if (state.installation) state.clone = await findClone($)
  const moved = cloneKey() !== before
  const full = await fullReadDue($)
  if (full || moved || !state.installation) await read($, false, full || moved)
  let shown = false
  try {
    shown = (await $.ui.panes()).some((p) => p.id === PANE && p.isShown)
  } catch {
    shown = false
  }
  if (shown && state.tab !== 'branch') await read($, true, false)
}

// fullReadDue reports whether the full read of the session's branches is due, 5 minutes after the last, and if so
// moves it 5 minutes on. Both the clock and the event reads ask, so the full read runs while either of them does.
async function fullReadDue($) {
  const now = await $.clock.now()
  if (now < state.fullReadAt) return false
  state.fullReadAt = now + FULL_READ_MS
  return true
}

// read reads the clone and the session's branches, and with withWork the viewer's work too, then redraws; with
// withBranches false, a branch already read isn't read again. A read asked for while one runs follows it, with all
// that the reads asked for meanwhile.
async function read($, withWork, withBranches = true) {
  if (state.reading) {
    const asked = state.pending || { work: false, branches: false }
    state.pending = { work: asked.work || withWork, branches: asked.branches || withBranches }
    return
  }
  state.reading = true
  try {
    let ask = { work: withWork, branches: withBranches }
    for (;;) {
      await readOnce($, ask.work, ask.branches)
      $.ui.invalidate('ui.render')
      if (!state.pending) break
      ask = state.pending
      state.pending = null
    }
  } finally {
    state.reading = false
  }
}

// readOnce connects if the session hasn't yet, then reads the clone, the session's branches and perhaps the viewer's
// work, and follows the events of their repositories. A call that fails drops the connection, to connect again next
// time.
async function readOnce($, withWork, withBranches) {
  try {
    if (!(await connect($))) return
    if (!state.installation) {
      const answer = answerOf(await counted($, await $.mcp.call(state.server, 'get_installation', {})))
      if (answer.error) throw new Error(answer.error.detail)
      state.installation = answer.value
    }
    state.clone = await findClone($)
    state.cloneRead = true
    for (const b of sessionBranches()) if (withBranches || !b.value) await readBranch($, b)
    follow($)
    if (withWork) await readWork($)
  } catch {
    state.server = null
    state.installation = null
  }
}

// counted counts one read, other than one that waits for events, and answers its result.
async function counted($, result) {
  state.counter.add('reads', await $.clock.now())
  return result
}

// connect connects the plugin's server if the session hasn't, and answers whether it is connected; refusal says why
// not. A server that dropped with the network answers as dropped until something dials it again, and a call does: so
// when no server answers connected, the mod calls the one it last had.
async function connect($) {
  if (state.server) return true
  let refusal = ''
  for (const name of SERVERS) {
    const answer = await $.mcp.connect(name)
    if (answer.isConnected) {
      state.server = answer.server
      state.lastServer = answer.server
      state.refusal = ''
      return true
    }
    refusal = refusal || answer.message
  }
  if (state.lastServer) {
    state.server = state.lastServer
    return true
  }
  state.refusal = refusal
  return false
}

// findClone is the repository and branch on the installation that the session's directory checks out, or null.
async function findClone($) {
  const cwd = await $.session.cwd()
  const head = await git($, cwd, ['symbolic-ref', '-q', '--short', 'HEAD'])
  if (!head) return null
  const remotes = await git($, cwd, ['remote', '-v'])
  const upstream = await git($, cwd, ['for-each-ref', '--format=%(upstream:remotename)%09%(upstream:remoteref)', 'refs/heads/' + head])
  return cloneOf(state.installation, head, remotes || '', upstream || '')
}

// noteOwnCommits notes the commits at the tips of the clone's branches as Claude's own.
async function noteOwnCommits($) {
  const cwd = await $.session.cwd()
  const tips = await git($, cwd, ['for-each-ref', '--format=%(objectname)', 'refs/heads'])
  for (const sha of (tips || '').split('\n')) if (sha) state.ownSHAs.add(sha.trim())
}

// git is what a git command run in cwd printed, trimmed, or null when it failed.
async function git($, cwd, args) {
  try {
    const run = await $.process.run(['git', ...args], { cwd, timeoutMs: 5000 })
    return run.exitCode === 0 ? run.stdout.trim() : null
  } catch {
    return null
  }
}

// follow starts an event read for each repository of the session's branches that has none running.
function follow($) {
  if (!state.live) return
  for (const b of sessionBranches()) {
    const key = keyOf(b.org, b.repo)
    if (!state.follows.has(key)) state.follows.set(key, newFollow(b.org, b.repo, ''))
    const f = state.follows.get(key)
    if (!f.started) {
      f.started = true
      $.clock.after(1, () => hold($, key))
    }
  }
}

// newFollow is the event read of a repository, from cursor: the kinds it asks for, and the events of its current page
// it handled already, which a read again from the same cursor skips.
function newFollow(org, repo, cursor) {
  return { org, repo, cursor, kinds: KINDS, handled: new Set(), failures: 0, running: false, started: false }
}

// hold makes one read of a repository's events that waits for the next one, handles what it answers, and starts the
// next read at once. A read that fails, or doesn't answer within READ_TIMEOUT_MS, is tried again after 1, 2, 4 seconds
// and so on, up to 15 seconds; the one that next succeeds reads the session's branches in full first, as a cursor
// older than a day does. When the full read is due, a read that succeeds starts it.
async function hold($, key) {
  const f = state.follows.get(key)
  if (!f || f.running) return
  f.running = true
  let delayMs = 1
  try {
    if (!(await connect($))) throw new Error('Cobranch is not connected')
    const args = { org: f.org, repo: f.repo, kind: f.kinds, limit: 100 }
    if (f.cursor) Object.assign(args, { cursor: f.cursor, waitSeconds: WAIT_SECONDS })
    state.counter.add('waits', await $.clock.now())
    const answer = answerOf(await within($, READ_TIMEOUT_MS, $.mcp.call(state.server, 'list_repository_webhook_events', args)))
    if (answer.error?.status === 403 && f.kinds.includes('message.posted')) {
      // The viewer may not read the repository's issues, and so not its chats' messages: follow the rest.
      f.kinds = f.kinds.filter((kind) => kind !== 'message.posted')
      return
    }
    if (answer.error?.status === 400 && f.kinds.some((kind) => kind.endsWith('.stalled'))) {
      // An installation older than these kinds refuses them: follow the rest, leaving out task.stalled, the newest, first.
      f.kinds = f.kinds.filter((kind) => (f.kinds.includes('task.stalled') ? kind !== 'task.stalled' : !kind.endsWith('.stalled')))
      return
    }
    if (answer.error) throw new Error(answer.error.detail)
    const page = answer.value
    const recovering = f.failures > 0
    const resumed = f.cursor !== ''
    f.failures = 0
    if (recovering || (page.truncated && resumed)) await readRepository($, f)
    for (const event of page.events || []) {
      if (f.handled.has(event.id)) continue
      await onEvent($, f, event)
      f.handled.add(event.id)
    }
    // The cursor moves past the page only once all of it is handled: a read that fails halfway reads it again.
    f.handled.clear()
    f.cursor = page.cursor || f.cursor
    await save($)
    if (await fullReadDue($)) read($, false)
    // The event reads run on whether the clock ticks or not, so each also looks at the clone's branch.
    await checkClone($)
  } catch {
    f.failures += 1
    state.server = null
    delayMs = backoffMs(f.failures)
  } finally {
    f.running = false
    $.ui.invalidate('ui.render')
    $.clock.after(delayMs, () => hold($, key))
  }
}

// within answers what promise answers, or fails once ms pass without an answer. The answer that comes later is dropped.
function within($, ms, promise) {
  return new Promise((resolve, reject) => {
    const timer = $.clock.after(ms, () => reject(new Error('no answer within ' + ms + ' ms')))
    promise.then(
      (value) => {
        timer.cancel()
        resolve(value)
      },
      (error) => {
        timer.cancel()
        reject(error)
      },
    )
  })
}

// readRepository reads the session's branches in a repository in full.
async function readRepository($, f) {
  for (const b of sessionBranches()) if (b.org === f.org && b.repo === f.repo) await readBranch($, b)
}

// onEvent handles one event of a repository: a push of a commit Claude's clone holds puts its branch among the
// session's, and an event on one of the session's branches reads that branch again.
async function onEvent($, f, event) {
  state.counter.add('events', await $.clock.now())
  const names = eventBranches(event)
  if (event.kind === 'push') {
    for (const name of names) {
      if (ownPush(event, name, state.ownSHAs) && !isSessionBranch(f.org, f.repo, name)) {
        state.pushed.push({ org: f.org, repo: f.repo, branch: name })
        await save($)
      }
    }
  }
  for (const name of names) {
    if (!isSessionBranch(f.org, f.repo, name)) continue
    const b = state.branches.get(keyOf(f.org, f.repo, name))
    b.lastEvent = { text: eventText(event, name), at: event.at }
    await readBranch($, b)
  }
  $.ui.invalidate('ui.render')
}

// readBranch reads a branch, then its head's runs, its threads and its environments, each from its last etag or
// cursor.
async function readBranch($, b) {
  const where = { org: b.org, repo: b.repo }
  const answer = answerOf(await counted($, await $.mcp.call(state.server, 'get_branch', withETag({ ...where, branch: b.branch }, b.etag))))
  if (answer.error) {
    b.missing = answer.error.status === 404
    b.error = b.missing ? '' : answer.error.detail
    b.value = null
    b.etag = ''
    return
  }
  if (answer.value) {
    b.value = answer.value
    b.etag = answer.value.etag || ''
    b.missing = false
    b.error = ''
  }
  await readRuns($, where, b)
  await readThreads($, where, b)
  const environments = answerOf(await counted($, await $.mcp.call(state.server, 'list_environments', withETag({ ...where, branch: b.branch }, b.environments.etag))))
  if (environments.value) b.environments = { etag: environments.value.etag || '', list: environments.value.environments || [] }
}

// readRuns reads the runs at the branch's head: each job's latest attempt.
async function readRuns($, where, b) {
  const head = b.value?.head || ''
  if (b.runs.sha !== head) b.runs = { sha: head, etag: '', list: [] }
  if (!head) return
  const listRuns = async (args) => $.mcp.call(state.server, 'list_runs', args)
  const answer = await readPages($, listRuns, { ...where, branch: b.branch, sha: head, limit: 100 }, b.runs.etag, 'runs')
  if (answer) b.runs = { sha: head, etag: answer.etag, list: latestRuns(answer.items) }
}

// readThreads reads the branch's threads once, then follows them by their updates from its cursor; a cursor the server
// no longer takes reads them again.
async function readThreads($, where, b) {
  if (b.updatesCursor) {
    const answer = answerOf(await counted($, await $.mcp.call(state.server, 'list_branch_chat_updates', { ...where, branch: b.branch, updatesCursor: b.updatesCursor })))
    if (answer.value) {
      b.threads = openThreads(b.threads, answer.value.updates || [])
      b.updatesCursor = answer.value.updatesCursor || b.updatesCursor
      return
    }
    b.updatesCursor = ''
  }
  const listThreads = async (args) => $.mcp.call(state.server, 'list_branch_threads', args)
  const answer = await readPages($, listThreads, { ...where, branch: b.branch, limit: 100 }, '', 'threads')
  if (answer) {
    b.threads = openThreads(new Map(), answer.items.map((thread) => ({ thread })))
    // The first page's cursor is the earliest: its updates hold whatever changed while the later pages were read.
    b.updatesCursor = answer.first.updatesCursor || ''
  }
}

// readWork reads who the viewer is, their organizations, and in each the branches that wait for them and their open
// issues.
async function readWork($) {
  const w = state.work
  const me = answerOf(await counted($, await $.mcp.call(state.server, 'whoami', withETag({}, w.meETag))))
  if (me.value) {
    w.me = me.value
    w.meETag = me.value.etag || ''
  }
  const orgs = answerOf(await counted($, await $.mcp.call(state.server, 'list_organizations', withETag({}, w.orgsETag))))
  if (orgs.value) {
    w.orgs = (orgs.value.organizations || []).map((org) => org.slug)
    w.orgsETag = orgs.value.etag || ''
  }
  for (const org of w.orgs) {
    const attention = answerOf(await counted($, await $.mcp.call(state.server, 'list_branches_needing_attention', withETag({ org }, w.attentionETags.get(org)))))
    if (attention.value) {
      w.attention.set(org, attention.value.branches || [])
      w.attentionETags.set(org, attention.value.etag || '')
    }
    if (!w.me) continue
    const listIssues = async (args) => $.mcp.call(state.server, 'list_issues', args)
    const issues = await readPages($, listIssues, { org, filter: myOpenIssues, limit: 100 }, w.issuesETags.get(org), 'issues')
    if (issues) {
      w.issues.set(org, issues.items)
      w.issuesETags.set(org, issues.etag)
    }
  }
  for (const org of [...w.attention.keys()]) {
    if (!w.orgs.includes(org)) {
      w.attention.delete(org)
      w.issues.delete(org)
    }
  }
  w.read = true
}

// myOpenIssues is the filter of the issues assigned to the viewer that are still open, which the pane lists.
const myOpenIssues = {
  conditions: [
    { property: 'assignee', operator: 'is', values: ['me'] },
    { property: 'status', operator: 'none_of', values: ['delivered', 'canceled', 'duplicate'] },
  ],
}

// readPages reads a list from its first page, with etag, through its last: null when the first page is still what etag
// names or a page fails, otherwise the first page's answer, the entries under key of every page, and the etag to read
// it from next time. That is the first page's only when it was the last: a list's etag covers its first page alone, so
// a longer list is read in full each time. listPage calls the list's tool with its arguments; each call is counted.
async function readPages($, listPage, args, etag, key) {
  const page = async (pageArgs) => answerOf(await counted($, await listPage(pageArgs)))
  const first = await page(withETag(args, etag))
  if (!first.value) return null
  const items = [...(first.value[key] || [])]
  let cursor = first.value.nextCursor || ''
  const next = cursor ? '' : first.value.etag || ''
  while (cursor) {
    const more = await page({ ...args, cursor })
    if (!more.value) return null
    items.push(...(more.value[key] || []))
    cursor = more.value.nextCursor || ''
  }
  return { first: first.value, items, etag: next }
}

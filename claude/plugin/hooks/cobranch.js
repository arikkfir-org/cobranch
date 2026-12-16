// Cobranch's mod: a band above the prompt with the state of the branch the session's clone is on, and a pane, opened
// with /cobranch, with that branch in full, the branches that wait for the person and their open issues. It reads
// Cobranch through the session's own connection to the plugin's server, with read tools only, and never acts.
//
// What it may call is held to a list by internal/adapters/mcpserver/mod_test.go: $.mcp.connect and $.mcp.call (read
// tools only, each named as a string), $.process.run (git only), $.session.cwd, $.clock.every, $.command.register,
// $.ui and $.store.

import { bandLine, pane } from './draw.js'
import { answerOf, cloneOf, latestRuns, openThreads, withETag } from './summary.js'

// PANE is the pane's ID, and the command that opens it.
const PANE = 'cobranch'

// TICK_MS is how often the pane, while shown, reads again; the band reads every BAND_TICKS ticks, once a minute.
const TICK_MS = 15_000
const BAND_TICKS = 4

// SERVERS are the names the plugin's server may go by, in the order tried: its key in the plugin's .mcp.json, then
// the account connector the Claude apps show it as.
const SERVERS = ['cobranch', 'claude.ai cobranch']

// state is what the mod last read, which its drawings show.
const state = {
  server: null,
  refusal: '',
  installation: null,
  clone: null,
  cloneRead: false,
  branch: blankBranch(null),
  work: blankWork(),
  tab: 'branch',
  ticks: 0,
  reading: false,
  pending: null,
}

// blankBranch is a branch's state before any read: key names the repository and branch it is of.
function blankBranch(key) {
  return { key, etag: '', value: null, missing: false, error: '', runs: { sha: '', etag: '', list: [] }, environments: { etag: '', list: [] }, threads: new Map(), updatesCursor: '' }
}

// blankWork is the viewer's work across their organizations before any read.
function blankWork() {
  return { read: false, me: null, meETag: '', orgsETag: '', orgs: [], attention: new Map(), attentionETags: new Map(), issues: new Map(), issuesETags: new Map() }
}

export function register(on) {
  on('session.start', async ($, e, next) => {
    // Without a surface (claude -p, the SDK) nothing draws, so nothing reads.
    if (e.surface) {
      $.clock.every(TICK_MS, () => tick($))
      read($, false)
    }
    try {
      await $.command.register({ name: PANE, description: 'Show your branch on Cobranch and what waits for you', immediate: true })
    } catch {
      // Another plugin or a built-in holds the name: the band still shows, without the pane's command.
    }
    return next(e)
  })

  on('command.run', { command: PANE }, async ($) => {
    await $.ui.open({ id: PANE, title: 'Cobranch', focus: true, closeOnEscape: true })
    read($, true)
    return {}
  }).catch(async () => ({ text: 'The Cobranch pane could not open.' }))

  on('ui.render', { component: 'AbovePrompt' }, async ($, e, next) => {
    if (e.props.hasSurvey) return next(e)
    const line = bandLine($.ui.resolve(e), view())
    return line || next(e)
  })

  on('ui.render', { component: 'Pane' }, async ($, e, next) => {
    if (e.requestId !== PANE) return next(e)
    const onTab = (tab) => {
      state.tab = tab
      $.ui.invalidate('ui.render')
    }
    return pane($.ui.resolve(e), view(), state.tab, onTab, e.props.placement)
  })
}

// view is what the drawings show of state.
function view() {
  const branch = state.branch
  return {
    server: state.server,
    refusal: state.refusal,
    installation: state.installation,
    clone: state.clone,
    cloneRead: state.cloneRead,
    branch: { value: branch.value, missing: branch.missing, error: branch.error },
    runs: branch.runs.list,
    threads: branch.threads,
    environments: branch.environments.list,
    work: state.work,
  }
}

// tick reads again on the clock: everything while the pane is shown, the branch alone once a minute otherwise.
async function tick($) {
  state.ticks += 1
  let shown = false
  try {
    shown = (await $.ui.panes()).some((pane) => pane.id === PANE && pane.isShown)
  } catch {
    shown = false
  }
  if (shown || state.ticks % BAND_TICKS === 0) await read($, shown)
}

// read reads the clone and its branch, and with withWork the viewer's work too, then redraws. A read asked for while
// one runs follows it, so a pane opened mid-read still gets the viewer's work.
async function read($, withWork) {
  if (state.reading) {
    state.pending = state.pending === 'work' || withWork ? 'work' : 'branch'
    return
  }
  state.reading = true
  try {
    let work = withWork
    for (;;) {
      await readOnce($, work)
      $.ui.invalidate('ui.render')
      if (!state.pending) break
      work = state.pending === 'work'
      state.pending = null
    }
  } finally {
    state.reading = false
  }
}

// readOnce connects if the session hasn't yet, then reads the clone, its branch and perhaps the viewer's work. A call
// that fails drops the connection, to connect again next time.
async function readOnce($, withWork) {
  try {
    if (!(await connect($))) return
    if (!state.installation) {
      const answer = answerOf(await $.mcp.call(state.server, 'get_installation', {}))
      if (answer.error) throw new Error(answer.error.detail)
      state.installation = answer.value
    }
    state.clone = await findClone($)
    state.cloneRead = true
    await readBranch($)
    if (withWork) await readWork($)
  } catch {
    state.server = null
    state.installation = null
  }
}

// connect connects the plugin's server if the session hasn't, and answers whether it is connected; refusal says why
// not.
async function connect($) {
  if (state.server) return true
  let refusal = ''
  for (const name of SERVERS) {
    const answer = await $.mcp.connect(name)
    if (answer.isConnected) {
      state.server = answer.server
      state.refusal = ''
      return true
    }
    refusal = refusal || answer.message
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

// git is what a git command run in cwd printed, trimmed, or null when it failed.
async function git($, cwd, args) {
  try {
    const run = await $.process.run(['git', ...args], { cwd, timeoutMs: 5000 })
    return run.exitCode === 0 ? run.stdout.trim() : null
  } catch {
    return null
  }
}

// readBranch reads the clone's branch, then its head's runs, its threads and its environments, each from its last
// etag or cursor.
async function readBranch($) {
  const clone = state.clone
  const key = clone ? clone.org + '/' + clone.repo + '/' + clone.branch : null
  if (state.branch.key !== key) state.branch = blankBranch(key)
  if (!clone) return
  const b = state.branch
  const where = { org: clone.org, repo: clone.repo }
  const answer = answerOf(await $.mcp.call(state.server, 'get_branch', withETag({ ...where, branch: clone.branch }, b.etag)))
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
  await readRuns($, where, clone.branch, b)
  await readThreads($, where, clone.branch, b)
  const environments = answerOf(await $.mcp.call(state.server, 'list_environments', withETag({ ...where, branch: clone.branch }, b.environments.etag)))
  if (environments.value) b.environments = { etag: environments.value.etag || '', list: environments.value.environments || [] }
}

// readRuns reads the runs at the branch's head: each job's latest attempt.
async function readRuns($, where, branch, b) {
  const head = b.value?.head || ''
  if (b.runs.sha !== head) b.runs = { sha: head, etag: '', list: [] }
  if (!head) return
  const call = (args) => $.mcp.call(state.server, 'list_runs', args)
  const answer = await readPages(call, { ...where, branch, sha: head, limit: 100 }, b.runs.etag, 'runs')
  if (answer) b.runs = { sha: head, etag: answer.etag, list: latestRuns(answer.items) }
}

// readThreads reads the branch's threads once, then follows them by their updates from its cursor; a cursor the server
// no longer takes reads them again.
async function readThreads($, where, branch, b) {
  if (b.updatesCursor) {
    const answer = answerOf(await $.mcp.call(state.server, 'list_branch_chat_updates', { ...where, branch, updatesCursor: b.updatesCursor }))
    if (answer.value) {
      b.threads = openThreads(b.threads, answer.value.updates || [])
      b.updatesCursor = answer.value.updatesCursor || b.updatesCursor
      return
    }
    b.updatesCursor = ''
  }
  const call = (args) => $.mcp.call(state.server, 'list_branch_threads', args)
  const answer = await readPages(call, { ...where, branch, limit: 100 }, '', 'threads')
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
  const me = answerOf(await $.mcp.call(state.server, 'whoami', withETag({}, w.meETag)))
  if (me.value) {
    w.me = me.value
    w.meETag = me.value.etag || ''
  }
  const orgs = answerOf(await $.mcp.call(state.server, 'list_organizations', withETag({}, w.orgsETag)))
  if (orgs.value) {
    w.orgs = (orgs.value.organizations || []).map((org) => org.slug)
    w.orgsETag = orgs.value.etag || ''
  }
  for (const org of w.orgs) {
    const attention = answerOf(await $.mcp.call(state.server, 'list_branches_needing_attention', withETag({ org }, w.attentionETags.get(org))))
    if (attention.value) {
      w.attention.set(org, attention.value.branches || [])
      w.attentionETags.set(org, attention.value.etag || '')
    }
    if (!w.me) continue
    const call = (args) => $.mcp.call(state.server, 'list_issues', args)
    const issues = await readPages(call, { org, assignee: w.me.id, limit: 100 }, w.issuesETags.get(org), 'issues')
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

// readPages reads a list from its first page, with etag, through its last: null when the first page is still what etag
// names or a page fails, otherwise the first page's answer, the entries under key of every page, and the etag to read
// it from next time. That is the first page's only when it was the last: a list's etag covers its first page alone, so
// a longer list is read in full each time. call calls the list's tool with its arguments.
async function readPages(call, args, etag, key) {
  const first = answerOf(await call(withETag(args, etag)))
  if (!first.value) return null
  const items = [...(first.value[key] || [])]
  let cursor = first.value.nextCursor || ''
  const next = cursor ? '' : first.value.etag || ''
  while (cursor) {
    const page = answerOf(await call({ ...args, cursor }))
    if (!page.value) return null
    items.push(...(page.value[key] || []))
    cursor = page.value.nextCursor || ''
  }
  return { first: first.value, items, etag: next }
}

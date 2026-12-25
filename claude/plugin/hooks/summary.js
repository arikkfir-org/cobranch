// What the mod makes of Cobranch's answers and of a clone's Git remotes: plain functions, without the mods API, that
// cobranch.js calls and its tests check.

// answerOf is what a tool's result says: { value } with the REST API's answer, its etag among its properties;
// { unchanged: true } when it is still what ifNoneMatch named; or { error } with the API's problem.
export function answerOf(result) {
  const text = (result.content || []).filter((block) => block.type === 'text').map((block) => block.text).join('')
  let body = result.structuredContent
  if (body === undefined) {
    try {
      body = JSON.parse(text)
    } catch {
      body = undefined
    }
  }
  if (result.isError) {
    const problem = body && typeof body === 'object' ? body : {}
    return { error: { status: problem.status || 0, detail: problem.detail || problem.title || text } }
  }
  if (body && body.unchanged === true) return { unchanged: true }
  return { value: body && typeof body === 'object' ? body : {} }
}

// withETag is args with ifNoneMatch set to etag, so that an unchanged answer costs a small one; args as they are
// without an etag.
export function withETag(args, etag) {
  return etag ? { ...args, ifNoneMatch: etag } : args
}

// cloneOf is the repository on the installation, and the branch on it, that a clone's checkout follows: its upstream's,
// when that is on the installation, otherwise the branch of head's name on the first remote that is (origin first).
// remotes is `git remote -v`, upstream `%(upstream:remotename)\t%(upstream:remoteref)` of head; null off the
// installation.
export function cloneOf(installation, head, remotes, upstream) {
  if (!installation || !head) return null
  const urls = new Map()
  for (const line of remotes.split('\n')) {
    const [name, rest] = line.split('\t')
    if (name && rest && rest.endsWith(' (fetch)')) urls.set(name, rest.slice(0, -' (fetch)'.length))
  }
  const [remoteName, remoteRef] = upstream.split('\t')
  if (remoteName && remoteRef && remoteRef.startsWith('refs/heads/') && urls.has(remoteName)) {
    const repository = repositoryOf(installation, urls.get(remoteName))
    if (repository) return { ...repository, branch: remoteRef.slice('refs/heads/'.length) }
  }
  const names = [...urls.keys()].sort((a, b) => (a === 'origin' ? -1 : b === 'origin' ? 1 : 0))
  for (const name of names) {
    const repository = repositoryOf(installation, urls.get(name))
    if (repository) return { ...repository, branch: head }
  }
  return null
}

// repositoryOf is the organization and repository a Git remote's URL names on the installation, over HTTPS under its
// gitURL or over SSH at its gitSSHURL's host (as an ssh:// URL, or as user@host:path on port 22); null otherwise.
export function repositoryOf(installation, remote) {
  const https = parse(installation.gitURL)
  const ssh = parse(installation.gitSSHURL)
  const scp = /^(?:[^@/]+@)?([^:/]+):(?!\/)(.+)$/.exec(remote)
  if (scp && !remote.includes('://')) {
    return ssh && !sshPort(ssh) && scp[1].toLowerCase() === ssh.hostname.toLowerCase() ? pathOf(scp[2]) : null
  }
  const url = parse(remote)
  if (!url) return null
  if (https && url.protocol === https.protocol && url.host.toLowerCase() === https.host.toLowerCase()) {
    const prefix = https.pathname.replace(/\/+$/, '') + '/'
    return url.pathname.startsWith(prefix) ? pathOf(url.pathname.slice(prefix.length)) : null
  }
  if (ssh && url.protocol === 'ssh:' && url.hostname.toLowerCase() === ssh.hostname.toLowerCase() && sshPort(url) === sshPort(ssh)) {
    return pathOf(url.pathname.replace(/^\//, ''))
  }
  return null
}

// sshPort is an ssh:// URL's port, empty for SSH's own, 22: URL keeps a port that ssh:// names, even 22, where it drops
// https://'s 443.
function sshPort(url) {
  return url.port === '22' ? '' : url.port
}

// parse is text as a URL, or null when it is none.
function parse(text) {
  if (!text) return null
  try {
    return new URL(text)
  } catch {
    return null
  }
}

// pathOf is the organization and repository of a remote's path under the installation: two segments, the second
// perhaps ending in .git.
function pathOf(path) {
  const segments = path.replace(/\/+$/, '').split('/')
  if (segments.length !== 2 || !segments[0] || !segments[1]) return null
  try {
    return { org: decodeURIComponent(segments[0]), repo: decodeURIComponent(segments[1].replace(/\.git$/, '')) }
  } catch {
    return null
  }
}

// latestRuns are a commit's runs as they stand: each job's latest attempt, a re-run standing for the runs before it.
export function latestRuns(runs) {
  const latest = new Map()
  for (const run of runs) {
    const job = run.definition?.name || run.job?.displayName || String(run.number)
    const known = latest.get(job)
    if (!known || run.attempt > known.attempt || (run.attempt === known.attempt && run.number > known.number)) latest.set(job, run)
  }
  return [...latest.values()].sort((a, b) => jobName(a).localeCompare(jobName(b)))
}

// jobName is the name of the job a run runs.
export function jobName(run) {
  return run.definition?.name || run.job?.displayName || '#' + run.number
}

// runsPart is the band's word on a branch's runs, as spans: how many of its head's jobs succeeded of how many, then
// each that failed; null without runs. The count is green only when every job succeeded: a cancelled one leaves it
// subtle.
export function runsPart(runs) {
  if (!runs.length) return null
  const succeeded = runs.filter((run) => run.state === 'succeeded').length
  const failed = runs.filter((run) => run.state === 'failed')
  const pending = runs.some((run) => ['waiting', 'queued', 'running'].includes(run.state))
  const color = failed.length ? 'error' : pending ? 'warning' : succeeded === runs.length ? 'success' : 'subtle'
  const count = { text: 'runs ' + succeeded + '/' + runs.length, color }
  return failed.length ? [count, { text: ' ✗ ' + failed.map(jobName).join(', '), color: 'error' }] : [count]
}

// reviewPart is the band's word on where a branch stands as a request to merge: merged; changes a required reviewer
// asked for; approvals short of what its base requires; a required reviewer not yet approving; then its status, a
// Ready branch in its base's merge queue saying so.
export function reviewPart(branch) {
  const checks = branch.checks || []
  const approvals = checks.find((check) => check.kind === 'approvals')
  const reviewers = checks.filter((check) => check.kind === 'reviewer' && !check.met)
  if (branch.status === 'merged') return { text: 'merged', color: 'merged' }
  if (reviewers.some((check) => check.reviewerState === 'changes_requested')) return { text: 'changes requested', color: 'error' }
  if (approvals && !approvals.met) return { text: 'approvals ' + (approvals.count || 0) + '/' + approvals.required, color: 'warning' }
  if (reviewers.length) return { text: 'waiting for ' + reviewers[0].name, color: 'warning' }
  if (branch.status === 'ready') return { text: branch.autoMerge && branch.autoMerge.queue ? 'in the merge queue' : 'ready to merge', color: 'success' }
  if (branch.status === 'empty') return { text: 'nothing to merge', color: 'subtle' }
  if (branch.status === 'blocked') return { text: 'blocked', color: 'error' }
  if (approvals) return { text: 'approved', color: 'success' }
  return null
}

// threadsPart is the band's word on a branch's open threads; null without any.
export function threadsPart(threads) {
  const open = [...threads.values()].filter((thread) => thread.open).length
  return open ? { text: open + (open === 1 ? ' thread' : ' threads'), color: 'warning' } : null
}

// deliveryPart is the band's word on a branch's environments: a delivery that failed, one under way, all of them at
// its head, or not; null without environments.
export function deliveryPart(environments, head) {
  if (!environments.length) return null
  const deliveries = environments.map((environment) => environment.latestDelivery).filter(Boolean)
  if (deliveries.some((delivery) => delivery.state === 'failed')) return { text: 'delivery failed', color: 'error' }
  if (deliveries.some((delivery) => deliveryUnderWay(delivery))) return { text: 'delivering', color: 'warning' }
  const delivered = environments.every((environment) => environment.latestDelivery?.state === 'succeeded' && environment.latestDelivery.sha === head)
  return delivered ? { text: 'delivered', color: 'success' } : { text: 'not delivered', color: 'subtle' }
}

// deliveryUnderWay reports whether a delivery has yet to end.
export function deliveryUnderWay(delivery) {
  return ['waiting', 'queued', 'rendering', 'applying', 'deleting'].includes(delivery.state)
}

// openThreads applies a page of a branch's threads, or updates to them in order, to threads: each thread's ID to
// whether it is open, what its first message says, who started it and that message's ID. An update brings the
// message it changed, the first one's edit or deletion too; a page brings each thread's messages.
export function openThreads(threads, changed) {
  const next = new Map(threads)
  for (const { thread, message } of changed) {
    if (!thread?.id) continue
    const known = next.get(thread.id)
    const listed = thread.messages?.[0]
    const first = listed || (message && (!known?.first || message.id === known.first) ? message : null)
    next.set(thread.id, {
      open: !thread.resolvedAt,
      text: first ? firstLine(first.body) : known?.text || '',
      by: thread.startedBy?.displayName || known?.by || '',
      first: first ? first.id || '' : known?.first || '',
    })
  }
  return next
}

// firstLine is a message's first line of text, without Markdown's leading marks.
function firstLine(body) {
  const line = (body || '').split('\n').find((text) => text.trim()) || ''
  return line.replace(/^\s*(?:[#>*-]+\s*)+/, '').trim()
}

// pageURLs are where the Console shows a repository's pages, under its consoleURL; their functions answer null
// without one.
export function pageURLs(consoleURL, org, repo) {
  const root = consoleURL ? consoleURL.replace(/\/+$/, '') + '/' + encodeURIComponent(org) : null
  const at = (path) => (root ? root + path : null)
  const repository = '/' + encodeURIComponent(repo)
  return {
    branch: (name) => at(repository + '/branches/' + name.split('/').map(encodeURIComponent).join('/')),
    run: (number) => at(repository + '/runs/' + number),
    environment: (id) => at(repository + '/environments/' + id),
    issue: (identifier) => at('/issues/' + encodeURIComponent(identifier)),
  }
}

// runMark is a run's state as one mark.
export function runMark(run) {
  return { succeeded: { text: '✓', color: 'success' }, failed: { text: '✗', color: 'error' }, cancelled: { text: '–', color: 'subtle' } }[run.state] ||
    { text: '…', color: 'warning' }
}

// needText says why a branch needs the viewer, as its need says.
export function needText(need) {
  return { fix: 'blocked, yours to fix', review: 'waiting for your review', merge: 'yours to merge', watch: 'yours, being checked' }[need] || need
}

// issueStatusText is an issue's status in words.
export function issueStatusText(status) {
  return { backlog: 'backlog', todo: 'to do', in_progress: 'in progress', blocked: 'blocked', in_review: 'in review', merged: 'merged' }[status] || status
}

// subjectMark is a piece of inline Markdown in an issue's subject line, as the Console reads it: a backslash's escape,
// code, bold, strikethrough, italic, or a link.
const subjectMark = new RegExp([
  /\\([\\`*_~[\]()])/.source,
  /`([^`]+)`/.source,
  /\*\*(\S(?:.*?\S)?)\*\*/.source,
  /__(\S(?:.*?\S)?)__/.source,
  /~~(\S(?:.*?\S)?)~~/.source,
  /\*(\S(?:.*?\S)?)\*/.source,
  /(?<![\p{L}\p{N}_])_(\S(?:.*?\S)?)_(?![\p{L}\p{N}_])/.source,
  /\[([^\]]+)\]\([^()\s]*\)/.source,
].join('|'), 'gu')

// subjectText is an issue's subject line in its words alone, without the marks of its inline Markdown, as the Console
// shows it in a tooltip: a terminal draws no Markdown.
export function subjectText(title) {
  return title.replace(subjectMark, (_, escaped, code, ...marked) =>
    escaped ?? code ?? subjectText(marked.slice(0, 6).find((m) => m !== undefined)))
}

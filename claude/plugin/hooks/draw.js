// What the mod draws, from what it last read: the band's one line, and the pane's tabs. Plain functions over the
// elements a ui.render hook resolved (ui) and the mod's view of Cobranch, without the mods API.

import {
  deliveryPart,
  deliveryUnderWay,
  issueStateText,
  jobName,
  needText,
  pageURLs,
  reviewPart,
  runMark,
  runsPart,
  threadsPart,
} from './summary.js'

// TABS are the pane's tabs, in order, with the digit that opens each.
export const TABS = [
  { id: 'branch', label: 'Branch', hotkey: '1' },
  { id: 'attention', label: 'Attention', hotkey: '2' },
  { id: 'issues', label: 'Issues', hotkey: '3' },
]

// bandLine is the band's one line for the clone the session is in: its repository, its branch linked to its page,
// then the branch's runs, review, open threads and delivery, each as far as it has been read; null outside a clone.
export function bandLine(ui, view) {
  const { clone } = view
  if (!view.server || !clone) return null
  const urls = pageURLs(view.installation?.consoleURL, clone.org, clone.repo)
  const parts = [[{ text: clone.repo, color: 'subtle' }], [link(ui, urls.branch(clone.branch), clone.branch)]]
  if (view.branch.missing) {
    parts.push([{ text: 'not on Cobranch', color: 'subtle' }])
  } else if (view.branch.value) {
    const head = view.branch.value.head
    for (const part of [runsPart(view.runs), reviewPart(view.branch.value), threadsPart(view.threads), deliveryPart(view.environments, head)]) {
      if (part) parts.push(Array.isArray(part) ? part : [part])
    }
  }
  const children = []
  parts.forEach((spans, at) => {
    if (at > 0) children.push(ui.Text({ dimColor: true, children: [' · '] }))
    for (const span of spans) children.push(styled(ui, span))
  })
  return ui.Text({ wrap: 'truncate-end', children: [' ', ...children] })
}

// pane is the pane's whole body: the tabs, a blank line, and the open tab; onTab opens another. Where the desktop app
// shrank the pane to a widget, it is the band's line alone.
export function pane(ui, view, tab, onTab, placement) {
  if (placement === 'widget') {
    return bandLine(ui, view) || ui.Text({ dimColor: true, children: [view.server ? 'Not in a clone of a Cobranch repository' : 'Cobranch is not connected'] })
  }
  const tabs = ui.Box({
    flexDirection: 'row',
    columnGap: 3,
    children: TABS.map((t) =>
      ui.Button({ key: 'tab-' + t.id, label: t.label, hotkey: t.hotkey, plain: true, dimColor: tab !== t.id, onPress: () => onTab(t.id) }),
    ),
  })
  return ui.Box({ flexDirection: 'column', children: [tabs, ui.Text({ children: [' '] }), ...body(ui, view, tab)] })
}

// body is what the open tab shows, or why there is nothing to show.
function body(ui, view, tab) {
  if (!view.server) {
    return view.refusal ? [note(ui, 'Cobranch is not connected: ' + view.refusal)] : [note(ui, 'Connecting to Cobranch…')]
  }
  if (tab === 'attention') return attention(ui, view)
  if (tab === 'issues') return issues(ui, view)
  return branchTab(ui, view)
}

// branchTab is the session's branch in full: its review, then each run of its head, each open thread and each
// environment, a row each linked to its page.
function branchTab(ui, view) {
  const { clone, branch } = view
  if (!clone) return [note(ui, view.cloneRead ? 'This directory is not a clone of a repository on Cobranch.' : 'Reading the clone…')]
  const urls = pageURLs(view.installation?.consoleURL, clone.org, clone.repo)
  const title = row(ui, [link(ui, urls.branch(clone.branch), clone.org + '/' + clone.repo + ' · ' + clone.branch)])
  if (branch.missing) return [title, note(ui, clone.branch + ' is not on Cobranch: push it to see its runs, review and delivery.')]
  if (branch.error) return [title, note(ui, 'Cobranch did not answer: ' + branch.error)]
  if (!branch.value) return [title, note(ui, 'Reading the branch…')]
  const head = branch.value.head
  const review = reviewPart(branch.value)
  const rows = [title]
  if (review) rows.push(row(ui, [{ text: 'Review ', weight: 'bold' }, review]))
  rows.push(heading(ui, 'Runs'))
  if (!view.runs.length) rows.push(note(ui, 'No runs at its head.'))
  for (const run of view.runs) {
    rows.push(row(ui, [runMark(run), ' ', link(ui, urls.run(run.number), jobName(run)), { text: ' #' + run.number + ' ' + run.state, color: 'subtle' }]))
  }
  const open = [...view.threads.values()].filter((thread) => thread.open)
  rows.push(heading(ui, 'Threads'))
  if (!open.length) rows.push(note(ui, 'No open threads.'))
  for (const thread of open) {
    rows.push(row(ui, [{ text: (thread.by || 'Someone') + ': ', color: 'subtle' }, link(ui, urls.branch(clone.branch), thread.text || 'a thread')]))
  }
  if (view.environments.length) {
    rows.push(heading(ui, 'Delivery'))
    for (const environment of view.environments) {
      rows.push(row(ui, [link(ui, urls.environment(environment.id), environment.target?.displayName || 'environment'), { text: ' ' + deliveryText(environment, head), color: 'subtle' }]))
    }
  }
  return rows
}

// deliveryText says where an environment's newest delivery stands against the branch's head.
function deliveryText(environment, head) {
  const delivery = environment.latestDelivery
  if (!delivery) return 'no delivery yet'
  const text = '#' + delivery.number + ' ' + delivery.state
  return delivery.sha && delivery.sha !== head && !deliveryUnderWay(delivery) ? text + ', of an earlier head' : text
}

// attention is each branch that waits for the viewer, in every organization they belong to, linked to its page.
function attention(ui, view) {
  if (!view.work.read) return [note(ui, 'Reading what waits for you…')]
  const rows = []
  for (const [org, list] of view.work.attention) {
    for (const item of list) {
      const urls = pageURLs(view.installation?.consoleURL, org, item.repository)
      rows.push(row(ui, [link(ui, urls.branch(item.branch.name), org + '/' + item.repository + ' · ' + item.branch.name), { text: ' ' + needText(item.need), color: 'subtle' }]))
    }
  }
  return rows.length ? rows : [note(ui, 'Nothing waits for you.')]
}

// issues is each open issue assigned to the viewer, in every organization they belong to, linked to its page.
function issues(ui, view) {
  if (!view.work.read) return [note(ui, 'Reading your issues…')]
  const rows = []
  for (const [org, list] of view.work.issues) {
    for (const issue of list) {
      const url = pageURLs(view.installation?.consoleURL, org, '').issue(issue.identifier)
      rows.push(row(ui, [link(ui, url, issue.identifier), ' ' + issue.title, { text: ' ' + issueStateText(issue.state), color: 'subtle' }]))
    }
  }
  return rows.length ? rows : [note(ui, 'No open issues are assigned to you.')]
}

// row is one line of spans, cut at the pane's edge.
function row(ui, spans) {
  return ui.Text({ wrap: 'truncate-end', children: spans.map((span) => styled(ui, span)) })
}

// styled is a span as an element: { text, color, weight } as a Text of that colour and weight, and a string or an
// element as it is.
function styled(ui, span) {
  if (typeof span !== 'object' || span.text === undefined) return span
  const props = { children: [span.text] }
  if (span.color) props.color = span.color
  if (span.weight) props.weight = span.weight
  return ui.Text(props)
}

// heading names a group of rows.
function heading(ui, text) {
  return ui.Text({ weight: 'bold', children: [text] })
}

// note is a dim line that says why a tab shows nothing more.
function note(ui, text) {
  return ui.Text({ dimColor: true, wrap: 'wrap', children: [text] })
}

// link is label linked to url, or label alone without one.
function link(ui, url, label) {
  return url ? ui.Link({ href: url, label }) : label
}

// Static, theme-aware SVG diagrams in Cobranch's look. Every colour comes from a CSS class that the page styles
// with Cobranch's tokens (components.css), so one SVG reads in light and dark. No dependencies.
//
//   flow({nodes, edges, groups, width})  boxes, stores, decisions, states, entities and their connectors
//   seq({actors, steps, width, number})  sequence diagrams: messages, self-calls, notes, alt/loop frames
//
// Coordinates are SVG units in a viewBox `width` wide (760 by default); the page scales the drawing to its column.

const esc = s => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

// The tones a part may take, each a class of components.css. toneOf is t when it is one, and '' for any other value,
// so that a spec's tone only ever names a known class.
const tones = ['accent', 'ai', 'danger', 'ink', 'muted', 'plain', 'success', 'surface', 'warning'];
const toneOf = t => (tones.includes(t) ? t : '');

// Approximate advance widths, in SVG units per character, for Inter and JetBrains Mono.
function textWidth(s, size = 13, { bold = false, mono = false } = {}) {
  if (mono) return String(s).length * size * 0.6;
  let w = 0;
  for (const ch of String(s)) {
    if ('il.,:;|!\'`'.includes(ch)) w += 0.28;
    else if ('ftjr()[]/-'.includes(ch)) w += 0.36;
    else if (ch === ' ') w += 0.27;
    else if ('mwMW@'.includes(ch)) w += 0.86;
    else if (ch >= 'A' && ch <= 'Z') w += 0.66;
    else if (ch >= '0' && ch <= '9') w += 0.58;
    else w += 0.56;
  }
  return w * size * (bold ? 1.06 : 1);
}

// Greedy word wrap to a width.
function wrap(s, max, size = 11.5, opts = {}) {
  const out = [];
  for (const para of String(s).split('\n')) {
    let line = '';
    for (const word of para.split(' ')) {
      const next = line ? line + ' ' + word : word;
      if (line && textWidth(next, size, opts) > max) { out.push(line); line = word; } else line = next;
    }
    out.push(line);
  }
  return out;
}

let uid = 0;

// Text helper: `t` may carry `code` spans written as `backticks`, drawn in mono.
function text(x, y, s, cls, anchor = 'middle') {
  const parts = String(s).split('`');
  const body = parts.map((p, i) => (i % 2 ? `<tspan class="mono">${esc(p)}</tspan>` : esc(p))).join('');
  return `<text x="${r(x)}" y="${r(y)}" text-anchor="${esc(anchor)}" class="${esc(cls)}">${body}</text>`;
}
const r = n => Math.round(n * 10) / 10;
const plain = s => String(s).replace(/`/g, '');

// ---------------------------------------------------------------------------------------------------------------
// Flow: boxes and connectors

const SIZES = { title: 13, body: 11.5, label: 11.5, group: 11.5 };
const LINE = 16;

function measureNode(n) {
  const titleOpts = { bold: true, mono: n.kind === 'entity' };
  const tw = n.title ? textWidth(plain(n.title), n.kind === 'entity' ? 12 : SIZES.title, titleOpts) : 0;
  const bodyMono = n.kind === 'entity' || n.mono;
  const lw = Math.max(0, ...(n.lines || []).map(l => textWidth(plain(l), bodyMono ? 11 : SIZES.body, { mono: bodyMono })));
  if (n.kind === 'start' || n.kind === 'end') { n.w = n.w || 18; n.h = n.h || 18; return n; }
  if (n.kind === 'decision') {
    const lines = n.lines || [];
    n.w = n.w || Math.max(tw, lw) * 1.5 + 40;
    n.h = n.h || Math.max(64, 30 + (lines.length + (n.title ? 1 : 0)) * 15 * 1.25);
    return n;
  }
  n.w = n.w || Math.ceil(Math.max(tw, lw) + 28);
  const lines = (n.lines || []).length;
  if (n.kind === 'entity') n.h = n.h || 34 + lines * 15 + 8;
  else if (n.kind === 'state') n.h = n.h || (lines ? 30 + lines * LINE : 34);
  else n.h = n.h || (n.title ? 40 : 24) + lines * LINE - (lines ? 4 : 0) + (n.kind === 'store' ? 10 : 0);
  return n;
}

function nodeSvg(n) {
  const { x, y, w, h } = n;
  const cx = x + w / 2;
  const tone = toneOf(n.tone) && ` tone-${n.tone}`;
  const dashed = n.dashed ? ' dashed' : '';
  let shape = '', body = '';
  if (n.kind === 'start') return `<circle cx="${r(cx)}" cy="${r(y + h / 2)}" r="${w / 2 - 2}" class="dot"/>`;
  if (n.kind === 'end') return `<circle cx="${r(cx)}" cy="${r(y + h / 2)}" r="${w / 2}" class="ring"/><circle cx="${r(cx)}" cy="${r(y + h / 2)}" r="${w / 2 - 4}" class="dot"/>`;
  if (n.kind === 'decision') {
    shape = `<polygon points="${r(cx)},${r(y)} ${r(x + w)},${r(y + h / 2)} ${r(cx)},${r(y + h)} ${r(x)},${r(y + h / 2)}" class="box${tone}"/>`;
    const lines = [...(n.title ? [[n.title, 't-title']] : []), ...(n.lines || []).map(l => [l, 't-body'])];
    const top = y + h / 2 - ((lines.length - 1) * 15) / 2 + 4.5;
    body = lines.map(([l, c], i) => text(cx, top + i * 15, l, c)).join('');
    return `<g>${shape}${body}</g>`;
  }
  if (n.kind === 'store') {
    const ry = 6;
    shape = `<path d="M${r(x)} ${r(y + ry)} a${r(w / 2)} ${ry} 0 0 1 ${r(w)} 0 v${r(h - 2 * ry)} a${r(w / 2)} ${ry} 0 0 1 ${r(-w)} 0 z" class="box${tone}${dashed}"/>` +
      `<path d="M${r(x)} ${r(y + ry)} a${r(w / 2)} ${ry} 0 0 0 ${r(w)} 0" class="rim${tone}"/>`;
    const t0 = y + 30;
    body = (n.title ? text(cx, t0, n.title, 't-title') : '') + (n.lines || []).map((l, i) => text(cx, t0 + 16 + i * LINE, l, 't-body')).join('');
    return `<g>${shape}${body}</g>`;
  }
  if (n.kind === 'entity') {
    shape = `<rect x="${r(x)}" y="${r(y)}" width="${r(w)}" height="${r(h)}" rx="6" class="box${tone}"/>` +
      `<path d="M${r(x)} ${r(y + 28)} H${r(x + w)}" class="rule"/>`;
    body = text(x + 12, y + 19, n.title, 't-title mono', 'start') +
      (n.lines || []).map((l, i) => {
        const [field, note] = String(l).split(' — ');
        return text(x + 12, y + 46 + i * 15, field, 't-field', 'start') + (note ? text(x + w - 12, y + 46 + i * 15, note, 't-note', 'end') : '');
      }).join('');
    return `<g>${shape}${body}</g>`;
  }
  const rx = n.kind === 'state' ? Math.min(h / 2, 17) : (n.kind === 'pill' ? h / 2 : 8);
  shape = `<rect x="${r(x)}" y="${r(y)}" width="${r(w)}" height="${r(h)}" rx="${r(rx)}" class="box${tone}${dashed}"/>`;
  if (!n.title) {
    const top = y + h / 2 - ((n.lines.length - 1) * LINE) / 2 + 4;
    body = n.lines.map((l, i) => text(cx, top + i * LINE, l, 't-body')).join('');
  } else if (!(n.lines || []).length) {
    body = text(cx, y + h / 2 + 4.5, n.title, 't-title');
  } else {
    const t0 = y + h / 2 - ((n.lines.length) * LINE) / 2 + 4.5;
    body = text(cx, t0, n.title, 't-title') + n.lines.map((l, i) => text(cx, t0 + 18 + i * LINE, l, 't-body')).join('');
  }
  return `<g>${shape}${body}</g>`;
}

function anchor(n, side, offset = 0) {
  const { x, y, w, h } = n;
  if (n.kind === 'decision' || n.kind === 'start' || n.kind === 'end') offset = 0;
  switch (side) {
    case 'top': return [x + w / 2 + offset, y];
    case 'bottom': return [x + w / 2 + offset, y + h];
    case 'left': return [x, y + h / 2 + offset];
    case 'right': return [x + w, y + h / 2 + offset];
  }
  throw new Error('side ' + side);
}

function routeEdge(e, a, b) {
  // Pick sides when not given: vertical when the target is mostly above or below.
  const acx = a.x + a.w / 2, acy = a.y + a.h / 2, bcx = b.x + b.w / 2, bcy = b.y + b.h / 2;
  const dx = bcx - acx, dy = bcy - acy;
  const vertical = e.from_side ? ['top', 'bottom'].includes(e.from_side) : Math.abs(dy) * 1.2 > Math.abs(dx) || (Math.abs(dy) > 8 && !(b.y < a.y + a.h && b.y + b.h > a.y));
  let fs = e.from_side || (vertical ? (dy > 0 ? 'bottom' : 'top') : (dx > 0 ? 'right' : 'left'));
  let ts = e.to_side || (vertical ? (dy > 0 ? 'top' : 'bottom') : (dx > 0 ? 'left' : 'right'));
  let p0 = anchor(a, fs, e.from_offset), p1 = anchor(b, ts, e.to_offset);
  // Straighten when the boxes overlap on the cross axis.
  if (!e.via && e.mid === undefined && !e.from_offset && !e.to_offset && a.kind !== 'decision' && b.kind !== 'decision') {
    if (['top', 'bottom'].includes(fs) && ['top', 'bottom'].includes(ts)) {
      const lo = Math.max(a.x, b.x) + 12, hi = Math.min(a.x + a.w, b.x + b.w) - 12;
      if (lo <= hi && Math.abs(p0[0] - p1[0]) > 1) { const m = (p0[0] >= lo && p0[0] <= hi) ? p0[0] : (p1[0] >= lo && p1[0] <= hi ? p1[0] : (lo + hi) / 2); p0 = [m, p0[1]]; p1 = [m, p1[1]]; }
    }
    if (['left', 'right'].includes(fs) && ['left', 'right'].includes(ts)) {
      const lo = Math.max(a.y, b.y) + 8, hi = Math.min(a.y + a.h, b.y + b.h) - 8;
      if (lo <= hi && Math.abs(p0[1] - p1[1]) > 1) { const m = (p0[1] >= lo && p0[1] <= hi) ? p0[1] : (p1[1] >= lo && p1[1] <= hi ? p1[1] : (lo + hi) / 2); p0 = [p0[0], m]; p1 = [p1[0], m]; }
    }
  }
  const pts = [p0];
  if (e.via) pts.push(...e.via.map(v => [v[0] ?? null, v[1] ?? null]));
  else {
    const fv = ['top', 'bottom'].includes(fs), tv = ['top', 'bottom'].includes(ts);
    if (fv && tv && p0[0] !== p1[0]) { const my = e.mid ?? (p0[1] + p1[1]) / 2; pts.push([p0[0], my], [p1[0], my]); }
    else if (!fv && !tv && p0[1] !== p1[1]) { const mx = e.mid ?? (p0[0] + p1[0]) / 2; pts.push([mx, p0[1]], [mx, p1[1]]); }
    else if (fv && !tv) pts.push([p0[0], p1[1]]);
    else if (!fv && tv) pts.push([p1[0], p0[1]]);
  }
  pts.push(p1);
  // `via` points may give only x or only y: fill the other from the previous point.
  for (let i = 1; i < pts.length; i++) {
    if (pts[i][0] === null) pts[i][0] = pts[i - 1][0];
    if (pts[i][1] === null) pts[i][1] = pts[i - 1][1];
  }
  return pts;
}

function edgeSvg(e, nodes, mid) {
  let pts;
  if (e.points) pts = e.points.map(p => [...p]);
  else {
    const a = nodes[e.from], b = nodes[e.to];
    if (!a || !b) throw new Error(`edge ${e.from} -> ${e.to}: unknown node`);
    pts = routeEdge(e, a, b);
  }
  for (let i = 1; i < pts.length; i++) {
    if (pts[i][0] === null) pts[i][0] = pts[i - 1][0];
    if (pts[i][1] === null) pts[i][1] = pts[i - 1][1];
  }
  const d = pts.map((p, i) => `${i ? 'L' : 'M'}${r(p[0])} ${r(p[1])}`).join('');
  const tone = toneOf(e.tone);
  const cls = `edge${e.dashed ? ' dashed' : ''}${tone && ' tone-' + tone}`;
  const markers = `${e.both ? ` marker-start="url(#${mid}-a${tone && '-' + tone})"` : ''}${e.none ? '' : ` marker-end="url(#${mid}-a${tone && '-' + tone})"`}`;
  let label = '';
  if (e.label) {
    const lines = Array.isArray(e.label) ? e.label : [e.label];
    let lx, ly, anchorTo = 'middle';
    if (e.label_at) { [lx, ly] = e.label_at; anchorTo = e.label_anchor || 'middle'; }
    else {
      // The longest segment carries the label, beside it.
      let best = 0, bi = 0;
      for (let i = 1; i < pts.length; i++) { const len = Math.hypot(pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1]); if (len > best) { best = len; bi = i; } }
      const [p, q] = [pts[bi - 1], pts[bi]];
      if (Math.abs(p[0] - q[0]) < 1) { lx = p[0] + 8; ly = (p[1] + q[1]) / 2 - ((lines.length - 1) * 14) / 2 + 4; anchorTo = 'start'; }
      else { lx = (p[0] + q[0]) / 2; ly = p[1] - 8 - (lines.length - 1) * 14; }
    }
    label = lines.map((l, i) => text(lx, ly + i * 14, l, 't-label', anchorTo)).join('');
  }
  return `<path d="${d}" class="${cls}"${markers}/>${label}`;
}

function groupSvg(g) {
  const tone = toneOf(g.tone) && ` tone-${g.tone}`;
  const shape = `<rect x="${r(g.x)}" y="${r(g.y)}" width="${r(g.w)}" height="${r(g.h)}" rx="10" class="group${tone}${g.dashed ? ' dashed' : ''}"/>`;
  const label = g.label ? text(g.x + 14, g.y + 20, g.label, 't-group', 'start') : '';
  const note = g.note ? text(g.x + g.w - 14, g.y + g.h - 10, g.note, 't-note', 'end') : '';
  return shape + label + note;
}

function markers(mid) {
  const tones = ['', 'accent', 'success', 'warning', 'danger', 'ai'];
  return '<defs>' + tones.map(t => `<marker id="${mid}-a${t ? '-' + t : ''}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" class="arrow${t ? ' tone-' + t : ''}"/></marker>`).join('') + '</defs>';
}

function svgOpen(width, height, label) {
  return `<svg class="dg" viewBox="0 0 ${width} ${Math.ceil(height)}" role="img" aria-label="${esc(label || '')}" style="--dg-w:${width}">`;
}

function flow(spec) {
  const width = Number(spec.width) || 760;
  const nodes = {};
  for (const n of spec.nodes) nodes[n.id] = measureNode({ ...n });
  // Nodes may place themselves relative to another: {right_of: 'id', gap}, {below: 'id', gap}, {align: 'id'}.
  for (const n of Object.values(nodes)) {
    if (n.center_x !== undefined) n.x = n.center_x - n.w / 2;
    if (n.center_y !== undefined) n.y = n.center_y - n.h / 2;
    if (n.x === undefined || n.y === undefined) throw new Error(`node ${n.id} has no position`);
  }
  const mid = 'd' + (++uid);
  const groups = (spec.groups || []).map(g => {
    if (g.wrap) {
      const ms = g.wrap.map(id => nodes[id]);
      const pad = g.pad ?? 16, top = g.label ? 34 : pad;
      g.x = Math.min(...ms.map(m => m.x)) - pad; g.y = Math.min(...ms.map(m => m.y)) - top;
      g.w = Math.max(...ms.map(m => m.x + m.w)) - g.x + pad; g.h = Math.max(...ms.map(m => m.y + m.h)) - g.y + pad + (g.note ? 16 : 0);
    }
    return g;
  });
  const all = [...Object.values(nodes), ...groups];
  // Free text, raw edge points and placed labels count too, so nothing hangs below the frame.
  const extra = [
    ...(spec.texts || []).map(t => t.y - 12),
    ...(spec.edges || []).flatMap(e => [...(e.points || []).map(p => p[1] - 16), ...(e.label_at ? [e.label_at[1] - 12 + ((Array.isArray(e.label) ? e.label.length : 1) - 1) * 14] : [])]),
  ];
  const height = spec.height || Math.max(...all.map(n => n.y + n.h), ...extra) + 16;
  let out = svgOpen(width, height, spec.label) + markers(mid);
  out += groups.map(groupSvg).join('');
  out += (spec.edges || []).map(e => edgeSvg(e, nodes, mid)).join('');
  out += Object.values(nodes).map(nodeSvg).join('');
  out += (spec.texts || []).map(t => text(t.x, t.y, t.text, t.cls || 't-note', t.anchor || 'start')).join('');
  return out + '</svg>';
}

// ---------------------------------------------------------------------------------------------------------------
// Sequence diagrams

function seq(spec) {
  const width = Number(spec.width) || 760;
  const actors = spec.actors;
  const margin = 16;
  const headW = actors.map(a => Math.max(96, textWidth(a.name, 12.5, { bold: true }) + 24));
  // Columns spread evenly; the outermost keep their boxes inside the frame.
  const first = margin + headW[0] / 2, last = width - margin - headW[headW.length - 1] / 2 - (spec.right_room || 0);
  const xs = actors.map((a, i) => a.x ?? (actors.length === 1 ? width / 2 : first + (last - first) * i / (actors.length - 1)));
  const col = {}; actors.forEach((a, i) => { col[a.id] = i; });
  const X = id => { if (!(id in col)) throw new Error('unknown actor ' + id); return xs[col[id]]; };
  const mid = 'd' + (++uid);
  const top = 12, headH = 34;
  let y = top + headH + 22;
  let body = '';
  const act = {}; const bars = [];
  const frames = [];
  let n = 0;
  for (const s of spec.steps) {
    if (s.activate) { act[s.activate] = y - 10; continue; }
    if (s.deactivate) { bars.push([s.deactivate, act[s.deactivate], y - 14]); delete act[s.deactivate]; continue; }
    if (s.frame) { frames.push({ kind: s.frame, label: s.label, y0: y - 6, elses: [] }); y += 40; continue; }
    if (s.else !== undefined) { const f = frames[frames.length - 1]; f.elses.push({ y: y - 6, label: s.else }); y += 40; continue; }
    if (s.end) {
      const f = frames.pop();
      const ids = s.over || actors.map(a => a.id);
      const x0 = Math.min(...ids.map(X)) - (s.pad_left ?? 60), x1 = Math.max(...ids.map(X)) + (s.pad_right ?? 60);
      const fx0 = Math.max(4, x0), fx1 = Math.min(width - 4, x1);
      const tag = f.kind;
      const tw = textWidth(tag, 11, { bold: true }) + 16;
      let fr = `<rect x="${r(fx0)}" y="${r(f.y0)}" width="${r(fx1 - fx0)}" height="${r(y - f.y0 - 4)}" rx="6" class="frame"/>` +
        `<path d="M${r(fx0)} ${r(f.y0 + 20)} H${r(fx0 + tw)} L${r(fx0 + tw + 8)} ${r(f.y0 + 12)} V${r(f.y0)}" class="frame"/>` +
        text(fx0 + 8, f.y0 + 14.5, tag, 't-frame', 'start') + text(fx0 + tw + 16, f.y0 + 14.5, f.label, 't-label', 'start');
      for (const el of f.elses) fr += `<path d="M${r(fx0)} ${r(el.y)} H${r(fx1)}" class="frame dashed"/>` + text(fx0 + 8, el.y + 14.5, el.label, 't-label', 'start');
      body = fr + body;
      y += 24;
      continue;
    }
    if (s.note) {
      const ids = s.over;
      const xa = Math.min(...ids.map(X)), xb = Math.max(...ids.map(X));
      const w = Math.min(width - 2 * margin, Math.max(xb - xa + 120, s.w || 0, ids.length === 1 ? 200 : 0));
      let x0 = (xa + xb) / 2 - w / 2;
      x0 = Math.max(margin, Math.min(width - margin - w, x0));
      const lines = s.note.split('\n').flatMap(l => wrap(l, w - 32, 11.5));
      const h = 12 + lines.length * 15;
      body += `<rect x="${r(x0)}" y="${r(y - 12)}" width="${r(w)}" height="${r(h)}" rx="6" class="note${toneOf(s.tone) && ' tone-' + s.tone}"/>` +
        lines.map((l, i) => text(x0 + 12, y + 5 + i * 15, l, 't-body', 'start')).join('');
      y += h + 16;
      continue;
    }
    // A message
    n++;
    const label = (spec.number ? `${n}. ` : '') + s.text;
    const x0 = X(s.from), x1 = X(s.to);
    const cls = `edge${s.reply ? ' dashed' : ''}${toneOf(s.tone) && ' tone-' + s.tone}`;
    const mk = `url(#${mid}-a${toneOf(s.tone) && '-' + s.tone})`;
    if (s.from === s.to) {
      const maxw = s.wrap || Math.min(300, width - x0 - 40);
      const lines = wrap(label, maxw, 11.5);
      body += lines.map((l, i) => text(x0 + 14, y - 4 + i * 14, l, 't-label', 'start')).join('');
      const yy = y + (lines.length - 1) * 14 + 4;
      body += `<path d="M${r(x0)} ${r(yy)} h28 v14 h-26" class="${cls}" marker-end="${mk}"/>`;
      y = yy + 14 + 22;
    } else {
      const span = Math.abs(x1 - x0) - 16;
      const lines = wrap(label, s.wrap || span, 11.5);
      const lx = (x0 + x1) / 2;
      y += (lines.length - 1) * 14;
      body += lines.map((l, i) => text(lx, y - 6 - (lines.length - 1 - i) * 14, l, 't-label')).join('');
      body += `<path d="M${r(x0)} ${r(y)} H${r(x1 + (x1 > x0 ? -1 : 1))}" class="${cls}" marker-end="${mk}"/>`;
      y += 34;
    }
  }
  for (const id of Object.keys(act)) bars.push([id, act[id], y - 14]);
  const bottom = y;
  let heads = '', lifelines = '';
  actors.forEach((a, i) => {
    const x = xs[i], w = headW[i];
    heads += `<rect x="${r(x - w / 2)}" y="${top}" width="${r(w)}" height="${headH}" rx="8" class="box${toneOf(a.tone) && ' tone-' + a.tone}"/>` + text(x, top + headH / 2 + 4.5, a.name, 't-title');
    lifelines += `<path d="M${r(x)} ${top + headH} V${r(bottom)}" class="lifeline"/>`;
  });
  const barsSvg = bars.map(([id, y0, y1]) => `<rect x="${r(X(id) - 5)}" y="${r(y0)}" width="10" height="${r(Math.max(8, y1 - y0))}" rx="2" class="activation"/>`).join('');
  return svgOpen(width, bottom + 10, spec.label) + markers(mid) + lifelines + barsSvg + body + heads + '</svg>';
}

export { flow, seq };

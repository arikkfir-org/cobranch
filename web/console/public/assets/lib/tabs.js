// A page whose views are tabs, as an organization's Settings is: each tab a module of the page's own directory,
// pages/<org|repo>/<page>/<tab>.js, which the shell names (index.html), its index.js the first tab, at the page's own
// path, and the others at <page>/<tab>. The page's module (pages/org/settings.js) picks the tab its route names and
// draws it under the tab bar; no list names the tabs, so a new tab is a new file. A tab's module exports tab, { label, order }, which places
// it in the bar; allowed(can), when it has one, which says whether the viewer may open it; count(ctx), when it has
// one, the promise of a number its tab shows; view, the name the API records its page views under; and a default that
// draws it.

import { tabPages } from "./assets.js";
import { h } from "./dom.js";
import { busyUntil, readStore } from "./reads.js";

// counts holds each tab's count as last read, by the path of its tab, so a bar drawn again, as every page draws it, shows
// them at once; every bar reads them again.
const counts = readStore(0);

// tabsOf is the tabs of the page whose directory is dir ("org/settings") that the viewer, who holds
// what can says, may open, in their order, each as [part, module].
export const tabsOf = (dir, can) => [...(tabPages.get(dir) || [])]
  .filter(([, m]) => m.tab && (!m.allowed || m.allowed(can)))
  .sort(([, a], [, b]) => a.tab.order - b.tab.order);

// tabBar is the bar of tabs (Tab), each a link to its tab at href(part), the tab at part current, labelled by label
// for assistive technology. A tab with a count shows the one its count(ctx) answered last, and the bar reads them all
// again; until every count of the bar was read once, answered or failed, the bar stays hidden, so it draws once, with
// its counts in place, never its tabs and then their counts. A count that fails shows the one before it, or none.
export function tabBar(tabs, part, href, ctx, label) {
  const reads = [];
  let settled = true;
  const bar = h("nav", { class: "tab-bar", "aria-label": label }, tabs.map(([p, m]) => {
    const count = m.count ? h("span", { class: "tab-count", hidden: true }) : null;
    if (count) {
      settled &&= counts.settled(href(p));
      showCount(count, counts.entry(href(p))?.value);
      reads.push(counts.read(href(p), () => m.count(ctx), true, (n) => showCount(count, n)));
    }
    return h("a", { class: "tab", href: href(p), "data-nav": "", "data-tab": p, "aria-current": p === part ? "page" : null }, m.tab.label, count);
  }));
  busyUntil(bar, settled, reads);
  return bar;
}

// recount shows n beside the tab at part of the page's tab bar, as a tab does once it changes what it counts, and keeps
// it for the bar's next draw.
export const recount = (part, n) => {
  const tab = document.querySelector('.tab-bar .tab[data-tab="' + part + '"]');
  const count = tab?.querySelector(".tab-count");
  if (!count) return;
  counts.keep(tab.getAttribute("href"), n);
  showCount(count, n);
};
// showCount writes n into a tab's count, which stays hidden for none.
function showCount(count, n) {
  if (n === null || n === undefined) return;
  count.textContent = String(n);
  count.hidden = false;
}

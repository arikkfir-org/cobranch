// What a Make public dialog shows of the publication check of what it would publish, and whether that check lets it
// publish (the publication check design, https://claude.ai/artifact/3j4gFyoshQhkDuNa5RwQBP).

import { h } from "./dom.js";

// publicationGate is the part of a Make public dialog that says how the newest publication check of scope ({ org },
// or { org, repo }) went, and tells onChange whether it allows publishing, once it knows and whenever that changes;
// the dialog's action waits for it. Until the Console reads publication checks it shows nothing and never allows, so
// nothing is published from a dialog without a clean check.
export function publicationGate(scope, { onChange }) {
  Promise.resolve().then(() => onChange(false));
  return h("div", { class: "publication-gate", hidden: true });
}

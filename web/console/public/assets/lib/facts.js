import { h } from "./dom.js";
import { notesLines, releaseTone, releaseWord } from "./releases.js";

// What the cards of an environment and of a delivery's roots share (lib/environments.js, lib/deliveryroots.js): a
// Badge/Quiet, an object's health and a Helm release's status as one, a Fact row, a card's Section line and a chart's
// notes.

// quiet is a Badge/Quiet of word in tone.
export const quiet = (tone, word) => h("span", { class: "badge-quiet tone-" + tone }, word);

// healths are an environment's or an object's healths, as Badge/Quiet draws them.
export const healths = {
  healthy: ["success", "Healthy"],
  progressing: ["info", "Progressing"],
  unknown: ["neutral", "Unknown"],
  missing: ["warning", "Missing"],
  degraded: ["danger", "Degraded"],
};
export const healthBadge = (health) => quiet(...(healths[health] || healths.unknown));

// fact is a Fact row of label and value; code sets the value in Code/Small.
export const fact = (label, value, code) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label),
  h("span", { class: "fact-value" + (code ? " environment-code" : "") }, value));

// section is a card's Section line: a title and, at its end, what it holds.
export const section = (title, meta, cls) => h("div", { class: "environment-section" + (cls ? " " + cls : "") }, h("h3", {}, title),
  meta ? h("span", { class: "card-meta" }, meta) : null);

// releaseBadge is Helm's status of a release's revision as a Badge/Quiet says it: Deployed, Failed, Pending upgrade.
export const releaseBadge = (status) => quiet(releaseTone(status), releaseWord(status));

// notesLog is a chart's notes as Log/Line draws them, numbered.
export const notesLog = (notes) => h("div", { class: "log" }, notesLines(notes).map((line, i) => h("div", { class: "log-line" },
  h("span", { class: "log-time" }, String(i + 1)), h("span", { class: "log-text" }, line))));

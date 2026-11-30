// The switches that make an organization or a repository public and private again, in their Settings · General: a row
// that says who reads it, with the action that changes that, and the dialogs the actions open (the public access
// design, https://claude.ai/artifact/Wtbb3wLiNPp6HaBCG6JSv9, "Making something public").

import { api } from "./api.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { field, input } from "./forms.js";
import { icon } from "./icons.js";
import { previewButton } from "./preview.js";
import { publicationGate } from "./publication.js";

// publicAccessAllowed is whether this installation allows public access, as its API says; an API that doesn't say
// allows it, and refuses a switch it wouldn't take.
export const publicAccessAllowed = () => api("GET", "/installation").then((i) => i.publicAccess !== "forbidden", () => true);

// visibilityRow is a card of one row: who reads the organization or repository (title, over meta, which wraps), a Tag
// beside it when there is one, and the action that changes it, when the viewer may take one.
export const visibilityRow = ({ glyph, title, meta, tag, action }) => h("section", { class: "card" },
  h("div", { class: "card-row card-row-wrapped" }, icon(glyph),
    h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, title), h("span", { class: "card-row-meta" }, meta)),
    tag || null, action ? h("div", { class: "card-row-actions" }, action) : null));

// pausedTag is the Tag of something public that nobody outside reads for now, since the installation doesn't allow
// public access.
export const pausedTag = () => h("span", { class: "tag tone-warning" }, "Paused");

// switchButton is the button that opens a switch's dialog: Make public…, a secondary button, which disabled keeps shut
// while the switch can't be taken, or Make private…, a ghost one.
export const switchButton = (toPublic, open, disabled = false) => h("button", { class: "btn btn-sm" + (toPublic ? "" : " btn-ghost"), type: "button",
  disabled, onclick: open }, toPublic ? "Make public…" : "Make private…");

// paragraphs are a dialog's sentences, a paragraph each.
const paragraphs = (texts) => texts.map((t) => h("p", {}, t));

// makePublic asks before it publishes scope ({ org } or { org, repo }), in a dialog of texts that say what becomes
// public: its action waits for the publication check to allow it and for slug typed out, then calls publish, and the
// dialog shows why when the API refuses. Preview as a visitor shows scope as it will read once public, first.
export function makePublic({ title, texts, scope, slug, publish }) {
  const typed = input({ name: "confirm", required: true, autocomplete: "off", spellcheck: false, placeholder: slug });
  let allowed = false;
  let confirm = null;
  const check = () => { if (confirm) confirm.disabled = !allowed || typed.value.trim() !== slug; };
  const gate = publicationGate(scope, { onChange: (allows) => { allowed = allows; check(); } });
  const dialog = openDialog({ title, action: "Make public", body: [...paragraphs(texts), gate, field("Type " + slug + " to confirm", typed)], submit: publish,
    lead: previewButton(scope) });
  confirm = dialog.querySelector(".dialog-footer .btn-primary");
  typed.addEventListener("input", check);
  check();
  typed.focus();
}

// makePrivate asks before it takes something public private again, in a dialog of texts, then calls unpublish: no
// check and nothing to type, since going private hides and never shows.
export const makePrivate = ({ title, texts, unpublish }) => openDialog({ title, action: "Make private", body: paragraphs(texts), submit: unpublish });

// copiedText says what going private can't take back.
export const copiedText = "What was public may have been copied. Clones, forks elsewhere, archives and search engines keep what they took.";

// changeVisibility puts visibility on the organization or repository at path, at the version tag names.
export const changeVisibility = (path, visibility, tag) => api("PUT", path + "/visibility", { visibility }, { "If-Match": tag });

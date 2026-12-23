// What can't be undone, as a page offers it: a danger card (Card Tone) whose button opens a dialog that asks for a name
// typed out before it does it. An organization's and a repository's Danger zones and an archived branch's Delete for
// good draw theirs with these.

import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { field, input } from "./forms.js";

// dangerCard is a danger card of one row: what its button, labelled action, does (title, over meta), and opens.
export const dangerCard = ({ title, meta, action, open }) => h("section", { class: "card card-danger" },
  h("div", { class: "card-row card-row-wrapped" },
    h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, title), h("span", { class: "card-row-meta" }, meta)),
    h("div", { class: "card-row-actions" }, h("button", { class: "btn btn-danger", type: "button", onclick: open }, action))));

// confirmByName opens a danger dialog titled title that says what goes (text), and whose action waits for name to be
// typed as it is before it calls submit (lib/dialog.js openDialog); placeholder, when given, shows in the empty field.
export function confirmByName({ title, text, name, placeholder, action, submit }) {
  const typedName = input({ name: "confirm", required: true, autocomplete: "off", spellcheck: false, placeholder });
  const dialog = openDialog({ title, action, danger: true, body: [h("p", {}, text), field("Type " + name + " to confirm", typedName)], submit });
  const confirm = dialog.querySelector(".dialog-footer .btn-danger");
  const check = () => { confirm.disabled = typedName.value.trim() !== name; };
  typedName.addEventListener("input", check);
  check();
  typedName.focus();
}

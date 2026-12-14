// Usernames in the Console: the one name, from one namespace for people and agents, that names a principal
// installation-wide (design: usernames). A username field checks the name typed into it as the viewer types, first its
// shape and then whether anyone holds it, with the REST API.

import { api } from "./api.js";
import { h } from "./dom.js";
import { input } from "./forms.js";
import { usernameMaxLength, usernameRules, usernameShape, usernameVerdict } from "./usernamedata.js";

// usernameField is a username's Input, under label and over help that says what it takes, then whether the name typed
// is free, taken or of the wrong shape, asking the REST API a moment after the viewer stops typing: value is the name
// it starts with, own the principal's username now, which counts as free and of which it says ownHelp, and note what
// it adds to a name that may be taken. Its check() answers whether the name typed may be sent, once the REST API
// answered about that very name; set(name) types name into it.
export function usernameField({ label = "Username", value = "", own = null, ownHelp = "", note = "" }) {
  const box = input({ name: "username", required: true, value: value || "", maxlength: usernameMaxLength, autocomplete: "off", spellcheck: false,
    autocapitalize: "none", pattern: "[A-Za-z0-9]+(-[A-Za-z0-9]+)*" });
  const help = h("span", { class: "field-help", "aria-live": "polite" });
  const say = (ok, text) => {
    box.setAttribute("aria-invalid", ok ? "false" : "true");
    help.textContent = ok && note ? (text + " " + note).trim() : text;
  };
  let timer = 0;
  const ask = () => {
    const typed = box.value.trim();
    const wrong = usernameShape(typed);
    if (wrong) {
      say(false, wrong);
      return Promise.resolve(false);
    }
    // An answer to a name typed over since says nothing of the name there now, which is asked about in turn; a check
    // that fails lets nothing through until one succeeds.
    return api("GET", "/usernames/" + encodeURIComponent(typed)).then((check) => {
      if (box.value.trim() !== typed) return ask();
      const verdict = usernameVerdict(check, own, ownHelp);
      say(verdict.ok, verdict.help);
      return verdict.ok;
    }, (err) => {
      if (box.value.trim() !== typed) return ask();
      say(false, "Couldn't check " + typed + ": " + err.message);
      return false;
    });
  };
  box.addEventListener("input", () => {
    clearTimeout(timer);
    timer = setTimeout(ask, 300);
  });
  say(true, value ? "" : usernameRules);
  if (value) ask();
  const el = h("label", { class: "field" }, h("span", { class: "field-label" }, label), box, help);
  return { el, input: box, check: () => { clearTimeout(timer); return ask(); }, set: (name) => { box.value = name; clearTimeout(timer); timer = setTimeout(ask, 300); } };
}

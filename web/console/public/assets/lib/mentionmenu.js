import { api } from "./api.js";
import { h } from "./dom.js";
import { avatar } from "./icons.js";
import { mentionAt, mentionChoices, withMention } from "./mentiondata.js";
import { agents, agentsOrg } from "./state.js";

// The @ menu (Figma "Branch · Chat · Mentions"): typing @ at the start of a word in a Markdown text box opens, above
// it, the agents and the people of the organization shown whom what follows may name, narrowed as it is typed, and
// picking one writes @username and a space (docs/cobranch/designs/mentions.mdx, "Writing one"). The text box keeps the
// focus throughout: Up and Down move through the choices, Enter or Tab picks one, Escape closes it until the next @.

// peopleRead are the members of each organization a menu read, by its slug: { at, request, people }, where request
// is the read and people its answer once it arrives. A text box reads them as it gets the focus, so they are there by
// the time an @ is typed; they are read again once a minute has passed.
const peopleRead = new Map();
const peopleOf = (slug) => {
  const read = peopleRead.get(slug);
  if (read && Date.now() - read.at < 60000) return read;
  const fresh = { at: Date.now(), people: read ? read.people : null };
  fresh.request = api("GET", "/orgs/" + encodeURIComponent(slug) + "/members").then((d) => d.members, () => [])
    .then((people) => (fresh.people = people));
  peopleRead.set(slug, fresh);
  return fresh;
};

// menus counts the menus made, so each names its choices apart.
let menus = 0;

// mentionMenu gives text, a Markdown text box, the @ menu, as wide as anchor (the box's own element when not given)
// and above it, and answers text. picked, when given, hears each choice picked ({ id, kind, name, username }): a chat
// asks the agent picked.
export function mentionMenu(text, { anchor = null, picked = null } = {}) {
  const id = "mention-menu-" + ++menus;
  let el = null, choices = [], active = 0, at = null, dismissed = -1, query = null;
  text.setAttribute("aria-autocomplete", "list");
  text.setAttribute("aria-expanded", "false");
  // place puts the menu above anchor, or under it when the window has no room above.
  const place = () => {
    if (!el) return;
    const r = (anchor || text.parentElement || text).getBoundingClientRect();
    el.style.left = Math.round(r.left) + "px";
    el.style.width = Math.round(r.width) + "px";
    const above = r.top - 4 - el.offsetHeight;
    el.style.top = Math.round(above >= 4 ? above : r.bottom + 4) + "px";
  };
  const close = () => {
    if (el) el.remove();
    el = null;
    choices = [];
    text.setAttribute("aria-expanded", "false");
    text.removeAttribute("aria-controls");
    text.removeAttribute("aria-activedescendant");
    removeEventListener("scroll", place, true);
  };
  const pick = (c) => {
    const written = withMention(text.value, at.start, text.selectionStart, c.username);
    close();
    text.value = written.value;
    text.setSelectionRange(written.caret, written.caret);
    text.dispatchEvent(new Event("input", { bubbles: true }));
    text.focus();
    if (picked) picked(c);
  };
  const mark = () => el.querySelectorAll(".menu-item").forEach((row, i) => {
    row.setAttribute("aria-selected", String(i === active));
    if (i === active) text.setAttribute("aria-activedescendant", row.id);
  });
  const heading = (label) => h("div", { class: "app-ask-menu-heading", role: "presentation" }, label);
  const row = (c) => h("div", { class: "menu-item app-ask-menu-item", role: "option", id: id + "-" + choices.indexOf(c),
    onpointerdown: (e) => e.preventDefault(), onclick: () => pick(c) },
  avatar(c.name, c.kind === "agent", 24), h("span", { class: "app-ask-menu-text" }, h("strong", {}, c.name), h("span", {}, "@" + c.username)));
  const draw = (found) => {
    choices = [...found.agents, ...found.people];
    if (!choices.length) return close();
    active = Math.min(active, choices.length - 1);
    if (!el) {
      el = h("div", { class: "menu app-popover app-ask-menu app-mention-menu", role: "listbox", id, "aria-label": "Mention" });
      // A text box in a dialog keeps its menu in the dialog, which the browser draws over the page.
      (text.closest("dialog") || document.body).append(el);
      addEventListener("scroll", place, true);
    }
    el.replaceChildren(...(found.agents.length ? [heading("Agents"), ...found.agents.map(row)] : []),
      ...(found.people.length ? [heading("People"), ...found.people.map(row)] : []));
    text.setAttribute("aria-expanded", "true");
    text.setAttribute("aria-controls", id);
    mark();
    place();
  };
  // update opens, narrows or closes the menu for what is typed before the caret.
  const update = () => {
    const org = agentsOrg;
    at = org && text.selectionStart === text.selectionEnd ? mentionAt(text.value, text.selectionStart) : null;
    if (!at) dismissed = -1;
    if (!at || at.start === dismissed) return close();
    if (at.query !== query) active = 0;
    query = at.query;
    const asked = at;
    // The agents show at once, with the people already read; the people a read still on its way brings follow.
    const show = (people) => {
      if (at !== asked || agentsOrg !== org || document.activeElement !== text) return;
      draw(mentionChoices([...agents.values()], people, asked.query));
    };
    const read = peopleOf(org.slug);
    show(read.people || []);
    if (!read.people) read.request.then(show);
  };
  text.addEventListener("focus", () => { if (agentsOrg) peopleOf(agentsOrg.slug); });
  text.addEventListener("input", update);
  text.addEventListener("click", update);
  text.addEventListener("keyup", (e) => { if (e.key === "ArrowLeft" || e.key === "ArrowRight" || e.key === "Home" || e.key === "End") update(); });
  text.addEventListener("blur", close);
  // The menu's keys come before the text box's own, which would send a message on Enter or close a reply on Escape.
  text.addEventListener("keydown", (e) => {
    if (!el || e.isComposing) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      active = (active + (e.key === "ArrowDown" ? 1 : choices.length - 1)) % choices.length;
      mark();
    } else if ((e.key === "Enter" || e.key === "Tab") && !e.shiftKey) pick(choices[active]);
    else if (e.key === "Escape") {
      dismissed = at.start;
      close();
    } else return;
    e.preventDefault();
    e.stopImmediatePropagation();
  }, true);
  return text;
}

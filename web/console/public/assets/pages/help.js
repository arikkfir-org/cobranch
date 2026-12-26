import { annotationStatuses } from "../lib/annotations.js";
import { logo, mark, markSmall } from "../lib/brand.js";
import { branchStatuses } from "../lib/branchdata.js";
import { h } from "../lib/dom.js";
import { bars, day, stat } from "../lib/figures.js";
import { markCode } from "../lib/codemarks.js";
import { copyField, radioOption, textarea } from "../lib/forms.js";
import { icon } from "../lib/icons.js";
import { checkButton } from "../lib/menu.js";
import { principal } from "../lib/principal.js";
import { reviewStates } from "../lib/reviews.js";
import { base } from "../lib/state.js";
import { branchStatusIcon, branchStatusOf, issueStatuses, statusIcon } from "../lib/statusicons.js";
import { subjectLine } from "../lib/subjectline.js";
import { onThemeChange, setTheme, theme, themes } from "../lib/theme.js";

// Help: the Console's reference pages, behind the sign-in. /help/components draws every component of components.css
// and the brand's marks, in the Figma file's order and under its names, each with the class that draws it, so a
// reviewer holds the page beside the Figma file's Components page, in either theme, and a designer finds which code a
// component is. It draws from the classes alone: what differs from Figma is a bug in components.css or in the file.
// The app shell's own components are the shell's to draw, not specimens here.

export const view = (rest) => ({ components: "help.components" })[rest[0]] || "help";
export const crumbs = ({ rest }) => rest[0] === "components" ? [{ label: "Help", href: base + "help" }, { label: "Components" }] : [{ label: "Help" }];

export default function show({ main, rest }) {
  if (rest[0] === "components") return main.append(...components());
  main.append(h("h1", {}, "Help"), h("ul", {}, h("li", {}, h("a", { href: base + "help/components", "data-nav": "" }, "Components"),
    ": the design system's components and marks, as the Console draws them.")));
}

// section is one of the Components page's sections: its title, what it says, the Figma components and classes it
// shows, and their specimens.
const section = (title, says, names, ...specimens) => h("section", { class: "specimens" }, h("h2", {}, title), h("p", {}, says),
  h("p", { class: "specimens-names" }, names.map(([figma, css], i) => [i ? " · " : null, figma, " ", h("code", {}, css)])), ...specimens);
// grid lays specimens out under column headings, a row of them per line, as the Figma page does.
const grid = (heads, rows) => h("div", { class: "specimens-grid", style: "--columns: " + heads.length }, heads.map((t) => h("span", { class: "specimens-head" }, t)),
  rows.flat().map((cell) => h("div", {}, cell)));
const badge = (s, cls = "badge") => h("span", { class: cls + " tone-" + s.tone }, cls === "badge" ? icon(s.icon) : null, s.word);
const tones = ["neutral", "info", "success", "warning", "danger", "ai"];
const toneName = (t) => t === "ai" ? "AI" : t[0].toUpperCase() + t.slice(1);

function components() {
  return [h("h1", {}, "Components"),
    h("p", {}, "Every component of the Console's component stylesheet, and the brand's marks, as the design system's Figma file draws them. Hover a control to see its hover state and Tab to it to see its focus ring; the segmented control under Forms switches the theme, to compare both. The app shell's own components (App/*, Nav item, Nav/Sub item, Chat message and Brand/Credit) are drawn by the shell, not here."),
    brand(), buttons(), iconButtons(), statusBadges(), tags(), avatars(), principals(), inputs(), forms(), tabs(), steps(), menus(), tables(), surfaces(), figures(), patterns()];
}

function brand() {
  return section("Brand", "The mark is an ink square with a person and an agent on one trunk, for 24px and up; the logo sets the wordmark beside it. The small mark, the branch graph, is for 16px and the favicon. Both follow the theme. Brand/Credit is the app shell's.",
    [["Brand/Logo", "logo() mark()"], ["Brand/Mark small", "markSmall()"]],
    grid(["Brand/Logo", "The mark alone", "Brand/Mark small"], [[logo(), mark("Cobranch"), markSmall("Cobranch")]]));
}

function buttons() {
  const styles = [["Primary", "btn btn-primary"], ["Secondary", "btn"], ["Ghost", "btn btn-ghost"], ["Danger", "btn btn-danger"]];
  return section("Buttons", "One primary action per view. Secondary for the other actions, Ghost for toolbars and dense rows, Danger only for destructive, irreversible actions. Medium (32px) is the default; Small (28px) sits in tables and headers.",
    [["Button", ".btn"], ["Style", ".btn-primary .btn-secondary .btn-ghost .btn-danger"], ["Size=Small", ".btn-sm"]],
    grid(["Style", "Medium", "Medium, disabled", "Small", "Small, disabled", "With icons"], styles.map(([name, cls]) => [name,
      h("button", { class: cls, type: "button" }, "Button"), h("button", { class: cls, type: "button", disabled: true }, "Button"),
      h("button", { class: cls + " btn-sm", type: "button" }, "Button"), h("button", { class: cls + " btn-sm", type: "button", disabled: true }, "Button"),
      h("button", { class: cls, type: "button" }, icon("plus"), "Button", icon("chevron-down"))])));
}

function iconButtons() {
  const button = (cls) => h("button", { class: cls, type: "button", "aria-label": "More actions", title: "More actions" }, icon("ellipsis"));
  return section("Icon buttons", "Square buttons for a single icon: overflow menus, copy, close. Always give them a tooltip and an accessible name; prefer a labelled Button when there is room.",
    [["Icon button", ".icon-btn"], ["Style=Ghost", ".icon-btn-ghost"], ["Size=Small", ".icon-btn-sm"]],
    grid(["Style", "Medium", "Small", "Disabled"], [["Secondary", "icon-btn"], ["Ghost", "icon-btn icon-btn-ghost"]].map(([name, cls]) => [name, button(cls), button(cls + " icon-btn-sm"),
      Object.assign(button(cls), { disabled: true })])));
}

function statusBadges() {
  const set = (name, table) => [name, h("div", { class: "specimens-row" }, Object.values(table).map((s) => badge(s)))];
  return section("Status badges", "Status is always icon + word + colour, never colour alone. Merged is solid ink: the branch is done and no longer asks for attention. Badge/Quiet is the same word with a dot instead of a pill, for lists and rows where a pill would shout. Badge/Threads counts a diff file's review threads, open / resolved: amber while any is open. Status icon comes before each link to an issue or a branch: an issue's status as its icon alone, in its tone, or a branch's as the colour of its branch icon. Its word shows on hover.",
    [["Badge/Branch status, Badge/Annotation, Badge/Review", ".badge .tone-*"], ["Badge/Quiet", ".badge-quiet .tone-*"], ["Badge/Threads", ".badge-threads .tone-warning .tone-neutral"],
      ["Status icon", ".status-icon .tone-*, .icon .tone-*"]],
    grid(["Set", "Statuses"], [set("Badge/Branch status", branchStatuses), set("Badge/Annotation", annotationStatuses), set("Badge/Review", reviewStates),
      ["Badge/Quiet", h("div", { class: "specimens-row" }, tones.map((t) => badge({ tone: t, word: toneName(t) }, "badge-quiet")))],
      ["Badge/Threads", h("div", { class: "specimens-row" }, [["warning", "2 / 1", "2 open threads, 1 resolved thread"], ["neutral", "0 / 3", "0 open threads, 3 resolved threads"]]
        .map(([tone, counts, words]) => h("span", { class: "badge-threads tone-" + tone, role: "img", "aria-label": words, title: words }, icon("message-square"), h("span", {}, counts))))],
      ["Status icon, Kind=Issue", h("div", { class: "specimens-row" }, Object.values(issueStatuses).map(statusIcon))],
      ["Status icon, Kind=Branch", h("div", { class: "specimens-row" }, ["merged", "ready", "blocked", "processing", "empty"]
        .map((status) => branchStatusIcon(branchStatusOf({ name: "feature/push-worker", status }))))]]));
}

function tags() {
  return section("Tags", "Tags label things (issue labels, environments, principal kinds). Square corners tell them apart from status pills. The AI tone marks anything an agent produced, its reviews included.",
    [["Tag", ".tag .tone-*"]],
    h("div", { class: "specimens-row" }, tones.map((t) => h("span", { class: "tag tone-" + t }, t === "ai" ? icon("sparkles") : null, toneName(t)))));
}

function avatars() {
  const kinds = [["User", "avatar", icon("user")], ["Unclaimed", "avatar avatar-unclaimed", icon("user")], ["Agent", "avatar avatar-agent", icon("bot")], ["Machine", "avatar avatar-machine", icon("cog")]];
  const sizes = [["16", " avatar-16"], ["20", ""], ["24", " avatar-24"], ["32", " avatar-32"], ["40", " avatar-40"]];
  return section("Avatars", "People are circles with the person glyph, until they have pictures; machines are rounded squares. Agents are violet with the bot glyph, until they have images; jobs, API keys, OAuth apps and workload identities are ink squares with a glyph (cog, key-round, server). A commit author with no account yet is a dashed circle until someone claims it.",
    [["Avatar", ".avatar"], ["Kind", ".avatar-unclaimed .avatar-agent .avatar-machine"], ["Size", ".avatar-16 .avatar-24 .avatar-32 .avatar-40"]],
    grid(["Kind", ...sizes.map(([s]) => s)], kinds.map(([name, cls, content]) => [name, ...sizes.map(([, size]) => h("span", { class: cls + size, role: "img", "aria-label": name },
      content instanceof Node ? content.cloneNode(true) : content))])),
    h("div", { class: "specimens-row" }, [["cog", "A job"], ["key-round", "An API key"], ["server", "An app or a workload"]].map(([glyph, label]) =>
      h("span", { class: "avatar avatar-32 avatar-machine", role: "img", "aria-label": label, title: label }, icon(glyph)))));
}

// principals draws Principal, a person and an agent as every page names one, each opening its Principal card on hover
// or focus, and the two cards as drawn in place.
function principals() {
  const noa = { id: "noa", displayName: "Noa Levi", username: "noa" };
  const builder = { id: "builder", displayName: "Builder", username: "builder", description: "Implements issues and branch requests" };
  const card = (avatarClass, glyph, p, kind) => h("div", { class: "principal-card" },
    h("div", { class: "principal-card-head" }, h("span", { class: avatarClass + " avatar-40", "aria-hidden": "true" }, icon(glyph)),
      h("div", { class: "principal-card-names" }, h("span", { class: "principal-card-name" }, p.displayName), h("span", { class: "principal-card-username" }, "@" + p.username))),
    h("div", { class: "principal-card-kind" }, icon(glyph), kind), p.description ? h("p", { class: "principal-card-description" }, p.description) : null);
  return section("Principal", "A person or an agent wherever a page names one: its avatar and its name, the whole a link to its page (a person's is /@username), its name underlined on hover. Hovering or focusing it opens its Principal card 8px below it: who it is, its @username, what it is and an agent's description.",
    [["Principal", ".principal"], ["Principal card", ".principal-card"]],
    h("div", { class: "specimens-row" }, principal(noa), principal(builder, { agent: true })),
    h("div", { class: "specimens-row" }, card("avatar", "user", noa, "Person"), card("avatar avatar-agent", "bot", builder, "Agent of Kfirs")));
}

function inputs() {
  const field = (label, input, help) => h("label", { class: "field" }, h("span", { class: "field-label" }, label), input, h("span", { class: "field-help" }, help));
  return section("Inputs", "A text field is a label above a 32px field, with optional helper or error text below. Placeholder text is a hint, never the label. Errors say what to do, in status/danger colour, next to the field.",
    [["Input", ".field .field-label .input .field-help"]],
    h("div", { class: "specimens-fields" },
      field("Label", h("input", { class: "input", placeholder: "Placeholder" }), "Helper text"),
      field("Focus it", h("input", { class: "input", value: "Value" }), "Click the field to see its focus"),
      field("Label", h("input", { class: "input", placeholder: "Placeholder", "aria-invalid": "true" }), "Say what to do about the error"),
      field("Label", h("input", { class: "input", placeholder: "Placeholder", disabled: true }), "Helper text"),
      field("Search", h("span", { class: "input" }, icon("search"), h("input", { type: "search", placeholder: "Filter issues" })), "Show icon, for search")));
}

function forms() {
  const field = (label, control, help) => h("label", { class: "field" }, h("span", { class: "field-label" }, label), control, help ? h("span", { class: "field-help" }, help) : null);
  const select = (attrs = {}) => h("span", { class: "select" }, h("select", attrs, ["Anthropic", "OpenAI", "A local model"].map((m) => h("option", {}, m))));
  const textarea = (attrs = {}) => h("textarea", { class: "textarea", ...attrs }, "Work the issue or the branch you are given. Open a branch named after the issue, keep commits small, and ask in the chat before changing an API.");
  const check = (cls, type, label, attrs) => h("label", { class: cls }, h("input", { type, name: cls, ...attrs }), label);
  // The switch draws the choice at once; the settings page is where a failed save is reported.
  const choices = themes.map((t) => h("button", { type: "button", onclick: () => setTheme(t).catch(() => {}) }, t[0].toUpperCase() + t.slice(1)));
  const pressed = () => choices.forEach((c, i) => c.setAttribute("aria-pressed", themes[i] === theme() ? "true" : "false"));
  pressed();
  onThemeChange(() => { if (choices[0].isConnected) pressed(); });
  return section("Forms", "Select, Checkbox, Radio, Textarea and Segmented control follow Input: label above the control, 32px controls, radius/md, border/strong at rest, border/focus with the Focus/Ring effect when focused, status/danger when in error. The segmented control is the theme switch and any short exclusive choice, with a count after each option where they count what they show; the first one switches the Console's theme.",
    [["Select", ".select"], ["Textarea", ".textarea"], ["Checkbox", ".checkbox"], ["Radio", ".radio"], ["Option", ".options .option .option-helper"], ["Segmented control, Show counts", ".segmented .segmented-count"]],
    h("div", { class: "specimens-fields" },
      field("Label", select()), field("Focus it", select()), field("Label", select({ "aria-invalid": "true" }), "Say what to do about the error"), field("Label", select({ disabled: true }))),
    h("div", { class: "specimens-fields" },
      field("Label", textarea()), field("Focus it", textarea()), field("Label", textarea({ "aria-invalid": "true" }), "Say what to do about the error"), field("Label", textarea({ disabled: true }))),
    h("div", { class: "specimens-row" },
      h("div", { class: "specimens-stack" }, check("checkbox", "checkbox", "Label", {}), check("checkbox", "checkbox", "Label", { disabled: true }),
        check("checkbox", "checkbox", "Label", { checked: true }), check("checkbox", "checkbox", "Label", { checked: true, disabled: true })),
      h("div", { class: "specimens-stack" }, check("radio", "radio", "Option", {}), check("radio", "radio", "Option", { disabled: true }),
        check("radio", "radio", "Option", { checked: true }), h("label", { class: "radio" }, h("input", { type: "radio", name: "radio-disabled", checked: true, disabled: true }), "Option")),
      h("div", { class: "options" }, radioOption("option", "all", "Option", true, "What it means"), radioOption("option", "one", "Option", false, "What it means")),
      h("div", { class: "segmented specimens-segmented", role: "group", "aria-label": "Theme" }, choices),
      h("div", { class: "segmented", role: "group", "aria-label": "Branches shown" },
        [["Active", "12", "true"], ["Archived", "48", "false"]].map(([label, count, pressed]) => h("button", { type: "button", "aria-pressed": pressed }, label, h("span", { class: "segmented-count" }, count))))));
}

function tabs() {
  const tab = (label, selected, count) => h("button", { class: "tab", type: "button", role: "tab", "aria-selected": selected ? "true" : "false" }, label, count ? h("span", { class: "tab-count" }, count) : null);
  return section("Tabs", "Tabs switch between views of the same object (a branch's Overview, Commits, Files, Chat). The selected tab is ink with a 2px underline; the others are muted. A count says how many items wait behind a tab.",
    [["Tab", ".tab-bar .tab .tab-count"]],
    h("div", { class: "tab-bar", role: "tablist" }, tab("Overview", true), tab("Commits", false, "12"), tab("Files"), tab("Chat", false, "3")));
}

function steps() {
  return section("Steps", "Steps number what to do in order, in an MDX page or an issue's description. Each step's number sits in a circle, with a line down to the next step.",
    [["Steps, Steps/Item", ".steps"]],
    h("div", { class: "steps" }, h("ol", {}, ["Push the branch.", "Wait for its jobs to pass.", "Turn on auto-merge."].map((step) => h("li", {}, step)))));
}

function menus() {
  const item = (glyph, label, extra = {}, ...after) => h("button", { class: "menu-item", type: "button", role: "menuitem", ...extra }, icon(glyph), label, ...after);
  // several is a check button over three roles whose save only pauses, so the specimen shows its saving state.
  const several = checkButton({ choices: ["Owner", "Member", "Release manager"].map((name, i) => ({ id: name, name, checked: i === 1 })), empty: "No role",
    save: () => new Promise((resolve) => setTimeout(resolve, 1500)), "aria-label": "Roles: change them" });
  return section("Menus", "Menus hold secondary actions behind a button or a right click. Items are 32px, icon then label then an optional shortcut. Destructive items come last, after a divider, in danger colour. A value of several choices (roles, labels) is a check button: its menu stays open through the picks and saves them once it closes, Escape closes it without saving. A choice that only some of several objects have shows a dash, Mixed. Every menu that saves by itself, single-choice ones too, shows its button saving, the new value beside a spinning loader-circle, until the save ends; a menu inside a form that saves as a whole doesn't.",
    [["Menu", ".menu"], ["Menu item", ".menu-item .menu-shortcut"], ["Tone=Danger", ".menu-item-danger"], ["Mixed", "aria-checked=mixed"], ["Divider", ".menu-divider"],
      ["Menu heading", ".menu-heading"], ["Menu note", ".menu-note"], ["Menu panel", ".menu-panel"]],
    h("div", { class: "specimens-row" },
      h("div", { class: "menu specimens-menu", role: "menu" }, item("pencil", "Rename branch"), item("link", "Copy link", {}, h("span", { class: "menu-shortcut" }, "⌘L")), item("copy", "Copy SHA"),
        h("hr", { class: "menu-divider" }), item("archive", "Archive branch"), Object.assign(item("trash-2", "Delete repository"), { className: "menu-item menu-item-danger" })),
      h("div", { class: "menu specimens-menu", role: "menu" }, item("user", "Owner", { role: "menuitemradio", "aria-checked": "true" }), item("user", "Member", { role: "menuitemradio", "aria-checked": "false" }),
        item("user", "Guest", { role: "menuitemradio", "aria-checked": "false", disabled: true })),
      h("div", { class: "menu specimens-menu", role: "menu" }, [["bug", "true"], ["docs", "mixed"], ["design", "false"]].map(([label, checked]) =>
        h("button", { class: "menu-item", type: "button", role: "menuitemcheckbox", "aria-checked": checked }, label))),
      h("div", { class: "menu specimens-menu", role: "menu" }, h("div", { class: "menu-heading" }, "Shared with Kfirs"), item("pin", "Bugs this week"), item("layers", "Ready to review"),
        h("p", { class: "menu-note" }, "A note says what the items above can't.")),
      h("div", { class: "menu menu-panel specimens-menu" }, h("button", { class: "btn btn-sm", type: "button" }, "Status", icon("chevron-down")),
        h("p", { class: "menu-note" }, "A panel holds fields instead of items.")), several));
}

// keyLink is an issue's key as the specimens show it, the link to the issue's page.
const keyLink = (key) => h("a", { class: "issue-key-link", href: "#" }, h("code", {}, key));
// issueCard is an Issue card specimen, with a property of each kind.
const issueCard = (key, subject, state = "") => h("article", { class: "issue-card" + state }, h("div", { class: "issue-card-head" }, keyLink(key),
  h("span", { class: "tag tone-warning" }, icon("arrow-left"), h("span", {}, "Blocked by KF-57")), h("span", { class: "avatar" }, icon("user"))), h("span", { class: "issue-card-title" }, subject),
h("div", { class: "issue-card-properties" }, h("span", {}, icon("signal-high"), "High"), h("span", { title: "Estimate" }, icon("ruler"), "M"), h("span", {}, icon("folder-git-2"), h("code", {}, "cobranch"))),
h("div", { class: "issue-card-labels" }, h("span", { class: "tag tone-warning" }, "security"), h("span", { class: "tag tone-info" }, "api")),
h("div", { class: "issue-card-branch" }, icon("git-branch"), h("a", { href: "#" }, "feature/push-worker"), h("span", {}, "Reviewed")));
// epicLine leads an epic's key with the icon that tells it from an issue.
const epicLine = (key) => { const el = icon("boxes", "Epic"); el.className += " epic-icon"; return [el, keyLink(key)]; };
// progress is how far an epic is, as a cell and a card show it: a Meter, percent of it full, then the words for it.
const progress = (percent, words) => [h("span", { class: "meter-share meter-success" }, h("span", { class: "meter-bar", style: "width: " + percent + "%" })), h("span", {}, words)];
// groupRow is a Table/Group row specimen: a group of a tree table at level 1 or 2, open or closed.
const groupRow = (level, open, label, count) => h("tr", { class: "table-group-row" + (level === 2 ? " table-group-row-level-2" : "") }, h("td", { colspan: "3" },
  h("button", { class: "table-group-toggle", type: "button", "aria-expanded": String(open) }, icon(open ? "chevron-down" : "chevron-right"),
    h("span", { class: "table-group-label" }, label), h("span", { class: "table-group-count" }, String(count)))));

function tables() {
  const rows = [["feature/push-worker", branchStatuses.processing, h("span", { class: "avatar" }, icon("user")), "Noa Levi", "2 minutes ago"],
    ["agent/eng-212-annotations", branchStatuses.ready, h("span", { class: "avatar avatar-agent" }, icon("bot")), "Reviewer", "1 hour ago"],
    ["fix/sign-in-redirect", branchStatuses.blocked, h("span", { class: "avatar avatar-unclaimed" }, icon("user")), "dana@example.com", "Yesterday"]];
  return section("Tables", "Tables list objects of one kind: branches, commits, members. Header cells sit on bg/sunken; body rows are divided by border/subtle and hovered. SHAs, paths and branch names are mono. A cell may hold a badge, an avatar or a button instead of text.",
    [["Table/Header cell, Table/Cell", ".table"], ["Kind=Muted", ".cell-muted"], ["Kind=Mono", ".cell-mono"]],
    h("table", { class: "table" }, h("thead", {}, h("tr", {}, ["Branch", "Status", "Author", "Updated"].map((t) => h("th", {}, t)))),
      h("tbody", {}, rows.map(([branch, status, avatar, who, when]) => h("tr", {}, h("td", { class: "cell-mono" }, branch), h("td", {}, badge(status)),
        h("td", {}, h("span", { class: "cell-person" }, avatar, who)), h("td", { class: "cell-muted" }, when))))));
}

function surfaces() {
  const close = () => h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Close", title: "Close" }, icon("x"));
  const dialog = (title, body, action, attrs = {}) => h("dialog", { class: "dialog", ...attrs },
    h("div", { class: "dialog-header" }, h("h2", { class: "dialog-title" }, title), close()), h("div", { class: "dialog-body" }, h("p", {}, body)),
    h("div", { class: "dialog-footer" }, h("button", { class: "btn", type: "button" }, "Cancel"), action));
  const modal = dialog("Delete repository?", "website, its 12 branches and its 48 issues are deleted for everyone in the organization. This cannot be undone.",
    h("button", { class: "btn btn-danger", type: "button" }, "Delete"));
  for (const b of modal.querySelectorAll("button")) b.addEventListener("click", () => modal.close());
  modal.addEventListener("click", (e) => { if (e.target === modal) modal.close(); });
  const banners = [["info", "info"], ["success", "circle-check"], ["warning", "triangle-alert"], ["danger", "circle-x"]].map(([tone, glyph]) =>
    h("div", { class: "banner banner-" + tone, role: tone === "danger" ? "alert" : "status" }, icon(glyph),
      h("div", { class: "banner-text" }, h("span", { class: "banner-title" }, "Banner title"), h("p", {}, "What happened and what to do about it, in a sentence.")),
      tone === "warning" ? h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Action") : null, close()));
  return section("Surfaces", "Containers and overlays: the card every list and table sits in, the dialog, banners for inline messages, the empty state, the tooltip and the page header. Spacing, radius and colour are tokens; a page composes these and writes no surface CSS of its own.",
    [["Card", ".card .card-header .card-title .card-meta .card-body, a link in .card-header"], ["Dialog", ".dialog .dialog-header .dialog-title .dialog-body .dialog-footer"], ["Banner", ".banner .banner-info .banner-success .banner-warning .banner-danger"],
      ["Empty state", ".empty .empty-icon .empty-title .empty-description .empty-centred"], ["Tooltip", ".tooltip [data-tooltip]"], ["Page header", ".page-header .page-header-title .page-header-description .page-header-actions"]],
    h("div", { class: "specimens-row" },
      h("div", { class: "card specimens-card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Card title"), h("span", { class: "card-meta" }, "12 items"),
        h("button", { class: "btn btn-sm", type: "button" }, "Action")),
        h("div", { class: "card-body" }, "The card holds a table, a list of rows or a form. When the card holds only a table, the table is the card: no header, no padding.")),
      h("div", { class: "card specimens-card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Repositories"), h("a", { href: "#" }, "View all")),
        h("div", { class: "card-body" }, "A header's action may be a link, to the whole of what the card shows part of.")),
      dialog("Dialog title", "What the dialog asks or shows. Keep it to a sentence or two; a form goes here as fields with labels above them.",
        h("button", { class: "btn btn-primary", type: "button" }, "Save"), { open: true })),
    h("div", { class: "specimens-row" }, h("button", { class: "btn", type: "button", onclick: () => modal.showModal() }, "Open a dialog over the scrim"), modal),
    h("div", { class: "specimens-stack specimens-banners" }, banners),
    h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("folder-git-2")), h("h2", { class: "empty-title" }, "Nothing here yet"),
      h("p", { class: "empty-description" }, "Say what would fill this, and how. One or two sentences, centred."), h("button", { class: "btn btn-primary", type: "button" }, icon("plus"), "Add one")),
    h("div", { class: "specimens-row" }, h("span", { class: "tooltip" }, "Tooltip"),
      h("button", { class: "icon-btn", type: "button", "aria-label": "Copy the SHA", "data-tooltip": "Copy the SHA" }, icon("copy")), h("span", { class: "specimens-head" }, "Hover or focus the button")),
    h("header", { class: "page-header" }, h("div", { class: "page-header-text" }, h("h1", { class: "page-header-title" }, "Page title"),
      h("p", { class: "page-header-description" }, "One line on what the page holds or where it stands.")),
      h("div", { class: "page-header-actions" }, h("button", { class: "btn", type: "button" }, "Secondary"), h("button", { class: "btn btn-primary", type: "button" }, icon("plus"), "Primary"))));
}

// figures are a Stat in each tone a counter takes, and a Chart/Bars of the last fortnight in each of its tones.
function figures() {
  const fortnight = Array.from({ length: 14 }, (_, i) => {
    const d = new Date();
    d.setDate(d.getDate() - 13 + i);
    return { date: day(d), value: [3, 6, 4, 8, 7, 10, 5, 12, 9, 14, 10, 7, 12, 16][i] };
  });
  const chart = (title, tone) => {
    const card = bars(title, tone, fortnight.reduce((n, d) => n + d.value, 0) + " in 14 days", fortnight, (d) => d.value, (d) => d.value + " tasks");
    card.classList.add("specimens-card");
    return card;
  };
  const today = fortnight.map((d, i) => ({ ...d, value: i === fortnight.length - 1 ? 7 : 0 }));
  const single = bars("Tasks per day", "ai", "7 in 14 days", today, (d) => d.value, (d) => d.value + " tasks");
  single.classList.add("specimens-card");
  return section("Figures", "Counters and charts of what an organization did. A Stat is a counter on the surface: its label with an icon, its value, and a Badge/Quiet that says more, in a tone only when it asks for attention. A Chart/Bars is a card of a value by day, a bar a day in Info, AI or Accent, its total in the header; pointing at a bar or focusing it turns it fg/default and says its day and value. While at most one day has a value, it shows a counter of it over its day instead of a lone bar.",
    [["Stat", ".stat .stat-label .stat-value"], ["Chart/Bars", ".chart-bars .chart-bars-plot .chart-bars-bar .chart-bars-axis .chart-bars-tooltip .chart-bars-counter .chart-bars-counter-value .tone-ai .tone-accent"]],
    h("div", { class: "specimens-fields" }, stat("Open issues", "circle-dot", "24", "+3 this month", "neutral"), stat("Branches ready", "git-branch", "3", "2 blocked", "warning"),
      stat("Agents working", "bot", "2 of 3", "5 tasks queued", "ai")),
    h("div", { class: "specimens-row" }, chart("Tasks per day", "ai"), chart("Spend per day", "accent"), chart("Job minutes per day", "info")),
    h("div", { class: "specimens-row" }, single));
}

function patterns() {
  const toned = (el, tone) => { el.classList.add("tone-" + tone); return el; };
  const text = (title, meta, cls = "row-title") => h("div", { class: "row-text" }, h("span", { class: cls }, title), h("span", { class: "row-meta" }, meta));
  const ghost = (glyph, label) => h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": label, title: label }, icon(glyph));
  // commitSample is a short SHA in running text, which links its commit's page (commitLink in lib/format.js).
  const commitSample = (sha) => h("a", { class: "commit-link", href: "#" }, sha);
  // named is a branch row's text: its name with Copy branch name, over its meta.
  const named = (name, meta) => h("div", { class: "row-text" }, h("span", { class: "row-name" }, h("span", { class: "row-title" }, name), ghost("copy", "Copy branch name " + name)),
    h("span", { class: "row-meta" }, meta));
  const annotation = (s) => h("li", { class: "annotation-row" }, h("span", { class: "tone-" + s.tone }, icon(s.icon, s.word)), h("a", { class: "row-title", href: "#" }, "ci/test"),
    h("span", { class: "row-description" }, "412 tests passed"), h("span", { class: "avatar avatar-machine", role: "img", "aria-label": "A job" }, icon("cog")),
    h("span", { class: "row-aside" }, "1m 12s"));
  return section("Patterns", "Rows that recur across screens, composed from the components above. Lists are rows on bg/surface inside a border/default card with radius/lg; each row is divided by border/subtle.",
    [["Commit row", ".commit-row .row-branch"], ["Annotation row", ".annotation-row"], ["Branch row", ".branch-row .row-name"], ["Archived branch row", ".archived-branch-row .row-name"], ["Repository row", ".repository-row"], ["Issue row", ".issue-row"], ["Member row", ".member-row"], ["the list", ".list .row-text .row-title .row-meta"],
      ["Section header", ".section-header .section-header-title .section-header-description"], ["Filters", ".filters .filters-count"], ["Card/Row", ".card-row .card-row-wrapped .card-row-text .card-row-title .card-row-meta .card-row-actions .card-row-label"],
      ["Card/Footer", ".card-footer"], ["Card Tone", ".card-success .card-danger"], ["Meter", ".meter .meter-share .meter-bar .meter-warning .meter-danger .meter-success"], ["Resize handle", ".resize-handle .resize-handle-grip"],
      ["Table/Cell Number, Actions, Two lines", ".cell-number .cell-actions .cell-two-lines"], ["Table/Cell Issue, Person, Unassigned, Branch", ".cell-issue .issue-key-link .cell-issue-subject .cell-person .cell-unassigned .cell-branch"],
      ["Table/Cell Menu, Tags, Progress", ".cell-menu .cell-tags .cell-progress"], ["an epic's icon", ".epic-icon"], ["Table/Group header", ".table-group-header .table-group-label .table-group-count"],
      ["Table/Group row", ".table-group-row .table-group-row-level-2 .table-group-toggle"], ["a column's resize edge", ".table-resize"],
      ["Board/Cell", ".board-cell .board-cell-over"], ["Issue card", ".issue-card .issue-card-head .issue-card-title .issue-card-epic .issue-card-progress .issue-card-properties .issue-card-labels .issue-card-branch .issue-card-selected .issue-card-dragging"],
      ["Table/Row Muted, Selected, Dragging", ".row-muted .row-selected .row-dragging"], ["Drop line", ".drop-line-before .drop-line-after"], ["Copy field", ".copy-field"], ["Fact row", ".facts .fact-row .fact-label .fact-value .fact-mixed .fact-row-person .fact-person .fact-person-name .fact-person-email .fact-row-code .fact-row-who"], ["Activity/Event", ".event-row"],
      ["Swatch", ".swatches .swatch .is-chosen"], ["Pattern/File row", ".file-row .file-row-lead .file-row-text .file-row-name .file-row-meta .file-row-actions"], ["Pattern/Agent row", ".agent-row"], ["Pattern/Reviewer row", ".reviewer-row .principal .reviewer-row-detail"], ["Activity/Item", ".activity-list .activity-item"],
      ["Run/Step row", ".step-row .step-row-name .step-row-time .step-row-quiet"], ["Log/Line", ".log .log-line .log-time .log-text .log-note"],
      ["Pattern/Inline code", ".inline-code .code-marks-box .code-marks .code-marks-span"], ["Branch link", ".branch-link .tone-merged"], ["Subject line", ".subject-line"], ["Draft comment", ".draft-comment .draft-comment-header .draft-comment-text"]],
    h("ul", { class: "list" },
      h("li", { class: "commit-row" }, h("span", { class: "avatar avatar-24" }, icon("user")), text("Hand pushes to the push worker before returning", "Noa Levi committed 12 minutes ago"),
        h("a", { class: "row-branch", href: "#" }, icon("archive"), "feature/push-worker"), ghost("copy", "Copy branch name feature/push-worker"), h("span", { class: "row-icons" }, [annotationStatuses.successful, annotationStatuses.successful, annotationStatuses.in_progress].map((s) => h("span", { class: "tone-" + s.tone }, icon(s.icon, s.word)))),
        h("code", { class: "row-mono" }, "9f3c2e1"), ghost("copy", "Copy the SHA"))),
    h("ul", { class: "list" }, Object.values(annotationStatuses).map(annotation)),
    h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Steps"), h("span", { class: "card-meta" }, "4m 12s")),
      [["circle-check", "success", "cobranch-checkout", "6s"], ["circle-x", "danger", "test", "2m 40s", true], ["loader-circle", "info", "build", "17s"], ["circle-dashed", null, "deploy"], ["file-code", null, "Definition"]]
        .map(([glyph, tone, name, time, selected]) => h("a", { class: "step-row" + (tone ? "" : " step-row-quiet"), href: "#", "aria-current": String(Boolean(selected)) },
          tone ? toned(icon(glyph), tone) : icon(glyph), h("span", { class: "step-row-name" }, name), time ? h("span", { class: "step-row-time" }, time) : null))),
    h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "test"), h("span", { class: "card-meta" }, "2m 40s · exited 1"),
      h("span", { class: "badge-quiet tone-info" }, "Live"), h("a", { class: "btn btn-ghost btn-sm", href: "#" }, "Raw")),
      h("div", { class: "log" }, [["0:14", "go test -race ./..."], ["0:27", [h("span", { class: "tone-success" }, "ok"), "   cobranch.dev/internal/services/auth  1.204s"]],
        ["1:32", h("span", { class: "tone-danger log-bold" }, "--- FAIL: TestAcknowledgeAfterStatus (0.42s)")]]
        .map(([time, text]) => h("div", { class: "log-line" }, h("span", { class: "log-time" }, time), h("span", { class: "log-text" }, text))))),
    h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "lint")),
      h("div", { class: "log" }, h("p", { class: "log-note" }, "This installation keeps no logs: it has no object store for them."))),
    h("div", { class: "specimens-fields" }, h("p", {}, "Where does ", h("code", { class: "inline-code" }, "writeStatus"), " keep the branch status?"),
      (() => { const t = textarea({ rows: 2, "aria-label": "Inline code as it is typed" }); t.value = "Is `ask.busy` covered by a test?"; return markCode(t); })()),
    h("div", { class: "specimens-row" }, [["merged", "#398"], ["success", "kfirs/website#87"], ["danger", "#412"], ["info", "#415"], ["neutral", "#416"]].map(([tone, reference]) =>
      h("a", { class: "branch-link", href: "#" }, toned(icon("git-branch"), tone), reference))),
    h("div", { class: "specimens-row" }, Object.values(issueStatuses).map((s, n) => h("a", { class: "branch-link", href: "#" }, statusIcon(s), "ACME-" + (42 + n)))),
    h("p", {}, subjectLine("Show pushes before `git push` returns, **not** after")),
    h("div", { class: "draft-comment" }, h("div", { class: "draft-comment-header" }, h("span", { class: "tag tone-info" }, "Draft"), h("span", { class: "muted" }, "Sent with your review"),
      h("span", { class: "spacer" }), h("button", { class: "btn btn-sm btn-ghost", type: "button" }, "Edit"), h("button", { class: "btn btn-sm btn-ghost", type: "button" }, "Remove")),
      h("p", { class: "draft-comment-text" }, "Agreed: the ack stays last. The next push writes the graph, recomputes, then acknowledges.")),
    h("ul", { class: "list" },
      h("li", { class: "branch-row" }, icon("git-branch"), named("feature/push-worker", "#412 · into main · 4 commits · updated 2 minutes ago by Noa Levi"), badge(branchStatuses.processing),
        h("span", { class: "avatar" }, icon("user")), h("span", { class: "row-aside" }, icon("message-square", "Messages"), " 8")),
      h("li", { class: "archived-branch-row" }, icon("archive"), named("feature/push-worker", "#412 · Archived by Arik Kfir 2 days ago · merged by Noa Levi"), badge(branchStatuses.merged),
        h("span", { class: "avatar" }, icon("user")), h("button", { class: "btn btn-ghost btn-sm", type: "button" }, icon("archive-restore"), "Restore"))),
    h("ul", { class: "list" },
      h("li", { class: "repository-row" }, icon("folder-git-2"), h("div", { class: "row-text" }, h("span", { class: "row-title" }, "website"),
        h("span", { class: "row-description" }, "The project's website and its docs."), h("span", { class: "row-meta" }, "12 branches · 2 ready to merge · updated 5 minutes ago")),
        h("span", { class: "tag" }, "Private"))),
    h("ul", { class: "list" },
      h("li", { class: "issue-row" }, h("span", { class: "tone-neutral" }, icon("circle", "Open")), h("code", { class: "row-mono" }, "DEV-42"), h("span", { class: "row-title" }, "Issue title"),
        h("span", { class: "tag tone-info" }, "Git"), h("span", { class: "row-branch" }, icon("git-branch"), "feature/push-worker"), h("span", { class: "avatar" }, icon("user")))),
    h("ul", { class: "list" },
      h("li", { class: "member-row" }, h("span", { class: "avatar avatar-32" }, icon("user")), text("Noa Levi", "noa@example.com"), h("span", { class: "row-aside" }, "Joined Oct 2026"),
        h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Owner", icon("chevron-down")), ghost("ellipsis", "More actions"))),
    h("header", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Section title"),
      h("p", { class: "section-header-description" }, "One line on what the section holds.")), h("button", { class: "btn", type: "button" }, icon("pencil"), "Action")),
    h("div", { class: "filters" }, h("div", { class: "input" }, icon("search"), h("input", { type: "search", placeholder: "Filter by name", "aria-label": "Filter by name" })),
      h("span", { class: "filters-count" }, "5 keys · 1 revoked")),
    h("section", { class: "card" },
      h("div", { class: "card-row" }, icon("key-round"), h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, "Owner", h("span", { class: "tag" }, "Built-in")),
        h("span", { class: "card-row-meta" }, "Everything · 2 hold it")), h("div", { class: "card-row-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "View"))),
      h("div", { class: "card-row", "aria-selected": "true" }, icon("key-round"), h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, "Reviewer", h("span", { class: "tag tone-info" }, "Custom")),
        h("span", { class: "card-row-meta" }, "4 permissions · nobody holds it")), h("div", { class: "card-row-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, icon("pencil"), "Edit"),
        h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Delete"))),
      h("div", { class: "card-row card-row-wrapped" }, icon("globe"), h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, "Public"),
        h("span", { class: "card-row-meta" }, "Anyone reads its code and history, jobs and their logs, deliveries, issues, chats, reviews and the artifacts marked public: a wrapped meta takes as many lines as it needs.")),
        h("span", { class: "tag tone-info" }, icon("globe"), "Public"), h("div", { class: "card-row-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Make private…"))),
      h("div", { class: "card-row" }, h("span", { class: "card-row-label" }, "Organization"), h("div", { class: "card-row-picks" },
        h("label", { class: "checkbox" }, h("input", { type: "checkbox", checked: true }), "Read the organization"), h("label", { class: "checkbox" }, h("input", { type: "checkbox" }), "Manage members"))),
      h("footer", { class: "card-footer" }, h("button", { class: "btn", type: "button" }, "Discard"), h("button", { class: "btn btn-primary", type: "button" }, "Save"))),
    ["success", "danger"].map((t) => h("section", { class: "card card-" + t }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, t === "success" ? "Key made" : "Danger zone")),
      h("div", { class: "card-body" }, t === "success" ? "A card that announces a thing done, shown once." : "Steps that can't be undone."))),
    h("section", { class: "card" }, [["", 0.41, "1,240 of 3,000"], [" meter-warning", 0.87, "2,610 of 3,000"], [" meter-danger", 1, "3,000 of 3,000"], [" meter-success", 1 / 3, "1 of 3", "Files viewed"]].map(([t, share, value, label = "Job minutes"]) =>
      h("div", { class: "card-row" }, h("div", { class: "meter" + t }, h("div", { class: "meter-head" }, h("span", { class: "meter-label" }, label), h("span", { class: "meter-value" }, value)),
        h("div", { class: "meter-track" }, h("span", { class: "meter-bar", style: "width: " + share * 100 + "%" })), h("div", { class: "meter-share" + t }, h("span", { class: "meter-bar", style: "width: " + share * 100 + "%" })))))),
    h("div", { class: "resize-handle", role: "separator", tabindex: "0", "aria-orientation": "vertical", "aria-label": "Resize handle" }, h("span", { class: "resize-handle-grip" })),
    h("table", { class: "table" }, h("thead", {}, h("tr", {}, h("th", {}, "Repository"), h("th", { class: "cell-number" }, "Total"), h("th", { "aria-label": "Actions" }))),
      h("tbody", {}, h("tr", {}, h("td", { class: "cell-two-lines" }, h("span", {}, "deploy-bot"), h("code", {}, "cbk_…3hWH")), h("td", { class: "cell-number" }, "1.2 GiB"),
        h("td", { class: "cell-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Rotate"), h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Revoke"))),
        h("tr", { class: "row-muted" }, h("td", { class: "cell-two-lines" }, h("span", {}, "old-bot"), h("code", {}, "cbk_…9QxA")), h("td", { class: "cell-number" }, "revoked yesterday"), h("td", {})),
        h("tr", {}, h("td", { class: "cell-two-lines" }, icon("folder-git-2"), h("code", {}, "website"), h("span", {}, "The project's website and its docs, which a two-line cell with an icon truncates.")),
          h("td", { class: "cell-number" }, "4 · 2 ready"), h("td", {})),
        h("tr", { class: "row-selected" }, h("td", {}, "The row a pane shows"), h("td", { class: "cell-number" }, "340 MiB"), h("td", {})),
        h("tr", { class: "drop-line-before" }, h("td", {}, "The row a dragged one would come before"), h("td", { class: "cell-number" }, "12 MiB"), h("td", {})),
        h("tr", { class: "row-dragging" }, h("td", {}, "The row being dragged"), h("td", { class: "cell-number" }, "7 MiB"), h("td", {})))),
    h("table", { class: "table" }, h("thead", {}, h("tr", {}, h("th", {}, "Issue"), h("th", {}, "Assignee"), h("th", {}, "Branch"))),
      h("tbody", {}, h("tr", {}, h("td", {}, h("span", { class: "cell-issue" }, toned(icon("circle-dot", "Open"), "success"), keyLink("KF-42"),
        h("span", { class: "cell-issue-subject" }, "Show pushes in the UI before the Git client returns"), h("span", { class: "tag tone-info" }, "Git"))),
        h("td", {}, h("span", { class: "cell-person" }, h("span", { class: "avatar" }, icon("user")), "Noa Levi")), h("td", { class: "cell-mono" }, h("span", { class: "cell-branch" }, h("a", { href: "#" }, "feature/push-worker"), ghost("copy", "Copy branch name feature/push-worker")))),
        h("tr", {}, h("td", {}, h("span", { class: "cell-issue" }, toned(icon("circle-slash", "Canceled"), "neutral"), keyLink("KF-51"), h("span", { class: "cell-issue-subject" }, "Public repositories"))),
          h("td", {}, h("span", { class: "cell-unassigned" }, "Unassigned")), h("td", {}, h("span", { class: "cell-unassigned" }, "–"))))),
    h("table", { class: "table" }, h("thead", {}, h("tr", {}, h("th", {}, "Issue"), h("th", { style: "min-width: 160px" }, "Progress"))),
      h("tbody", {}, h("tr", {}, h("td", {}, h("span", { class: "cell-issue" }, epicLine("KF-70"), h("span", { class: "cell-issue-subject" }, "Sign in with a passkey"))),
        h("td", {}, h("span", { class: "cell-progress" }, progress(40, "2 of 5")))))),
    h("div", { class: "table-group-header" }, statusIcon(issueStatuses.in_progress), h("span", { class: "table-group-label" }, "In progress"), h("span", { class: "table-group-count" }, "2")),
    h("table", { class: "table" }, h("thead", {}, h("tr", {}, h("th", { draggable: "true" }, "Issue", h("span", { class: "table-resize", "aria-hidden": "true" })), h("th", {}, "Status"), h("th", {}, "Labels"))),
      h("tbody", {}, groupRow(1, true, "Todo", 1), groupRow(2, true, "Noa Levi", 1),
        h("tr", {}, h("td", {}, h("span", { class: "cell-issue" }, keyLink("KF-55"), h("span", { class: "cell-issue-subject" }, "CLI login"))),
          h("td", { class: "cell-menu" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, statusIcon(issueStatuses.todo), h("span", {}, "Todo"))),
          h("td", {}, h("span", { class: "cell-tags" }, h("span", { class: "tag tone-info" }, "cli"), h("span", { class: "tag tone-neutral" }, "docs")))),
        groupRow(1, false, "Backlog", 2))),
    h("div", { class: "specimens-row" }, h("div", { class: "board-cell" }, issueCard("KF-61", "Rotate API keys without a sign-out", " issue-card-selected"), issueCard("KF-42", "Show pushes before the client returns")),
      h("div", { class: "board-cell" }, h("article", { class: "issue-card" }, h("div", { class: "issue-card-head" }, epicLine("KF-70"), h("span", { class: "avatar" }, icon("user"))), h("span", { class: "issue-card-title" }, "Sign in with a passkey"),
        h("div", { class: "issue-card-progress" }, progress(40, "2 of 5"))),
      h("article", { class: "issue-card" }, h("div", { class: "issue-card-head" }, keyLink("KF-71")), h("span", { class: "issue-card-title" }, "Keep a passkey for each person"),
        h("div", { class: "issue-card-epic" }, icon("boxes"), subjectLine("Sign in with a passkey")))),
      h("div", { class: "board-cell board-cell-over" }, issueCard("KF-66", "Rotate a webhook's secret without losing an event", " issue-card-dragging"), issueCard("KF-67", "The card a dragged one would come after", " drop-line-after"))),
    h("section", { class: "card" }, h("div", { class: "facts" },
      h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, "Status"), h("div", { class: "fact-value" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, statusIcon(issueStatuses.in_progress), "In progress", icon("chevron-down")))),
      h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, "Priority"), h("div", { class: "fact-value" }, h("button", { class: "btn btn-ghost btn-sm", type: "button" }, icon("ellipsis"), h("span", { class: "fact-mixed" }, "Mixed"), icon("chevron-down")))),
      h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, "Created"), h("div", { class: "fact-value" }, "Oct 27, 2026 by Arik Kfir")),
      h("div", { class: "fact-row fact-row-person" }, h("span", { class: "fact-label" }, "Name"), h("div", { class: "fact-value" }, h("span", { class: "avatar avatar-32" }, icon("user")),
        h("div", { class: "fact-person" }, h("span", { class: "fact-person-name" }, "Noa Levi"), h("span", { class: "fact-person-email" }, "noa@example.com")))),
      h("div", { class: "fact-row fact-row-code" }, h("span", { class: "fact-label" }, "From task"), h("div", { class: "fact-value" }, "#16 · feature/push-worker")),
      h("div", { class: "fact-row fact-row-who" }, h("span", { class: "fact-label" }, "Generated by"), h("div", { class: "fact-value" },
        h("span", { class: "avatar avatar-agent" }, icon("bot")), h("span", {}, "Builder"))))),
    h("ol", { class: "list" }, h("li", { class: "event-row" }, h("span", {}, "Arik Kfir assigned Builder · moved it to In progress"), h("time", {}, "yesterday"))),
    h("div", { class: "swatches" }, ["info", "success", "warning", "danger"].map((tone, i) =>
      h("span", { class: "swatch" + (i === 0 ? " is-chosen" : "") }, h("span", { class: "tag tone-" + tone }, icon("check"), h("span", {}, "bug"))))),
    copyField("Your new key", "cbk_live_3f9a2c7e1b4d8e60f1a2b3c4d5e6f7a8", "Shown once. Copy it now; Cobranch keeps only its hash."),
    h("section", { class: "card" }, [["push-timeout.png", "Picture · 44 KiB · Arik Kfir, yesterday", true, true], ["push-worker.log", "Text · 1.8 MiB · Builder, 12 minutes ago", true],
      ["customer-report.pdf", "File · 640 KiB · Arik Kfir, 2 minutes ago", false]].map(([name, meta, open, picture]) => h("div", { class: "file-row" },
      h("span", { class: "file-row-lead" }, picture ? h("img", { src: "data:image/svg+xml," + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 32"><path fill="#0d1520" d="M0 0h48v32H0z"/></svg>'), alt: "" }) : icon("file")),
      h("div", { class: "file-row-text" }, h("a", { class: "file-row-name", href: "#" }, name), h("span", { class: "file-row-meta" }, meta)),
      h("div", { class: "file-row-actions" }, h("span", { class: "tag" }, icon(open ? "users" : "lock"), open ? "Everyone who reads this issue" : "Its own access"),
        open ? null : h("button", { class: "btn btn-ghost btn-sm", type: "button" }, "Open to readers"), ghost("ellipsis", "More for " + name))))),
    h("ul", { class: "list" }, [["Builder", "Implementing KF-57 on agent/kf-57-annotation-api", "Working", "info"], ["Reviewer", "Reviews every push", "Watching", "ai"],
      ["Researcher", "Waiting for a task", "Idle", "neutral"]].map(([name, does, word, tone]) => h("li", { class: "agent-row" }, h("span", { class: "avatar avatar-agent avatar-24" }, icon("bot")),
      text(name, does), h("span", { class: "tag tone-" + tone }, word)))),
    h("ul", { class: "list" }, [["circle-x", "danger", "dana", true, ["Hasn’t reviewed ", commitSample("9f3c2e1")], null],
      ["circle-alert", "warning", "Security", true, ["Changes requested on ", commitSample("9f3c2e1"), " · task #14"], "Review again"],
      ["loader-circle", "info", "Migrations", false, ["Reviewing ", commitSample("9f3c2e1"), " · task #16"], null],
      ["circle-pause", "neutral", "Reviewer", false, "Waiting for a member to start it · task #15", "Start review"]].map(([glyph, tone, name, required, detail, action]) =>
      h("li", { class: "reviewer-row" }, toned(icon(glyph), tone), principal({ id: name, displayName: name, username: name.toLowerCase() }, { agent: name !== "dana" }), required ? h("span", { class: "tag" }, "Required") : null,
        h("span", { class: "reviewer-row-detail" }, detail), action ? h("button", { class: "btn btn-ghost btn-sm", type: "button" }, action) : null))),
    h("section", { class: "card" }, h("ol", { class: "activity-list" },
      h("li", { class: "activity-item" }, h("span", { class: "avatar" }, icon("user")), h("span", {}, "Noa Levi approved ", commitSample("3c9d0e2"), " on fix/sign-in-redirect"), h("time", {}, "4 min")),
      h("li", { class: "activity-item" }, h("span", { class: "avatar avatar-machine" }, icon("cog")), h("span", {}, "Job deliver synced environment main to ", commitSample("9f3c2e1")), h("time", {}, "1 h")))));
}

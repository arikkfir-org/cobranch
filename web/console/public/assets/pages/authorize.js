import { logo } from "../lib/brand.js";
import { answerOf, appHost, cantAsk, managesInstallation, onThisComputer, sendsTo } from "../lib/consent.js";
import { app, h } from "../lib/dom.js";
import { avatar, icon } from "../lib/icons.js";
import { leave } from "../lib/pane.js";
import { base, config, me, orgs } from "../lib/state.js";
import { showSignIn } from "./sign-in.js";

// The consent page (Authorize): where the Auth server sends a person whom an app, such as Claude, asks to act as,
// with the request's token, /authorize/<token>. It names the app, where it is from and where it sends them back to,
// and asks what it may do, read only or read and write, or, to an administrator (Authorize · Administrator), run the
// installation too, and where, in all their organizations or only those they pick, which an app that runs the
// installation never is; their answer goes to the Auth server, which sends them back to the app. A request the Auth
// server couldn't put to them comes as /authorize?error=<code>&client=<its client ID>, and the page says why
// (Authorize · Can't ask). A signed-out viewer signs in first, and comes back here.

// path is the page's own path for a request, which a sign-in returns to.
const path = (token) => "/authorize/" + encodeURIComponent(token);

// showAuthorize draws the consent page for the route's parts after /authorize.
export async function showAuthorize(rest) {
  const params = new URLSearchParams(location.search);
  const token = rest[0];
  if (params.get("error") || !token) return showCantAsk(params.get("error") || "expired", params.get("client"));
  if (!me) return showSignIn(path(token));
  let read;
  try {
    read = await fetch(config.authURL + "/authorizations/" + encodeURIComponent(token), { credentials: "include", headers: { Accept: "application/json" } });
  } catch {
    return showCantAsk("internal");
  }
  if (read.status === 401) return showSignIn(path(token));
  if (read.status === 404) return showCantAsk("expired");
  if (!read.ok) return showCantAsk("internal");
  showConsent(token, await read.json());
}

// showScreen draws a screen of the page: the logo above a column of children, centred, and the credit below.
function showScreen(...children) {
  leave();
  document.body.className = "consent";
  app.replaceChildren(h("header", { class: "consent-header" }, logo()),
    h("main", { class: "consent-body" }, h("div", { class: "consent-column" }, ...children)),
    h("footer", { class: "consent-footer" }, h("span", {}, "Cobranch is a Kfirs project"), h("span", { "aria-hidden": "true" }, "·"), h("span", {}, "© 2026 Arik Kfir")));
}

// title is a screen's title over a line on it.
const title = (text, line) => h("div", { class: "consent-title" }, h("h1", { class: "page-header-title" }, text), h("p", { class: "page-header-description" }, line));

// showCantAsk says why Cobranch can't ask the viewer about an app, by the Auth server's code.
function showCantAsk(code, clientID) {
  showScreen(title("Cobranch can't ask you about this app", cantAsk(code, clientID)),
    h("div", { class: "consent-actions" }, h("a", { class: "btn", href: base, "data-nav": "" }, "Go to Cobranch")));
}

// fact is a Fact row of the app's card: a label and its value.
const fact = (label, value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label), h("span", { class: "fact-value" }, value));

// whoFact is the Fact row of the viewer the app would act as: their avatar, name and email.
const whoFact = () => h("div", { class: "fact-row fact-row-person" }, h("span", { class: "fact-label" }, "As"),
  h("div", { class: "fact-value" }, avatar(me.displayName, false, 32), h("div", { class: "fact-person" },
    h("span", { class: "fact-person-name" }, me.displayName), me.emails && me.emails.length ? h("span", { class: "fact-person-email" }, me.emails[0].email) : null)));

// option is a radio of a group, checked or not, with a line under it on what it means, and what it holds below that.
const option = (name, value, label, checked, helper, ...more) => h("div", { class: "consent-option" },
  h("label", { class: "radio" }, h("input", { type: "radio", name, value, checked }), label),
  helper ? h("p", { class: "consent-helper" }, helper) : null, ...more);

// showConsent asks the viewer about the request the token names: the app, and what it may do where.
function showConsent(token, request) {
  const name = request.client.name;
  const error = h("div", { class: "banner banner-danger", role: "alert", hidden: true }, icon("circle-x"), h("div", { class: "banner-text" }, h("p", {})));
  const picks = orgs.map((o) => h("label", { class: "checkbox" }, h("input", { type: "checkbox", value: o.id }), o.name));
  const picked = h("div", { class: "consent-picked", hidden: true }, picks);
  const deny = h("button", { class: "btn", type: "button" }, "Deny");
  const allow = h("button", { class: "btn btn-primary", type: "button" }, "Allow");
  const form = h("form", { class: "consent-form", onsubmit: (e) => e.preventDefault() },
    h("div", { class: "consent-group", role: "radiogroup", "aria-labelledby": "consent-access" }, h("h2", { id: "consent-access" }, "What it may do"),
      option("access", "read", "Read only", true, "Reads what you may read: code, branches, issues, conversation and runs."),
      option("access", "write", "Read and write", false, "Does what you may do, in the organizations below. Never manages your tokens, keys or apps."),
      managesInstallation(me) ? option("access", "administer", "Read, write and run the installation", false,
        "Also runs the installation through the Back-office's tools, as you may: its organizations, users, settings and sign-in. Always in all your organizations.") : null),
    h("div", { class: "consent-group", role: "radiogroup", "aria-labelledby": "consent-where" }, h("h2", { id: "consent-where" }, "Where"),
      option("where", "all", "All your organizations", true, "Including those you join later."),
      option("where", "picked", "Only the ones I pick", false, null, picked)));
  const value = (field) => form.querySelector("input[name=" + field + "]:checked").value;
  const chosen = () => picks.map((p) => p.firstChild).filter((input) => input.checked).map((input) => input.value);
  // An app that may act only in organizations the viewer picks waits for one; an app that runs the installation acts in
  // all of them.
  const pickOnly = form.querySelector("input[value=picked]");
  const update = () => {
    pickOnly.disabled = orgs.length === 0 || value("access") === "administer";
    if (pickOnly.disabled && pickOnly.checked) form.querySelector("input[value=all]").checked = true;
    picked.hidden = value("where") !== "picked";
    allow.disabled = !picked.hidden && chosen().length === 0;
  };
  form.addEventListener("change", update);
  update();
  const send = async (allowed) => {
    deny.disabled = allow.disabled = true;
    error.hidden = true;
    const next = await answer(token, answerOf(allowed, value("access"), value("where") === "picked" ? chosen() : null));
    if (next.redirectURL) return location.assign(next.redirectURL);
    if (next.status === 401) return showSignIn(path(token));
    if (next.status === 404) return showCantAsk("expired");
    error.querySelector("p").textContent = next.message;
    error.hidden = false;
    deny.disabled = false;
    update();
  };
  deny.addEventListener("click", () => send(false));
  allow.addEventListener("click", () => send(true));
  showScreen(title(name + " wants to act as you", "If you allow it, " + name + " uses Cobranch as you, within what you choose below."),
    h("div", { class: "card" }, fact("App", name), fact("From", appHost(request.client.id)), fact("Sends you to", sendsTo(request.redirectURI)), whoFact()),
    onThisComputer(request.redirectURI) ? h("div", { class: "banner banner-warning", role: "note" }, icon("triangle-alert"),
      h("div", { class: "banner-text" }, h("p", {}, name + " gets your approval on this computer. Allow it only if you started it here just now."))) : null,
    error, form, h("div", { class: "consent-actions consent-answer" }, deny, allow),
    h("p", { class: "consent-note" }, "You can end its access at any time in your account, under Connected apps."));
}

// answer posts the viewer's answer to the Auth server, and answers where their browser goes next, or why it didn't
// take the answer: its status and a message to show.
async function answer(token, body) {
  try {
    const r = await fetch(config.authURL + "/authorizations/" + encodeURIComponent(token), {
      method: "POST", credentials: "include", headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify(body),
    });
    const answered = await r.json().catch(() => ({}));
    if (r.ok && answered.redirectURL) return { redirectURL: answered.redirectURL };
    return { status: r.status, message: answered.message || "Cobranch couldn't record your answer. Try again." };
  } catch {
    return { status: 0, message: "Cobranch couldn't reach its sign-in. Try again in a moment." };
  }
}

import { api } from "./api.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { checkbox, field, input } from "./forms.js";
import { capitalized, fromNow } from "./format.js";
import { icon } from "./icons.js";
import { readTagged } from "./live.js";
import { render } from "./router.js";

// eventKinds are the events a webhook may want, by the API's name and as the Console labels them, in the order its
// Events field lists them: down the first column, then the second.
export const eventKinds = [
  ["push", "Push"], ["branch.merged", "Branch merged"], ["branch.status_changed", "Branch status changed"], ["review.submitted", "Review submitted"],
  ["message.posted", "Message posted"], ["issue.changed", "Issue changed"], ["run.ended", "Run ended"], ["delivery.ended", "Delivery ended"],
];
const kindLabels = new Map(eventKinds);

// maxHeaders is the most headers a webhook's posts carry, as the API holds them.
const maxHeaders = 4;

// deliveryPageSize is how many of a webhook's newest deliveries its Deliveries dialog lists.
const deliveryPageSize = 25;

// signedSecret is a signing secret the API just answered, for the page to show once until the viewer says they copied
// it: {webhook, secret, replaced}. It outlives a draw, as a page that follows its webhooks draws again on its own, and
// goes once dismissed.
let signedSecret = null;

// hostOf is the host a receiver's URL names, which titles what is about it.
const hostOf = (url) => {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
};

// formatOf is how a webhook's posts carry the event, and which headers they add, as its row's second line says it.
const formatOf = (w) => (w.bodyFormat === "text" ? "Wrapped as text" : "Event as JSON") + " · " +
  (w.headerNames.length ? (w.headerNames.length > 1 ? "headers " : "header ") + w.headerNames.join(", ") : "no headers");

// clock is the time of day of at, as a retry's next try names it.
const clock = (at) => new Date(at).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });

// answered is what the receiver answered a delivery's last try: its status line, which the delivery's reason holds
// when the post failed, or its code alone, or what went wrong when nothing answered.
const answered = (d) => {
  const said = (d.reason || "").replace(/^the receiver answered /, "");
  if (d.statusCode && said.startsWith(String(d.statusCode))) return said;
  if (d.statusCode) return String(d.statusCode) + ({ 200: " OK", 201: " Created", 202: " Accepted", 204: " No Content" }[d.statusCode] || "");
  return said ? "no answer (" + said + ")" : "no answer";
};

// standings are how a delivery's state reads and in which tone; a pending one tried already is retrying.
const standingOf = (d) => d.state === "delivered" ? ["Delivered", "success"] : d.state === "failed" ? ["Failed", "danger"]
  : d.attemptCount ? ["Retrying", "warning"] : ["Pending", "info"];

// lastDelivery is a webhook's Last delivery cell: how its newest delivery stands and when, or that it has none.
function lastDelivery(d) {
  if (!d) return h("td", { class: "cell-muted" }, "None yet");
  const [word, tone] = standingOf(d);
  const at = d.state === "pending" ? (d.attemptCount ? "next at " + clock(d.dueAt) : "queued " + fromNow(d.queuedAt)) : fromNow(d.endedAt || d.queuedAt);
  return h("td", {}, h("div", { class: "webhook-last" }, h("span", { class: "badge-quiet tone-" + tone }, word), h("span", { class: "cell-muted" }, at)));
}

// eventTags are the events a webhook wants as tags, or one that says it wants every event.
const eventTags = (events) => events.length === eventKinds.length ? h("span", { class: "tag tone-info" }, "Every event")
  : eventKinds.filter(([kind]) => events.includes(kind)).map(([, label]) => h("span", { class: "tag" }, label));

// webhooksSections lists the webhooks at path, an organization's or a repository's, each with its receiver, how it
// posts, the events it wants and how its last delivery went, with Add webhook, in actions when the page gives its
// heading's actions, otherwise beside the section's header, and each row's Deliveries, Change and Delete. A signing
// secret the API just answered shows above them, once. description is the header's line; fail shows what went wrong
// reading a webhook's deliveries; follow, when given, hears the path and the ETag of each list it read, the webhooks
// and each one's newest delivery, for a page that follows them.
export async function webhooksSections(org, path, { actions, description, fail, follow }) {
  const item = (w) => "/orgs/" + org.slug + "/webhooks/" + w.id;
  const answer = await readTagged(path);
  const list = answer.data.webhooks;
  const lasts = await Promise.all(list.map((w) => readTagged(item(w) + "/deliveries?limit=1")));
  const addButton = () => h("button", { class: "btn btn-primary", type: "button", onclick: () => addWebhook(path) }, icon("plus"), "Add webhook");
  if (actions) actions.replaceChildren(addButton());
  const ghost = (label, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick }, label);
  const ifMatch = (w) => ({ "If-Match": '"' + w.version + '"' });
  const row = (w, i) => h("tr", {},
    h("td", { class: "cell-two-lines" }, h("code", { title: w.url }, w.url), h("span", {}, formatOf(w))),
    h("td", {}, h("div", { class: "webhook-events" }, eventTags(w.events))),
    lastDelivery(lasts[i].data.deliveries[0]),
    h("td", { class: "cell-actions" }, ghost("Deliveries", () => showDeliveries(item(w), w).catch(fail)), ghost("Change", () => changeWebhook(item(w), w, ifMatch(w))),
      ghost("Delete", () => openDialog({ title: "Delete the webhook to " + hostOf(w.url) + "?", action: "Delete", danger: true,
        body: h("p", {}, "Cobranch stops posting to it, and its deliveries go with it."),
        submit: () => api("DELETE", item(w), undefined, ifMatch(w)).then(render) }))));
  const header = h("header", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Webhooks"),
    h("p", { class: "section-header-description" }, description)), actions ? null : addButton());
  if (follow) [[path, answer.tag], ...list.map((w, i) => [item(w) + "/deliveries?limit=1", lasts[i].tag])].forEach(([p, tag]) => follow(p, tag));
  const shown = signedSecret && list.some((w) => w.id === signedSecret.webhook.id) ? signedSecret : null;
  return [
    shown ? reveal(shown) : "",
    header,
    list.length ? h("table", { class: "table webhooks-table" }, h("thead", {}, h("tr", {}, h("th", {}, "Receiver"), h("th", {}, "Events"), h("th", {}, "Last delivery"),
      h("th", { "aria-label": "Actions" }))), h("tbody", {}, list.map(row)))
      : h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("send")), h("h2", { class: "empty-title" }, "No webhooks yet"),
        h("p", { class: "empty-description" }, "Add one to have Cobranch post events, such as a review submitted, to a receiver such as a Claude routine’s API trigger."),
        addButton()),
  ];
}

// reveal shows a signing secret the API just answered in a Card (Tone=Success), with Copy, as the API never shows it
// again; I copied it forgets it.
function reveal(shown) {
  const copy = h("button", { class: "btn btn-sm", type: "button",
    onclick: () => navigator.clipboard.writeText(shown.secret).then(() => { copy.textContent = "Copied"; }).catch(() => getSelection().selectAllChildren(text)) }, "Copy");
  const text = h("code", {}, shown.secret);
  return h("section", { class: "card card-success" },
    h("div", { class: "card-body" },
      h("p", { class: "webhook-secret-title" }, icon("circle-check"),
        (shown.replaced ? "New signing secret made." : "Webhook added.") + " Copy its signing secret now: it is shown this once."),
      h("div", { class: "copy-field" }, text, copy),
      h("p", { class: "webhook-secret-note" }, "Each post carries X-Cobranch-Signature: sha256= and the HMAC-SHA256 of its body with this secret. A lost secret can’t be recovered; make a new one with Change.")),
    h("footer", { class: "card-footer" }, h("button", { class: "btn btn-primary", type: "button", onclick: () => { signedSecret = null; render(); } }, "I copied it")));
}

// webhookForm is the fields of a webhook, as w holds them when it is changed: its receiver's URL, the events it wants,
// how its posts carry them and the headers they add, whose values are sealed, so a change shows each header's name
// alone, with an empty value that keeps it. value answers the request's body.
function webhookForm(w) {
  const url = input({ name: "url", type: "url", required: true, maxlength: 2048, placeholder: "https://", value: w ? w.url : "" });
  const boxes = eventKinds.map(([kind]) => h("input", { type: "checkbox", value: kind, checked: !!w && w.events.includes(kind) }));
  let bodyFormat = w ? w.bodyFormat : "event";
  const formats = [["event", "Event as JSON"], ["text", "Wrapped as text"]].map(([format, label]) => h("button", { type: "button", "aria-pressed": String(format === bodyFormat),
    onclick: () => { bodyFormat = format; formats.forEach((b, i) => b.setAttribute("aria-pressed", String(i === (format === "event" ? 0 : 1)))); } }, label));
  const rows = h("div", { class: "webhook-headers" });
  const addHeader = h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => headerRow("", false) }, icon("plus"), "Add header");
  const counted = () => { addHeader.disabled = rows.children.length >= maxHeaders; };
  const headerRow = (name, sealed) => {
    const nameInput = input({ "aria-label": "Header name", required: true, maxlength: 100, value: name, placeholder: "Authorization" });
    const valueInput = input({ "aria-label": "Header value", type: "password", autocomplete: "off", required: !sealed, placeholder: sealed ? "Sealed · type to replace" : "Value" });
    rows.append(h("div", { class: "webhook-header" }, nameInput, valueInput,
      h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Remove header", title: "Remove header",
        onclick: (e) => { e.currentTarget.closest(".webhook-header").remove(); counted(); } }, icon("x"))));
    counted();
    if (!sealed) nameInput.focus();
  };
  (w ? w.headerNames : []).forEach((name) => headerRow(name, true));
  counted();
  const body = [
    field("Receiver URL", url, "HTTPS only, and never an address inside the cluster Cobranch runs in."),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Events"), h("div", { class: "webhook-kinds" }, boxes.map((box, i) => checkbox(box, eventKinds[i][1]))),
      h("span", { class: "field-help" }, "Cobranch posts what happened, who did it and to what, by ID and name; the receiver reads the rest through the API.")),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Body"), h("div", { class: "segmented webhook-format" }, formats),
      h("span", { class: "field-help" }, "Wrapped as text posts {\"text\": \"…\"} with the event inside, as a Claude routine’s API trigger takes it.")),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Headers"), rows, h("div", {}, addHeader),
      h("span", { class: "field-help" }, w ? "Up to four. A sealed value stays as it is unless you type a new one; remove a header to stop sending it."
        : "Up to four, such as the receiver’s token. Values are sealed like secrets and never shown again.")),
  ];
  const value = () => {
    const events = boxes.filter((b) => b.checked).map((b) => b.value);
    if (!events.length) throw Object.assign(new Error("Choose at least one event."), { status: 400 });
    const headers = [...rows.children].map((r) => {
      const [name, headerValue] = r.querySelectorAll("input");
      return headerValue.value ? { name: name.value.trim(), value: headerValue.value } : { name: name.value.trim() };
    });
    return { url: url.value.trim(), events, bodyFormat, headers };
  };
  return { body, value, focus: () => url.focus() };
}

// addWebhook asks for a webhook's fields and adds it at path, then shows its signing secret once.
function addWebhook(path) {
  const form = webhookForm(null);
  openDialog({ title: "Add webhook", action: "Add", body: form.body,
    submit: async () => {
      const signed = await api("POST", path, form.value());
      signedSecret = { webhook: signed.webhook, secret: signed.signingSecret, replaced: false };
      await render();
    } }).classList.add("webhook-dialog");
  form.focus();
}

// changeWebhook changes a webhook from the version shown, and from its footer's lead gives it a new signing secret,
// which the page then shows once.
function changeWebhook(item, w, ifMatch) {
  const form = webhookForm(w);
  const dialog = openDialog({ title: "Change webhook", action: "Save", body: form.body,
    lead: h("button", { class: "btn", type: "button", onclick: () => {
      dialog.close();
      openDialog({ title: "Make a new signing secret?", action: "Make a new secret", danger: true,
        body: h("p", {}, "The secret it has stops signing at once: its receiver must take the new one to check the posts after it."),
        submit: async () => {
          const signed = await api("POST", item + "/signing-secret");
          signedSecret = { webhook: signed.webhook, secret: signed.signingSecret, replaced: true };
          await render();
        } });
    } }, "New signing secret"),
    submit: () => api("PUT", item, form.value(), ifMatch).then(render) });
  dialog.classList.add("webhook-dialog");
}

// tryWord is how a delivery's tries count, as its line says it.
const tryWord = (n) => n === 1 ? "the first try" : "try " + n;

// deliveryLine is what a delivery's second line says of its tries: what answered the last, and when the next comes.
function deliveryLine(d) {
  if (d.state === "delivered") return answered(d) + " on " + tryWord(d.attemptCount) + ".";
  if (d.state === "failed") return (d.statusCode ? "Gave up after a day: " + tryWord(d.attemptCount) + " got " + answered(d) : capitalized(d.reason || "Gave up")) + ".";
  if (!d.attemptCount) return "Waiting for its first try.";
  return capitalized(tryWord(d.attemptCount)) + " got " + answered(d) + ". Trying again at " + clock(d.dueAt) + ".";
}

// showDeliveries lists a webhook's newest deliveries: when each event was queued, its kind, how it stands, and what
// answered its tries.
async function showDeliveries(item, w) {
  const page = await api("GET", item + "/deliveries?limit=" + deliveryPageSize);
  const rows = page.deliveries.map((d) => {
    const [word, tone] = standingOf(d);
    return h("div", { class: "webhook-delivery" },
      h("div", { class: "webhook-delivery-head" }, h("span", { class: "webhook-delivery-when" }, capitalized(fromNow(d.queuedAt)) + " · " + (kindLabels.get(d.eventKind) || d.eventKind)),
        h("span", { class: "badge-quiet tone-" + tone }, word)),
      h("p", {}, deliveryLine(d)));
  });
  openDialog({ title: "Deliveries to " + hostOf(w.url),
    body: h("div", { class: "webhook-deliveries" }, rows.length ? rows : h("p", {}, "Nothing posted yet."),
      h("p", {}, (page.deliveries.length === deliveryPageSize ? "The newest " + deliveryPageSize + " of them. " : "") + "Deliveries are kept for 30 days.")) });
}

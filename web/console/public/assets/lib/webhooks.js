import { api } from "./api.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { checkbox, field, input, selectBox } from "./forms.js";
import { capitalized, fromNow } from "./format.js";
import { icon } from "./icons.js";
import { readTagged } from "./live.js";
import { render } from "./router.js";
import { branchField, clock, copyLabel, copySources, deliveryLine, eventKinds, eventTags, isRepositoryPath, kindLabels, standingOf, wantedEvents, watchHelp, watchTags, webhookBody } from "./webhookdata.js";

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

// newestDelivery reads the page of a webhook's newest delivery at path, tagged, or answers null when the viewer may not
// read what the webhook's events carry (403) or the webhook went after its list was read (404): its row then draws
// without it, as the rest of the list still does.
const newestDelivery = (path) => readTagged(path).catch((err) => ([403, 404].includes(err.status) ? null : Promise.reject(err)));

// lastDelivery is a webhook's Last delivery cell: how its newest delivery stands and when, or that it has none.
function lastDelivery(d) {
  if (!d) return h("td", { class: "cell-muted" }, "None yet");
  const [word, tone] = standingOf(d);
  const at = d.state === "pending" ? (d.attemptCount ? "next at " + clock(d.dueAt) : "queued " + fromNow(d.queuedAt)) : fromNow(d.endedAt || d.queuedAt);
  return h("td", {}, h("div", { class: "webhook-last" }, h("span", { class: "badge-quiet tone-" + tone }, word), h("span", { class: "cell-muted" }, at)));
}

// webhooksSections lists the webhooks at path, an organization's or a repository's, each with its receiver, how it
// posts, the events it wants and the branches and issues it watches, and how its last delivery went, with Add webhook, in actions when the page gives its
// heading's actions, otherwise beside the section's header, and each row's Deliveries, Change and Delete. A signing
// secret the API just answered shows above them, once. A webhook whose deliveries the viewer may not read draws
// without its last delivery and Deliveries. description is the header's line; fail shows what went wrong reading a
// webhook's deliveries; follow, when given, hears the path and the ETag of each list it read, the webhooks and each
// one's newest delivery, for a page that follows them.
export async function webhooksSections(org, path, { actions, description, fail, follow }) {
  const item = (w) => "/orgs/" + org.slug + "/webhooks/" + w.id;
  const inRepository = isRepositoryPath(path);
  const answer = await readTagged(path);
  const list = answer.data.webhooks;
  const newest = (w) => item(w) + "/deliveries?limit=1";
  const lasts = await Promise.all(list.map((w) => newestDelivery(newest(w))));
  const addButton = () => h("button", { class: "btn btn-primary", type: "button", onclick: () => addWebhook(path, list, inRepository) }, icon("plus"), "Add webhook");
  if (actions) actions.replaceChildren(addButton());
  const ghost = (label, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick }, label);
  const ifMatch = (w) => ({ "If-Match": '"' + w.version + '"' });
  const row = (w, i) => h("tr", {},
    h("td", { class: "cell-two-lines" }, h("code", { title: w.url }, w.url), h("span", {}, formatOf(w))),
    h("td", {}, h("div", { class: "webhook-events" }, eventTags(w.events)),
      w.branches.length || w.issues.length ? h("div", { class: "webhook-watch" }, h("span", { class: "cell-muted" }, "Only"), watchTags(w)) : null),
    lasts[i] ? lastDelivery(lasts[i].data.deliveries[0]) : h("td", {}),
    h("td", { class: "cell-actions" }, lasts[i] ? ghost("Deliveries", () => showDeliveries(item(w), w).catch(fail)) : null,
      ghost("Change", () => changeWebhook(item(w), w, ifMatch(w), list, inRepository)),
      ghost("Delete", () => openDialog({ title: "Delete the webhook to " + hostOf(w.url) + "?", action: "Delete", danger: true,
        body: h("p", {}, "Cobranch stops posting to it, and its deliveries go with it."),
        submit: () => api("DELETE", item(w), undefined, ifMatch(w)).then(render) }))));
  const header = h("header", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Webhooks"),
    h("p", { class: "section-header-description" }, description)), actions ? null : addButton());
  if (follow) [[path, answer.tag], ...list.flatMap((w, i) => (lasts[i] ? [[newest(w), lasts[i].tag]] : []))].forEach(([p, tag]) => follow(p, tag));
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
// the branches and issues it watches, how its posts carry them and the headers they add, whose values are sealed, so a
// change shows each header's name alone, with an empty value that keeps it. A header may also copy its value from a
// webhook of the page, of those listed. inRepository says the webhook is a repository's, whose branch names match in
// its own repository alone. value answers the request's body.
function webhookForm(w, listed, inRepository) {
  const url = input({ name: "url", type: "url", required: true, maxlength: 2048, placeholder: "https://", value: w ? w.url : "" });
  const boxes = eventKinds.map(([kind]) => h("input", { type: "checkbox", value: kind, checked: !!w && w.events.includes(kind) }));
  const branches = input({ name: "branches", maxlength: 4096, placeholder: "live-3, release/2.4", value: w ? branchField(w.branches) : "" });
  const issues = input({ name: "issues", maxlength: 1024, placeholder: "12, 31", value: w ? w.issues.join(", ") : "" });
  let bodyFormat = w ? w.bodyFormat : "event";
  const formats = [["event", "Event as JSON"], ["text", "Wrapped as text"]].map(([format, label]) => h("button", { type: "button", "aria-pressed": String(format === bodyFormat),
    onclick: () => { bodyFormat = format; formats.forEach((b, i) => b.setAttribute("aria-pressed", String(i === (format === "event" ? 0 : 1)))); } }, label));
  const rows = h("div", { class: "webhook-headers" });
  const sources = copySources(listed, w ? w.id : null);
  const addHeader = h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => headerRow("", false) }, icon("plus"), "Add header");
  const copyHeader = h("button", { class: "btn btn-ghost btn-sm", type: "button", title: sources.length ? null : "No other webhook here has a header to copy.",
    onclick: () => copyRow() }, icon("copy"), "Copy a header");
  const counted = () => {
    addHeader.disabled = rows.children.length >= maxHeaders;
    copyHeader.disabled = !sources.length || rows.children.length >= maxHeaders;
  };
  const removeButton = () => h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Remove header", title: "Remove header",
    onclick: (e) => { e.currentTarget.closest(".webhook-header").remove(); counted(); } }, icon("x"));
  const headerRow = (name, sealed) => {
    const nameInput = input({ "aria-label": "Header name", required: true, maxlength: 100, value: name, placeholder: "Authorization" });
    const valueInput = input({ "aria-label": "Header value", type: "password", autocomplete: "off", required: sealed ? null : true, placeholder: sealed ? "Sealed · type to replace" : "Value" });
    rows.append(h("div", { class: "webhook-header" }, nameInput, valueInput, removeButton()));
    counted();
    if (!sealed) nameInput.focus();
  };
  // copyRow adds a header whose value comes from a webhook of the page, chosen from those with headers. Its name starts
  // as that webhook's first header's, and follows the choice unless it names a header the chosen webhook has.
  const copyRow = () => {
    const nameInput = input({ "aria-label": "Header name", required: true, maxlength: 100, value: sources[0].headerNames[0], placeholder: "Authorization" });
    const from = h("select", { "aria-label": "Copy the value from" }, sources.map((s) => h("option", { value: s.id }, "From " + copyLabel(s.url))));
    from.addEventListener("change", () => {
      const chosen = sources.find((s) => s.id === from.value);
      if (chosen && !chosen.headerNames.includes(nameInput.value.trim())) nameInput.value = chosen.headerNames[0];
    });
    rows.append(h("div", { class: "webhook-header" }, nameInput, selectBox(from), removeButton()));
    counted();
    from.focus();
  };
  (w ? w.headerNames : []).forEach((name) => headerRow(name, true));
  counted();
  const body = [
    field("Receiver URL", url, "HTTPS only, and never an address inside the cluster Cobranch runs in."),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Events"), h("div", { class: "webhook-kinds" }, boxes.map((box, i) => checkbox(box, eventKinds[i][1]))),
      h("span", { class: "field-help" }, "Cobranch posts what happened, who did it and to what, by ID and name; the receiver reads the rest through the API.")),
    h("div", { class: "field" }, h("div", { class: "webhook-watches" }, field("Branches", branches), field("Issues", issues)),
      h("span", { class: "field-help" }, watchHelp(inRepository))),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Body"), h("div", { class: "segmented webhook-format" }, formats),
      h("span", { class: "field-help" }, "Wrapped as text posts {\"text\": \"…\"} with the event inside, as a Claude routine’s API trigger takes it.")),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Headers"), rows, h("div", { class: "webhook-header-buttons" }, addHeader, copyHeader),
      h("span", { class: "field-help" }, (w ? "Up to four. A sealed value stays as it is unless you type a new one; remove a header to stop sending it."
        : "Up to four, such as the receiver’s token. Values are sealed like secrets and never shown again.") +
        " A copied header takes its value from the same header of the webhook you pick.")),
  ];
  const value = () => {
    const events = wantedEvents(boxes.filter((b) => b.checked).map((b) => b.value), w ? w.events : []);
    const headers = [...rows.children].map((r) => {
      const [nameInput, valueInput] = r.querySelectorAll("input");
      const from = r.querySelector("select");
      return from ? [nameInput.value, "", from.value] : [nameInput.value, valueInput.value];
    });
    return webhookBody(url.value, events, bodyFormat, headers, branches.value, issues.value);
  };
  return { body, value, focus: () => url.focus() };
}

// addWebhook asks for a webhook's fields and adds it at path, then shows its signing secret once. listed are the
// page's webhooks, which a header may copy from, and inRepository says they are a repository's.
function addWebhook(path, listed, inRepository) {
  const form = webhookForm(null, listed, inRepository);
  openDialog({ title: "Add webhook", action: "Add", body: form.body,
    submit: async () => {
      const signed = await api("POST", path, form.value());
      signedSecret = { webhook: signed.webhook, secret: signed.signingSecret, replaced: false };
      await render();
    } }).classList.add("webhook-dialog");
  form.focus();
}

// changeWebhook changes a webhook from the version shown, and from its footer's lead gives it a new signing secret,
// which the page then shows once. listed are the page's webhooks, which a header may copy from, and inRepository
// says they are a repository's.
function changeWebhook(item, w, ifMatch, listed, inRepository) {
  const form = webhookForm(w, listed, inRepository);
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

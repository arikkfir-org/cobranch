import { failure } from "../../../lib/forms.js";
import { drawAgain, followLists } from "../../../lib/live.js";
import { render } from "../../../lib/router.js";
import { webhooksSections } from "../../../lib/webhooks.js";

export const tab = { label: "Webhooks", order: 52 };
export const allowed = (can) => can("webhooks.manage");
export const view = "organization.webhooks";
export default ({ org, main, actions }) => showOrgWebhooks(org, main, actions);

// showOrgWebhooks lists the organization's own webhooks, which hear every repository's events, and follows them and
// their newest deliveries while they show: once they change, it draws the page again, once no dialog is open.
async function showOrgWebhooks(org, main, actions) {
  const error = failure();
  const lists = [];
  main.replaceChildren(error.el, ...await webhooksSections(org, "/orgs/" + org.slug + "/webhooks", { actions, fail: error.fail, follow: (p, tag) => lists.push([p, tag]),
    description: "Cobranch posts the events you choose, signed, to a receiver’s URL, and tries again for a day until it answers 2xx. Each repository’s own webhooks are in its settings." }));
  const still = () => error.el.isConnected;
  followLists(lists, still, () => drawAgain(render, still));
}

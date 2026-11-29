import { api } from "../../../lib/api.js";
import { failure } from "../../../lib/forms.js";
import { drawAgain, followLists } from "../../../lib/live.js";
import { render } from "../../../lib/router.js";
import { secretsSections } from "../../../lib/secrets.js";

export const tab = { label: "Secrets", order: 50 };
export const allowed = (can) => can("secrets.manage");
export const view = "organization.secrets";
export default ({ org, main, can, actions }) => showOrgSecrets(org, main, can, actions);

// showOrgSecrets lists the organization's own secrets, which its repositories' jobs share, and follows them, and who
// reads each, while they show: once they change, here or elsewhere, it draws the page again, once no dialog is open.
async function showOrgSecrets(org, main, can, actions) {
  const error = failure();
  const path = "/orgs/" + org.slug + "/secrets";
  const repos = can("org.grants.manage") ? (await api("GET", "/orgs/" + org.slug + "/repos")).repositories : [];
  const lists = [];
  main.replaceChildren(error.el, ...await secretsSections(org, path, can("org.grants.manage"), error.fail, repos, actions, { follow: (p, tag) => lists.push([p, tag]), listsKeys: can("org.principals.manage") }));
  const still = () => error.el.isConnected;
  followLists(lists, still, () => drawAgain(render, still));
}

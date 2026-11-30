import { failure } from "../../../lib/forms.js";
import { drawAgain, followLists } from "../../../lib/live.js";
import { publicationReport } from "../../../lib/publication.js";

export const tab = { label: "Publication", order: 55 };
// A report says where secrets sit in what the organization would publish, so only those who may publish it read it.
export const allowed = (can) => can("org.manage");
export const view = "organization.publication";
export default ({ org, main }) => showPublication(org, main);

// showPublication is the publication check of the organization's own content (lib/publication.js), which it follows
// while it shows: once the check changes, or goes stale, it draws the page again, once no dialog is open.
async function showPublication(org, main) {
  const error = failure();
  const { lists, elements } = await publicationReport({ org }, { fail: error.fail });
  main.replaceChildren(error.el, ...elements);
  const still = () => error.el.isConnected;
  followLists(lists, still, () => drawAgain(() => showPublication(org, main), still));
}

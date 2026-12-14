import { webhooksSections } from "../../../lib/webhooks.js";

export const tab = { label: "Webhooks", order: 35 };
export const allowed = (can) => can("webhooks.manage");

// The repository's own webhooks, which hear its events alone, beside the organization's, which hear them too; Add
// webhook sits beside the section's header. It follows them and their newest deliveries.
export default ({ org, path, fail, follow }) => webhooksSections(org, path + "/webhooks", { fail, follow,
  description: "Cobranch posts this repository’s events you choose, signed, to a receiver’s URL. The organization’s webhooks get them too." });

import { api } from "../../lib/api.js";
import { issuesPath, openFilter } from "../../lib/issues.js";
import { issuesView } from "../../lib/viewbar.js";

// nav makes Issues one of a repository's tabs, after Delivery, for a viewer who reads the organization's issues, or the
// repository's, as a visitor of a public one does, and count counts the open ones about the repository.
export const nav = { label: "Issues", order: 40 };
export const allowed = (can, orgCan) => orgCan("issues.read") || can("issues.read");
// accepts takes the tab's own address, which shows view All issues, and views/<id>, which shows another view.
export const accepts = (rest) => !rest.length || (rest.length === 2 && rest[0] === "views");
export const crumbs = ({ root }) => [{ label: "Issues", href: root + "/issues" }];
export const count = ({ org, repo }) => api("GET", issuesPath(org, { filter: openFilter, groups: true, repository: repo.id })).then((d) => d.count);

// The organization's issues about the repository (Figma "Repository · Issues"), in the same views as the
// organization's Issues (lib/viewbar.js), without their Repository filter. An issue opens on the organization's Issues,
// where it lives.
export default ({ org, repo, rest, orgCan }) => issuesView({ org, can: orgCan, repository: repo, viewID: rest[1] || "all" });

import { api } from "../../../lib/api.js";
import { confirmByName, dangerCard } from "../../../lib/danger.js";
import { h } from "../../../lib/dom.js";
import { banner, failure, field, input, textarea } from "../../../lib/forms.js";
import { groupsPath } from "../../../lib/issueviews.js";
import { readTagged } from "../../../lib/live.js";
import { visibilityTag } from "../../../lib/organization.js";
import { publicAccessAllowed } from "../../../lib/publication.js";
import { go, render } from "../../../lib/router.js";
import { changeVisibility, copiedText, makePrivate, makePublic, pausedTag, switchButton, visibilityRow } from "../../../lib/visibility.js";

export const tab = { label: "General", order: 0 };

// The repository as it reads now, rather than as the route read it, which it follows: once it changes elsewhere
// (renamed, described anew) the whole route draws again, its heading with it, unless the viewer is changing it here.
// Public access draws once the API can make something public, which it says by sending the organization's visibility:
// a repository's visibility (private or internal) came long before.
export default async ({ org, path, can, follow }) => {
  const publishable = !!org.visibility;
  const [{ data: repo, tag }, allowed] = await Promise.all([readTagged(path), publishable ? publicAccessAllowed() : true]);
  const paused = repo.visibility === "public" && !allowed;
  follow(path, tag);
  return [...showGeneral(org, repo, path, can("repo.manage"), paused, publishable),
    ...(publishable ? publicAccess(org, repo, path, tag, can("repo.manage"), allowed) : []),
    ...(can("repo.manage") ? dangerZone(org, repo, path, tag, can("issues.read")) : [])];
};

// sectionHeader is a section's title over the line on what it holds.
const sectionHeader = (title, description) => h("header", { class: "section-header" },
  h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, title), h("p", { class: "section-header-description" }, description)));

// visibilityOf is who reads the repository, as its Visibility field says it; paused, it is public while the
// installation doesn't allow public access.
const visibilityOf = (org, repo, paused) => paused ? "Public, paused · nobody outside reads it for now"
  : repo.visibility === "public" ? "Public · anyone, signed in or not"
    : repo.visibility === "internal" ? "Internal · others of " + org.name + " too"
      : "Private · those granted a role on it, and " + org.name + "’s Owners";

// showGeneral is how the repository is named and described, in a card with Save for a viewer with repo.manage, and
// who reads it, which its grants decide (the Access tab) and Public access below; anyone else sees them as they are,
// with nothing to change.
function showGeneral(org, repo, path, manage, paused, publishable) {
  const error = failure();
  const savedBanner = banner("success", null, "Saved.");
  savedBanner.hidden = true;
  const name = input({ name: "name", required: true, maxlength: 100, value: repo.name, disabled: !manage });
  const slug = input({ name: "slug", required: true, value: repo.slug, placeholder: "website", pattern: "[a-z0-9][a-z0-9._\\-]*", maxlength: 100, disabled: !manage });
  const description = textarea({ name: "description", maxlength: 500, rows: 4, disabled: !manage });
  description.defaultValue = repo.description || "";
  const save = h("button", { class: "btn btn-primary", type: "submit" }, "Save");
  const submit = async (e) => {
    e.preventDefault();
    error.el.hidden = savedBanner.hidden = true;
    save.disabled = true;
    try {
      const updatedRepo = await api("PATCH", path, { slug: slug.value, name: name.value, description: description.value });
      if (updatedRepo.slug !== repo.slug) return go("/" + org.slug + "/" + updatedRepo.slug + "/settings");
      // The whole page draws again, so the heading takes a new name and description too.
      await render();
      document.querySelector("main .banner-success").hidden = false;
    } catch (err) {
      error.fail(err);
      save.disabled = false;
    }
  };
  return [error.el, savedBanner,
    sectionHeader("General", "Name, URL name and description. Visibility follows who holds the repository's roles, under Access."),
    h("form", { class: "card repo-general", onsubmit: submit },
      h("div", { class: "card-body" },
        field("Name", name, "How the repository is named in lists and titles."),
        field("URL name", slug, org.slug + "/" + repo.slug + " · the URL and clone path. The old one keeps redirecting here until another repository takes it."),
        field("Description", description),
        field("Visibility", input({ value: visibilityOf(org, repo, paused), disabled: true, "aria-readonly": "true" }),
          "Decided by grants: Internal once others of " + org.name + " read it, under Access" + (publishable ? "; Public once made public below." : "."))),
      manage ? h("footer", { class: "card-footer" }, save) : null)];
}

// publicAccess is whether anyone, signed in or not, reads the repository: Not public, Public, or Public and paused
// while the installation doesn't allow public access, with the switch that turns it the other way for a viewer with
// repo.manage. Making it public waits for a public organization and an installation that allows it.
function publicAccess(org, repo, path, tag, manage, allowed) {
  const orgPublic = org.visibility === "public";
  const header = sectionHeader("Public access", "Whether anyone, signed in or not, reads " + repo.slug + "." +
    (orgPublic ? " " + org.name + " is public; its other repositories stay as they are." : ""));
  const toPrivate = () => makePrivate({ title: "Make " + repo.slug + " private?", unpublish: () => changeVisibility(path, "private", tag).then(render),
    texts: [repo.slug + " goes private at once: from the next request, visitors find nothing of it. " + org.name + " and its other public repositories stay public.", copiedText] });
  const toPublic = () => makePublic({ title: "Make " + repo.slug + " public?", scope: { org, repo }, slug: repo.slug,
    publish: () => changeVisibility(path, "public", tag).then(render),
    texts: ["Anyone, signed in or not, will read " + repo.slug + ": its code and its whole history on every branch and tag, jobs and their logs, deliveries and environments, " +
      "issues and their comments, branch chats, reviews, and the artifacts marked public.",
    "Its Settings, secrets, agents’ tasks and spend stay private, and only those its grants name change it."] });
  const row = repo.visibility !== "public"
    ? visibilityRow({ glyph: "lock", title: "Not public", action: manage ? switchButton(true, toPublic, !orgPublic || !allowed) : null,
      meta: !orgPublic ? org.name + " is private. Once an Owner makes it public, in its Settings, " + repo.slug + " can be too."
        : allowed ? "Only those its grants name read " + repo.slug + "."
          : "Only those its grants name read " + repo.slug + ". This installation doesn’t allow public access now; its administrator decides." })
    : allowed ? visibilityRow({ glyph: "globe", title: "Public", tag: visibilityTag("public"), action: manage ? switchButton(false, toPrivate) : null,
      meta: "Anyone reads its code and history, jobs and their logs, deliveries, issues, chats, reviews and the artifacts marked public." })
      : visibilityRow({ glyph: "globe", title: "Public, paused", tag: pausedTag(), action: manage ? switchButton(false, toPrivate) : null,
        meta: "This installation doesn’t allow public access now, so visitors find nothing of " + repo.slug + "; its administrator decides. It opens again once it does." });
  row.classList.add("repo-public-access");
  return [header, row];
}

// issuesText says that the repository's issues go with it and, to a viewer who reads them, how many they are, its epics
// counted: to anyone else the API counts none.
async function issuesText(org, repo, readable) {
  const every = { filter: { match: "all", conditions: [{ property: "kind", operator: "any_of", values: ["issue", "epic"] }] }, groupBy: [] };
  // A count that can't be read keeps nobody from deleting the repository.
  const count = readable ? await api("GET", groupsPath(org, every, { repository: repo.id })).then((groups) => groups.count, () => null) : null;
  if (count === 0) return "";
  if (count === 1) return "Its one issue goes too: to keep it, move it to another repository first. ";
  return "Its " + (count ? count + " " : "") + "issues and epics go too, finished ones included: to keep one, move it to another repository first. ";
}

// dangerZone is the card that deletes the repository, for a viewer with repo.manage, once they typed its URL name, at
// the version they read, and then opens the organization's page in its place. A repository that changed meanwhile, or
// whose environments hold Terraform roots, shows why in the dialog's banner and keeps it open.
function dangerZone(org, repo, path, tag, issuesReadable) {
  const open = async () => {
    const button = card.querySelector(".btn-danger");
    button.disabled = true;
    const issues = await issuesText(org, repo, issuesReadable);
    button.disabled = false;
    confirmByName({ title: "Delete " + repo.slug + "?", action: "Delete repository", name: repo.slug, placeholder: repo.slug,
      text: repo.slug + " goes for everyone at once, with its code and history, branches and their chats, jobs, deliveries, artifacts, agents, secrets and webhooks. " + issues +
        "Its environments are torn down, and its mirrors on GitHub archived there; other mirrors keep what they hold. This can’t be undone.",
      submit: async () => {
        await api("DELETE", path, undefined, { "If-Match": tag });
        go("/" + org.slug, true);
      } });
  };
  const card = dangerCard({ title: "Delete this repository", action: "Delete repository",
    meta: "Deletes its code, branches, jobs, environments and issues for everyone.", open });
  card.classList.add("repo-danger-zone");
  return [sectionHeader("Danger zone", "This cannot be undone."), card];
}

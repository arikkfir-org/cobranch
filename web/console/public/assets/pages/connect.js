import { api } from "../lib/api.js";
import { h } from "../lib/dom.js";
import { banner } from "../lib/forms.js";
import { continueOnGitHub, forgetMirror, pendingMirror, repositoryPath } from "../lib/github.js";
import { icon } from "../lib/icons.js";
import { pageHeader } from "../lib/layout.js";
import { go } from "../lib/router.js";
import { base } from "../lib/state.js";

// GitHub's return: /connect/github, the installation's GitHub App's callback URL, where GitHub sends whoever installed
// or authorized the App with a code and the state the Console handed it (lib/github.js). The mirror this tab kept under
// that state is added with the code, and the viewer goes back to its repository's mirrors; one that isn't added says
// why, with the way back and another try on GitHub. A state this tab didn't hand out finds nothing waiting, as when
// someone installs the App from GitHub's own pages.

export const view = "connect";

// returned is what GitHub sent back: code and state, or, without a code, error or setup_action.
const returned = () => Object.fromEntries(new URLSearchParams(location.search));

// The breadcrumbs name the repository whose mirror is being added, and GitHub while nothing waits.
export const crumbs = ({ rest }) => {
  const pending = rest[0] === "github" ? pendingMirror(returned().state) : null;
  if (!pending) return [{ label: "GitHub" }];
  const { org, slug } = pending.repository;
  return [{ label: org.name, href: base + org.slug }, { label: slug, href: base + org.slug + "/" + slug }, { label: "Settings" }];
};

// retryable are the refusals that another trip to GitHub may answer: a code that expired, an App not installed yet, a
// GitHub account that doesn't administer the repository, a GitHub repository that is public until someone makes it
// private, and GitHub failing.
const retryable = new Set(["mirror.github_unauthorized", "mirror.github_not_installed", "mirror.github_not_admin", "mirror.github_public", "mirror.github_refused"]);

export default async function show({ main, rest }) {
  if (rest[0] !== "github") return go("/", true);
  const back = returned();
  const pending = pendingMirror(back.state);
  if (!pending) {
    return main.replaceChildren(pageHeader({ title: "Cobranch's GitHub App is installed",
      description: "Nothing here was waiting for it. Add a mirror from a repository's Settings · Mirrors, and Cobranch pushes to GitHub through the App." }));
  }
  // The code is good once, so the mirror is forgotten before it is spent: a reload finds nothing waiting.
  forgetMirror(back.state);
  if (!back.code) return showRefused(main, pending, unanswered(back, pending), true);
  const { org, slug } = pending.repository;
  main.replaceChildren(pageHeader({ title: "Adding the mirror", description: "GitHub sent you back: Cobranch now makes " + remoteName(pending) + " the mirror of " + org.slug + "/" + slug + "." }),
    h("div", { class: "card" }, h("div", { class: "card-row" }, icon("loader-circle"), h("div", { class: "card-row-text" },
      h("span", { class: "card-row-title" }, "Asking GitHub who you are, whether you administer " + pending.github + ", and whether Cobranch's GitHub App covers it")))));
  try {
    await api("POST", repositoryPath(pending.repository) + "/mirrors", { ...pending.mirror, host: "github", githubCode: back.code });
  } catch (err) {
    return showRefused(main, pending, err.message, !err.code || retryable.has(err.code));
  }
  go(mirrorsPath(pending), true);
}

// remoteName is the pending mirror's remote without its scheme and its .git, as the page names it.
const remoteName = (pending) => pending.mirror.url.replace(/^[a-z]+:\/\/([^@/]*@)?/, "").replace(/\.git$/, "");
// mirrorsPath is the Console path of the pending mirror's repository's mirrors.
const mirrorsPath = (pending) => "/" + pending.repository.org.slug + "/" + pending.repository.slug + "/settings/mirrors";

// unanswered says why GitHub sent the viewer back without a code: they didn't authorize the App, or GitHub asked the
// repository's owners to install it, which the viewer may not do there.
function unanswered(back, pending) {
  if (back.setup_action === "request") {
    return "GitHub asked the owners of " + pending.github.split("/")[0] + " to install Cobranch's GitHub App, which you may not install there. Once one of them does, try again.";
  }
  if (back.error === "access_denied") return "You didn't authorize Cobranch's GitHub App, so GitHub didn't say whether you administer " + pending.github + ".";
  return back.error_description || "GitHub sent you back without the code that adds the mirror.";
}

// showRefused says why the pending mirror wasn't added, as reason, with the way back to its repository's mirrors and,
// when retry is set, another trip to GitHub for a new code.
function showRefused(main, pending, reason, retry) {
  const { org, slug } = pending.repository;
  const again = () => continueOnGitHub(pending.repository, pending.mirror).catch((err) => showRefused(main, pending, err.message, false));
  main.replaceChildren(
    pageHeader({ title: "The mirror wasn't added", description: "GitHub sent you back, but " + remoteName(pending) + " can't become the mirror of " + org.slug + "/" + slug + " yet." }),
    banner("danger", null, reason),
    h("div", { class: "connect-actions" },
      h("button", { class: "btn", type: "button", onclick: () => go(mirrorsPath(pending)) }, "Back to mirrors"),
      retry ? h("button", { class: "btn btn-primary", type: "button", onclick: again }, "Try again on GitHub", icon("external-link")) : null));
}

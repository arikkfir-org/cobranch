// Adding a mirror on GitHub, which goes through GitHub and back: the Console keeps the mirror it is adding in this
// tab's session storage, under the state it hands GitHub, sends the person to GitHub's page that installs or authorizes
// the installation's GitHub App, and GitHub sends them to the App's callback URL, the Console's /connect/github, with
// the state and a code that adds the mirror (pages/connect.js). A state this tab didn't hand out finds nothing, so a
// link someone else made adds no mirror.

import { api } from "./api.js";

// stateKey is where session storage keeps the mirror a state stands for.
const stateKey = (state) => "cobranch.mirror." + state;

// repositoryPath is the API path of repository, an organization's slug and name and the repository's slug
// ({ org: { slug, name }, slug }), as a pending mirror keeps it.
export const repositoryPath = (repository) => "/orgs/" + repository.org.slug + "/repos/" + repository.slug;

// mirrorConnection is how the repository at path (its API path) would mirror to the remote at url, as
// getMirrorConnection answers: on GitHub, through the installation's App, or on any Git host. GitHub sends state back
// with the code; without one, the answer only says which.
export const mirrorConnection = (path, url, state) => api("GET", path + "/mirror-connection?" + new URLSearchParams(state ? { url, state } : { url }));

// continueOnGitHub keeps mirror, the body of the mirror to add once GitHub sends the person back (its url and the rest
// but its host and code), for repository, and sends them to GitHub. It fails, sending nobody, where the remote isn't a
// GitHub mirror's or the tab keeps nothing.
export async function continueOnGitHub(repository, mirror) {
  const state = crypto.randomUUID();
  const connection = await mirrorConnection(repositoryPath(repository), mirror.url, state);
  if (connection.host !== "github" || !connection.connectURL) {
    throw new Error("This installation doesn't mirror " + mirror.url + " through GitHub's App: add it as any Git host's.");
  }
  try {
    sessionStorage.setItem(stateKey(state), JSON.stringify({ repository, github: connection.repository, mirror }));
  } catch {
    throw new Error("This browser keeps nothing for the page while you are on GitHub, which adding a mirror there needs: allow this site's storage, or add it as any Git host's.");
  }
  location.assign(connection.connectURL);
}

// pendingMirror is the mirror a state stands for, as continueOnGitHub kept it ({ repository, github, mirror }, github
// being the GitHub repository, owner/name), or null for a state this tab didn't hand out.
export function pendingMirror(state) {
  try {
    return state ? JSON.parse(sessionStorage.getItem(stateKey(state))) : null;
  } catch {
    return null;
  }
}

// forgetMirror drops the mirror a state stands for, once it is added or GitHub's code is spent.
export function forgetMirror(state) {
  try {
    sessionStorage.removeItem(stateKey(state));
  } catch {
    // Nothing was kept, so nothing is left behind.
  }
}

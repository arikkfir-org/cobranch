// The Console's entry, which index.html imports from the Console's root and release, as the page names them: its
// stylesheets and pages, where the APIs are, and who the viewer is, then the page for the path.

import { answer, api } from "./lib/api.js";
import { load } from "./lib/assets.js";
import { h } from "./lib/dom.js";
import { showCard } from "./lib/layout.js";
import { followOrganizations, readOrganizations } from "./lib/orgs.js";
import { startPreview } from "./lib/preview.js";
import { show } from "./lib/router.js";
import { hintSend, sendForm } from "./lib/shortcuts.js";
import { setBase, setConfig, setMe, setPermissions } from "./lib/state.js";
import { followPreferences } from "./lib/theme.js";

// ⌘Enter (Ctrl+Enter elsewhere) in any text area sends its form, and the button it presses says so.
addEventListener("keydown", (e) => sendForm(e));
addEventListener("focusin", (e) => hintSend(e));

// unavailable says the Console couldn't load its pages.
const unavailable = () => showCard(h("span", { class: "status" }, "Console unavailable"), h("p", {}, "The Console couldn't load its pages. Try again in a moment."));

// start draws the Console from its configuration (a promise), which names its files and holds the viewer's call, at
// root, the Console's root; when its pages don't load, again() loads the Console again, or answers false once it tried
// enough. A tab that previews as a visitor (lib/preview.js) reads as one, signed out.
export function start(loaded, root, again) {
  setBase(root);
  return loaded.then(async (c) => {
    // A page of a release before this one names no files: this release's page does, once the Console loads again.
    if (!c.files) return again() || unavailable();
    const assets = load(c.files).then(() => true, () => false);
    setConfig({ restURL: c.restURL || "", authURL: c.authURL || "", gitURL: (c.gitURL || "").replace(/\/$/, ""), gitSSHURL: (c.gitSSHURL || "").replace(/\/$/, "") });
    const previewed = startPreview();
    try {
      if (!previewed) await readViewer(c.me);
    } catch (err) {
      if (err.status !== 401) throw err;
    }
    if (!(await assets)) return again() || unavailable();
    show("load");
  }).catch(() => showCard(h("span", { class: "status" }, "REST API unreachable"), h("p", {}, "The Console couldn't reach this installation's REST API. Try again in a moment.")));
}

// readViewer reads who the viewer is, from their call (a promise of its response), their preferences and organizations
// and what a role may hold, and follows what changes; a signed-out viewer's call rejects with 401.
async function readViewer(call) {
  setMe(await answer(call));
  followPreferences();
  const [, permissions] = await Promise.all([readOrganizations(), api("GET", "/permissions?scope=organization").then((d) => d.permissions)]);
  setPermissions(permissions);
  followOrganizations();
}

import { test } from "node:test";
import assert from "node:assert/strict";

import { cardPlace, mentioned, principalKind, principalPath, shownPrincipal } from "../public/assets/lib/principaldata.js";

test("shownPrincipal reads every shape the API names a principal in", () => {
  const builder = { id: "a1", name: "Builder", username: "builder", description: "Implements issues", repositorySlug: null };
  const cases = [
    { name: "a person as a Principal", p: { id: "u1", displayName: "Noa Levi", username: "noa" },
      want: { id: "u1", name: "Noa Levi", username: "noa", kind: "person", description: null, repositorySlug: null } },
    { name: "an agent the organization lists", p: { id: "a1", displayName: "Builder" }, agent: builder,
      want: { id: "a1", name: "Builder", username: "builder", kind: "agent", description: "Implements issues", repositorySlug: null } },
    { name: "an Agent itself", p: builder, agent: builder,
      want: { id: "a1", name: "Builder", username: "builder", kind: "agent", description: "Implements issues", repositorySlug: null } },
    { name: "a repository's agent", p: { id: "a2", displayName: "Docs" }, agent: { id: "a2", name: "Docs", username: "docs", repositorySlug: "website" },
      want: { id: "a2", name: "Docs", username: "docs", kind: "agent", description: null, repositorySlug: "website" } },
    { name: "a Member", p: { userID: "u2", displayName: "Max Member", username: "max" },
      want: { id: "u2", name: "Max Member", username: "max", kind: "person", description: null, repositorySlug: null } },
    { name: "a grant's principal", p: { principalID: "k1", displayName: "Deploy key", kind: "api_key" },
      want: { id: "k1", name: "Deploy key", username: null, kind: "machine", description: null, repositorySlug: null } },
    { name: "an Actor of kind user", p: { id: "u3", displayName: "Olivia", username: "olivia", kind: "user" },
      want: { id: "u3", name: "Olivia", username: "olivia", kind: "person", description: null, repositorySlug: null } },
    { name: "an Actor of kind agent", p: { id: "a3", displayName: "Reviewer", kind: "agent" },
      want: { id: "a3", name: "Reviewer", username: null, kind: "agent", description: null, repositorySlug: null } },
    { name: "a job", p: { id: "j1", displayName: "ci", kind: "job" },
      want: { id: "j1", name: "ci", username: null, kind: "machine", description: null, repositorySlug: null } },
  ];
  for (const c of cases) assert.deepEqual(shownPrincipal(c.p, c.agent), c.want, c.name);
});

test("principalKind says what a principal is", () => {
  const cases = [
    { name: "a person", shown: { kind: "person" }, org: "Kfirs", want: "Person" },
    { name: "an organization's agent", shown: { kind: "agent" }, org: "Kfirs", want: "Agent of Kfirs" },
    { name: "a repository's agent", shown: { kind: "agent", repositorySlug: "website" }, org: "Kfirs", want: "Agent of repository website" },
    { name: "an agent of an organization not known", shown: { kind: "agent" }, org: null, want: "Agent" },
  ];
  for (const c of cases) assert.equal(principalKind(c.shown, c.org), c.want, c.name);
});

test("cardPlace opens a card under its principal, over it when only that fits, inside the window", () => {
  const view = { width: 1440, height: 900 }, card = { width: 280, height: 120 };
  const cases = [
    { name: "under", anchor: { top: 100, bottom: 120, left: 300 }, want: { top: 128, left: 300 } },
    { name: "over, near the window's bottom", anchor: { top: 820, bottom: 840, left: 300 }, want: { top: 692, left: 300 } },
    { name: "under when neither fits", anchor: { top: 60, bottom: 80, left: 300 }, view: { width: 1440, height: 200 }, want: { top: 88, left: 300 } },
    { name: "kept off the right edge", anchor: { top: 100, bottom: 120, left: 1300 }, want: { top: 128, left: 1152 } },
    { name: "kept off the left edge", anchor: { top: 100, bottom: 120, left: 2 }, want: { top: 128, left: 8 } },
  ];
  for (const c of cases) assert.deepEqual(cardPlace(c.anchor, card, c.view || view), c.want, c.name);
});

test("principalPath leads to a principal's page: an agent's in its organization, else its username's address", () => {
  const kfirs = { slug: "kfirs", name: "Kfirs" };
  const cases = [
    { name: "a person", shown: { id: "u1", kind: "person", username: "dana" }, org: null, want: "@dana" },
    { name: "a person, with an organization shown", shown: { id: "u1", kind: "person", username: "dana" }, org: kfirs, want: "@dana" },
    { name: "an agent of the organization shown", shown: { id: "a1", kind: "agent", username: "builder" }, org: kfirs, want: "kfirs/agents/a1" },
    { name: "an agent of an organization not known", shown: { id: "a2", kind: "agent", username: "lint" }, org: null, want: "@lint" },
    { name: "a person with no username", shown: { id: "u2", kind: "person", username: null }, org: null, want: null },
    { name: "a machine", shown: { id: "k1", kind: "machine", username: null }, org: kfirs, want: null },
  ];
  for (const c of cases) assert.equal(principalPath(c.shown, c.org), c.want, c.name);
});

test("mentioned reads who a mention names from the attributes the API writes", () => {
  const cases = [
    { name: "a person", data: { username: "dana", kind: "user", id: "u1" }, text: "Dana Levi",
      want: { id: "u1", username: "dana", kind: "user", displayName: "Dana Levi" } },
    { name: "an agent", data: { username: "builder", kind: "agent", id: "a1" }, text: "Builder",
      want: { id: "a1", username: "builder", kind: "agent", displayName: "Builder" } },
    { name: "attributes missing", data: {}, text: "Someone", want: { id: null, username: null, kind: "user", displayName: "Someone" } },
  ];
  for (const c of cases) {
    assert.deepEqual(mentioned(c.data, c.text), c.want, c.name);
    assert.equal(shownPrincipal(mentioned(c.data, c.text)).kind, c.data.kind === "agent" ? "agent" : "person", c.name + ": its kind as shown");
  }
});

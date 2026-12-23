// Tests of lib/apps.js, which says in the Console where a connected app is from, what it may do and where. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { accessWords, appFrom, appReach, appsCount } from "../public/assets/lib/apps.js";

const claude = { app: { id: "https://claude.ai/oauth/mcp-oauth-client-metadata", name: "Claude" }, redirectURI: "https://claude.ai/api/mcp/auth_callback" };

test("appFrom", async (t) => {
  const cases = [
    { name: "an app on the web", connected: claude, want: "claude.ai" },
    { name: "an app on the person's computer", connected: { ...claude, redirectURI: "http://localhost:53412/callback" }, want: "claude.ai · on this computer" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(appFrom(c.connected), c.want));
});

test("appReach", async (t) => {
  const orgNames = new Map([["a", "Kfirs"], ["b", "Acme"]]);
  const cases = [
    { name: "every organization", ids: undefined, want: "All organizations" },
    { name: "one organization", ids: ["a"], want: "Kfirs" },
    { name: "two organizations", ids: ["a", "b"], want: "Kfirs, Acme" },
    { name: "an organization the viewer doesn't know", ids: ["a", "c"], want: "2 organizations" },
    { name: "only an organization the viewer doesn't know", ids: ["c"], want: "1 organization" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(appReach({ ...claude, organizationIDs: c.ids }, orgNames), c.want));
});

test("accessWords", () => {
  assert.equal(accessWords.read, "Read only");
  assert.equal(accessWords.write, "Read and write");
  assert.equal(accessWords.administer, "Read, write and run the installation");
});

test("appsCount", async (t) => {
  const by = (id) => ({ ...claude, person: { id } });
  const cases = [
    { name: "one app", apps: [by("p")], want: "1 app · 1 person" },
    { name: "apps of one person", apps: [by("p"), by("p")], want: "2 apps · 1 person" },
    { name: "apps of two people", apps: [by("p"), by("q"), by("p")], want: "3 apps · 2 people" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(appsCount(c.apps), c.want));
});

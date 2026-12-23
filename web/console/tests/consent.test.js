// Tests of lib/consent.js, which says on the consent page where an app is from, where it sends the viewer back to, why
// Cobranch can't ask them about it and whether they may let it run the installation. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { answerOf, appHost, cantAsk, managesInstallation, onThisComputer, sendsTo } from "../public/assets/lib/consent.js";

test("sendsTo", async (t) => {
  const cases = [
    { name: "a host", redirectURI: "https://claude.ai/api/mcp/auth_callback", want: "claude.ai", local: false },
    { name: "localhost on any port", redirectURI: "http://localhost:53412/callback", want: "This computer (localhost)", local: true },
    { name: "the IPv4 loopback", redirectURI: "http://127.0.0.1:8080/callback", want: "This computer (localhost)", local: true },
    { name: "the IPv6 loopback", redirectURI: "http://[::1]:8080/callback", want: "This computer (localhost)", local: true },
    { name: "another IPv4 loopback address", redirectURI: "http://127.0.0.2/callback", want: "This computer (localhost)", local: true },
    { name: "an IPv4 loopback address written short", redirectURI: "http://127.1/callback", want: "This computer (localhost)", local: true },
    { name: "the IPv6 loopback written whole", redirectURI: "http://[0:0:0:0:0:0:0:1]/callback", want: "This computer (localhost)", local: true },
    { name: "an IPv6 address mapping the IPv4 loopback", redirectURI: "http://[::ffff:127.0.0.1]/callback", want: "This computer (localhost)", local: true },
    { name: "an IPv6 address mapping another IPv4 address", redirectURI: "http://[::ffff:128.0.0.1]/callback", want: "[::ffff:8000:1]", local: false },
    { name: "an address beside the IPv4 loopback range", redirectURI: "http://128.0.0.1/callback", want: "128.0.0.1", local: false },
    { name: "a host that starts like a loopback address", redirectURI: "https://127.0.0.1.example.com/callback", want: "127.0.0.1.example.com", local: false },
    { name: "a host that starts like localhost", redirectURI: "https://localhost.example.com/callback", want: "localhost.example.com", local: false },
    { name: "not an address", redirectURI: "nowhere", want: "nowhere", local: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      assert.equal(sendsTo(c.redirectURI), c.want);
      assert.equal(onThisComputer(c.redirectURI), c.local);
    });
  }
});

test("managesInstallation", async (t) => {
  const cases = [
    { name: "an administrator", viewer: { permissions: ["installation.manage", "installation.users.manage", "orgs.create"] }, want: true },
    { name: "a person who creates organizations", viewer: { permissions: ["orgs.create"] }, want: false },
    { name: "a person who holds nothing at the installation", viewer: { permissions: [] }, want: false },
    { name: "nobody signed in", viewer: null, want: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(managesInstallation(c.viewer), c.want));
  }
});

test("appHost", () => {
  assert.equal(appHost("https://claude.ai/oauth/mcp-oauth-client-metadata"), "claude.ai");
});

test("cantAsk", async (t) => {
  const cases = [
    { name: "a redirect its document doesn't list", code: "redirect_uri", clientID: "https://example.com/oauth/client.json",
      want: "The app's document, at example.com/oauth/client.json, doesn't list the address the app asked to send you back to. Nothing was shared. Go back to the app and try again." },
    { name: "a document Cobranch couldn't read", code: "client_document", clientID: "https://example.com/c.json",
      want: "Cobranch couldn't read the app's document, at example.com/c.json, or it isn't one an app signs in with. Nothing was shared. Go back to the app and try again." },
    { name: "an ID that is no document's address", code: "client_id", clientID: "my-app",
      want: "The app didn't name itself by the address of its document, so Cobranch can't tell which app it is. Nothing was shared. Go back to the app and try again." },
    { name: "an expired request", code: "expired",
      want: "The app's request expired, or was answered already. Nothing was shared. Go back to the app and try again." },
    { name: "a code the page doesn't know", code: "internal",
      want: "Something went wrong on our side. Nothing was shared. Go back to the app and try again." },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(cantAsk(c.code, c.clientID), c.want));
});

test("answerOf", async (t) => {
  const cases = [
    { name: "deny", allow: false, access: "write", picked: ["a"], want: { allow: false } },
    { name: "allow everywhere", allow: true, access: "read", picked: null, want: { allow: true, access: "read", organizations: null } },
    { name: "allow in picked organizations", allow: true, access: "write", picked: ["a", "b"], want: { allow: true, access: "write", organizations: ["a", "b"] } },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(answerOf(c.allow, c.access, c.picked), c.want));
});

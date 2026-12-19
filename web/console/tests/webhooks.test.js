// Tests of lib/webhookdata.js, what the Console makes of webhooks' data: the body a webhook's form sends, which events
// it shows, what it watches, which webhooks a header may copy from, and how its deliveries read. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h uses.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName, className: "", children: [], attributes: new Map() });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
}
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag) };
const { answered, branchField, clock, copyLabel, copySources, deliveryLine, eventKinds, eventTags, isRepositoryPath, standingOf, wantedEvents, watchedIssues, watchHelp, watchTags, webhookBody } =
  await import("../public/assets/lib/webhookdata.js");

test("webhookBody", async (t) => {
  const cases = [
    {
      name: "a new header sends its value",
      headers: [["Authorization", "Bearer sk-1"]],
      want: [{ name: "Authorization", value: "Bearer sk-1" }],
    },
    {
      name: "a sealed header left empty goes by its name alone, which keeps its value",
      headers: [["Authorization", ""], ["X-Team", "web"]],
      want: [{ name: "Authorization" }, { name: "X-Team", value: "web" }],
    },
    {
      name: "names are trimmed, values are not",
      headers: [[" X-Token ", " t "]],
      want: [{ name: "X-Token", value: " t " }],
    },
    { name: "no headers sends none", headers: [], want: [] },
    {
      name: "a copied header goes by its name and the webhook it copies from, with no value",
      headers: [[" Authorization ", "", "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"], ["anthropic-version", "2023-06-01"]],
      want: [{ name: "Authorization", fromWebhookID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b" }, { name: "anthropic-version", value: "2023-06-01" }],
    },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const body = webhookBody(" https://hooks.example.com/fire ", ["push"], "text", c.headers);
      assert.deepEqual(body, { url: "https://hooks.example.com/fire", events: ["push"], bodyFormat: "text", branches: [], issues: [], headers: c.want });
    });
  }
  const watches = [
    { name: "empty fields send empty lists, which watch everything", branches: "", issues: "", want: [[], []] },
    { name: "names and numbers are split at commas and trimmed", branches: " live-3, release/2.4 ", issues: "12, 31", want: [["live-3", "release/2.4"], [12, 31]] },
    { name: "empty words are dropped", branches: "live-3,, ,", issues: ",12,", want: [["live-3"], [12]] },
    { name: "an issue may keep its #", branches: "", issues: "#12, 31", want: [[], [12, 31]] },
    { name: "a quoted name keeps its commas", branches: 'live-3, "release,2024"', issues: "", want: [["live-3", "release,2024"], []] },
    { name: "a quoted name doubles its own quotes", branches: '"say""hi"', issues: "", want: [['say"hi'], []] },
  ];
  for (const c of watches) {
    await t.test(c.name, () => {
      const body = webhookBody("https://hooks.example.com", ["run.ended"], "text", [], c.branches, c.issues);
      assert.deepEqual([body.branches, body.issues], c.want);
    });
  }
  await t.test("a webhook that wants no event is refused unsent", () => {
    assert.throws(() => webhookBody("https://hooks.example.com", [], "event", []), { message: "Choose at least one event.", status: 400 });
  });
});

test("eventTags", async (t) => {
  // shown is what the tags read, and whether they read as one that says every event.
  const shown = (tags) => [tags].flat().map((tag) => [tag.className, tag.children.join("")]);
  const cases = [
    { name: "every event is one tag", events: eventKinds.map(([kind]) => kind), want: [["tag tone-info", "Every event"]] },
    { name: "some events are a tag each, in the Events field's order", events: ["run.ended", "push"], want: [["tag", "Push"], ["tag", "Run ended"]] },
    { name: "an event the Console doesn't list yet shows by its API name", events: ["branch.renamed", "review.submitted"], want: [["tag", "Review submitted"], ["tag", "branch.renamed"]] },
    {
      name: "every event and one the Console doesn't list yet",
      events: [...eventKinds.map(([kind]) => kind), "branch.renamed"],
      want: [["tag tone-info", "Every event"], ["tag", "branch.renamed"]],
    },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(shown(eventTags(c.events)), c.want));
  }
});

test("branchField", async (t) => {
  const cases = [
    { name: "no branches is an empty field", branches: [], want: "" },
    { name: "names are comma-separated", branches: ["live-3", "release/2.4"], want: "live-3, release/2.4" },
    { name: "a name with a comma is quoted", branches: ["live-3", "release,2024"], want: 'live-3, "release,2024"' },
    { name: "a name with a quote is quoted, its quote doubled", branches: ['say"hi'], want: '"say""hi"' },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(branchField(c.branches), c.want));
    await t.test(c.name + ", and reads back as the same names", () => {
      assert.deepEqual(webhookBody("https://hooks.example.com", ["push"], "event", [], branchField(c.branches)).branches, c.branches);
    });
  }
});

test("isRepositoryPath", async (t) => {
  const cases = [
    { name: "a repository's webhooks", path: "/orgs/acme/repos/website/webhooks", want: true },
    { name: "an organization's webhooks", path: "/orgs/acme/webhooks", want: false },
    { name: "an organization whose slug is repos", path: "/orgs/repos/webhooks", want: false },
    { name: "a repository named repos of an organization named repos", path: "/orgs/repos/repos/repos/webhooks", want: true },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(isRepositoryPath(c.path), c.want));
  }
});

test("watchHelp", async (t) => {
  const cases = [
    { name: "an organization's webhook matches a name in every repository", inRepository: false, want: /A branch name matches in every repository\.$/ },
    { name: "a repository's webhook says nothing of other repositories", inRepository: true, want: /merge\.$/ },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.match(watchHelp(c.inRepository), c.want));
  }
});

test("watchedIssues", async (t) => {
  const refused = [
    { name: "a word", issues: "12, twelve", word: "twelve" },
    { name: "zero", issues: "0", word: "0" },
    { name: "a negative number", issues: "-4", word: "-4" },
    { name: "a fraction", issues: "1.5", word: "1.5" },
    { name: "a bare #", issues: "#", word: "#" },
  ];
  for (const c of refused) {
    await t.test(c.name + " is refused unsent", () => {
      assert.throws(() => watchedIssues(c.issues), { message: "Issues are numbers, such as 12 or 31. “" + c.word + "” is not one.", status: 400 });
    });
  }
});

test("watchTags", async (t) => {
  // shown is what the tags read, and which icon each carries.
  const shown = (tags) => tags.map((tag) => [tag.children[0].className, tag.children[1]]);
  const cases = [
    { name: "a webhook that watches nothing has no tags", w: { branches: [], issues: [] }, want: [] },
    {
      name: "branches come first, then issues by their number",
      w: { branches: ["live-3", "release/2.4"], issues: [12] },
      want: [["icon", "live-3"], ["icon", "release/2.4"], ["icon", "#12"]],
    },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(shown(watchTags(c.w)), c.want));
  }
  await t.test("a branch carries the branch icon and an issue the issue icon", () => {
    const [branch, issue] = watchTags({ branches: ["live-3"], issues: [12] });
    assert.match(branch.children[0].innerHTML, /M18 9a9 9 0 0 1-9 9/);
    assert.match(issue.children[0].innerHTML, /r="1"/);
  });
});

test("copyLabel", async (t) => {
  const cases = [
    { name: "a long path keeps its last two parts", url: "https://api.anthropic.com/v1/claude_code/routines/trig_01Ab7Qk3/fire", want: "api.anthropic.com/…/trig_01Ab7Qk3/fire" },
    { name: "a path of two parts stays whole", url: "https://deploy.example.com/hooks/cobranch", want: "deploy.example.com/hooks/cobranch" },
    { name: "a path of one part stays whole", url: "https://hooks.example.com/cobranch", want: "hooks.example.com/cobranch" },
    { name: "no path is the host alone", url: "https://hooks.example.com/", want: "hooks.example.com" },
    { name: "a port stays with the host", url: "https://hooks.example.com:8443/a/b/c", want: "hooks.example.com:8443/…/b/c" },
    { name: "what isn't a URL stays as it is", url: "not a url", want: "not a url" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(copyLabel(c.url), c.want));
  }
});

test("copySources", async (t) => {
  const routine = { id: "w1", headerNames: ["Authorization", "anthropic-version"] };
  const bare = { id: "w2", headerNames: [] };
  const other = { id: "w3", headerNames: ["X-Token"] };
  const cases = [
    { name: "a new webhook may copy from every webhook with headers", exceptID: null, want: [routine, other] },
    { name: "a changed webhook doesn't copy from itself", exceptID: "w1", want: [other] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(copySources([routine, bare, other], c.exceptID), c.want));
  }
});

test("wantedEvents", async (t) => {
  const cases = [
    { name: "a new webhook sends what is checked", checked: ["push"], current: [], want: ["push"] },
    { name: "unchecking a listed kind drops it", checked: ["push"], current: ["push", "run.ended"], want: ["push"] },
    { name: "a kind the Console doesn't list yet is kept", checked: ["push"], current: ["push", "branch.renamed"], want: ["push", "branch.renamed"] },
    { name: "the auto-merge kind is listed, so unchecking it drops it", checked: [], current: ["auto_merge.changed"], want: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(wantedEvents(c.checked, c.current), c.want));
  }
});

test("standingOf", async (t) => {
  const cases = [
    { name: "delivered", d: { state: "delivered", attemptCount: 1 }, want: ["Delivered", "success"] },
    { name: "failed", d: { state: "failed", attemptCount: 12 }, want: ["Failed", "danger"] },
    { name: "pending and tried is retrying", d: { state: "pending", attemptCount: 2 }, want: ["Retrying", "warning"] },
    { name: "pending and untried is pending", d: { state: "pending", attemptCount: 0 }, want: ["Pending", "info"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(standingOf(c.d), c.want));
  }
});

test("answered", async (t) => {
  const cases = [
    { name: "a status line the reason holds", d: { statusCode: 503, reason: "the receiver answered 503 Service Unavailable" }, want: "503 Service Unavailable" },
    { name: "a known code alone gets its words", d: { statusCode: 200 }, want: "200 OK" },
    { name: "an unknown code alone stays a code", d: { statusCode: 418 }, want: "418" },
    { name: "nothing answered, with why", d: { reason: "dial tcp: i/o timeout" }, want: "no answer (dial tcp: i/o timeout)" },
    { name: "nothing answered", d: {}, want: "no answer" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(answered(c.d), c.want));
  }
});

test("deliveryLine", async (t) => {
  const dueAt = "2026-12-14T12:40:00Z";
  const cases = [
    { name: "delivered on the first try", d: { state: "delivered", attemptCount: 1, statusCode: 200 }, want: "200 OK on the first try." },
    { name: "delivered on a later try", d: { state: "delivered", attemptCount: 3, statusCode: 204 }, want: "204 No Content on try 3." },
    {
      name: "failed after the receiver answered",
      d: { state: "failed", attemptCount: 12, statusCode: 500, reason: "the receiver answered 500 Internal Server Error" },
      want: "Gave up after a day: try 12 got 500 Internal Server Error.",
    },
    { name: "failed for a reason of its own", d: { state: "failed", attemptCount: 0, reason: "the receiver's address is not allowed" }, want: "The receiver's address is not allowed." },
    { name: "failed without a reason", d: { state: "failed", attemptCount: 0 }, want: "Gave up." },
    { name: "waiting for its first try", d: { state: "pending", attemptCount: 0 }, want: "Waiting for its first try." },
    {
      name: "retrying",
      d: { state: "pending", attemptCount: 2, statusCode: 503, reason: "the receiver answered 503 Service Unavailable", dueAt },
      want: "Try 2 got 503 Service Unavailable. Trying again at " + clock(dueAt) + ".",
    },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(deliveryLine(c.d), c.want));
  }
});

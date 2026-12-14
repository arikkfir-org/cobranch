// Tests of lib/webhookdata.js, what the Console makes of webhooks' data: the body a webhook's form sends, which events
// it shows, and how its deliveries read. Run with `node --test web/console/tests/`.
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
const { answered, clock, deliveryLine, eventKinds, eventTags, standingOf, wantedEvents, webhookBody } = await import("../public/assets/lib/webhookdata.js");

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
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const body = webhookBody(" https://hooks.example.com/fire ", ["push"], "text", c.headers);
      assert.deepEqual(body, { url: "https://hooks.example.com/fire", events: ["push"], bodyFormat: "text", headers: c.want });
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

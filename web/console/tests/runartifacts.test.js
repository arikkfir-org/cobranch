// Tests of a run's artifacts on its page (lib/run.js): the Artifacts card, a row per artifact that downloads its
// archive, and the artifacts a job keeps and takes in its definition as /cobranch.yaml writes them. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/icons.js's icon use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), style: { setProperty() {} } });
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {} };
globalThis.window = globalThis;
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { artifactsCard, expiry, jobYAML } = await import("../public/assets/lib/run.js");

test("artifactsCard links each artifact's archive", () => {
  const card = artifactsCard("/orgs/acme/repos/api", { number: 7 }, [{ name: "dist", sizeBytes: 3 << 20 }, { name: "test report", sizeBytes: 512 }]);
  const [header, nav] = card.children;
  assert.equal(card.className, "card");
  assert.equal(header.children[0].children[0], "Artifacts");
  assert.equal(nav.getAttribute("aria-label"), "Artifacts");
  const cases = [
    { name: "an artifact", row: nav.children[0], href: "/v1/orgs/acme/repos/api/runs/7/artifacts/dist/content", download: "dist.tar", title: "Download dist, a tar of 3.0 MiB", label: "dist" },
    { name: "a name a URL escapes", row: nav.children[1], href: "/v1/orgs/acme/repos/api/runs/7/artifacts/test%20report/content", download: "test report.tar",
      title: "Download test report, a tar of 512 B", label: "test report" },
  ];
  for (const c of cases) {
    assert.equal(c.row.tagName, "A", c.name);
    assert.equal(c.row.className, "step-row step-row-quiet", c.name);
    assert.ok(c.row.getAttribute("href").endsWith(c.href), c.name + ": " + c.row.getAttribute("href"));
    assert.equal(c.row.getAttribute("download"), c.download, c.name);
    assert.equal(c.row.getAttribute("title"), c.title, c.name);
    assert.equal(c.row.children[1].children[0], c.label, c.name);
  }
});

test("expiry says when an artifact goes", () => {
  const now = Date.parse("2026-12-21T09:00:00Z");
  const cases = [
    { name: "minutes away", artifact: { expiresAt: "2026-12-21T09:40:30Z" }, want: "expires in 40 min" },
    { name: "hours away", artifact: { expiresAt: "2026-12-22T08:59:00Z" }, want: "expires in 23 h" },
    { name: "days away", artifact: { expiresAt: "2026-12-24T10:00:00Z" }, want: "expires in 3 days" },
    { name: "past, before maintenance ran", artifact: { expiresAt: "2026-12-21T08:00:00Z" }, want: "expires soon" },
    { name: "held by a delivery", artifact: { held: true }, want: "kept while delivered" },
    { name: "kept for ever", artifact: { held: false }, want: "" },
  ];
  for (const c of cases) assert.equal(expiry(c.artifact, now), c.want, c.name);
});

test("artifactsCard says when each artifact expires", () => {
  const nav = artifactsCard("/orgs/acme/repos/api", { number: 7 }, [{ name: "dist", sizeBytes: 1, held: true }, { name: "report", sizeBytes: 1, held: false }]).children[1];
  const [time] = nav.children[0].children.slice(2);
  assert.equal(time.className, "step-row-time");
  assert.equal(time.children[0], "kept while delivered");
  assert.equal(nav.children[1].children.slice(2).filter(Boolean).length, 0);
});

test("jobYAML writes the artifacts a job keeps and takes", () => {
  const job = { name: "ci/build", kind: "script", on: { push: {} }, permissions: ["repo.read"], checkout: true, script: "make" };
  const cases = [
    { name: "none", artifacts: undefined, want: [] },
    { name: "an empty list", artifacts: [], want: [] },
    { name: "defaults", artifacts: [{ name: "dist", source: "/app/dist", required: true }],
      want: ["  artifacts:", "    - name: dist", "      source: /app/dist"] },
    { name: "every key", artifacts: [{ name: "report", source: "/report", sizeBytes: 1048576, saveOnFailures: true, retention: "72h0m0s", required: false }],
      want: ["  artifacts:", "    - name: report", "      source: /report", "      size: 1048576", "      saveOnFailures: true", "      retention: 72h", "      required: false"] },
    { name: "one it takes", takes: [{ name: "image", job: "ci/image", target: "/in", required: true }],
      want: ["  artifacts:", "    - artifactName: image", "      target: /in"] },
    { name: "one it keeps, then one it takes, not required", artifacts: [{ name: "dist", source: "/app/dist", required: true }],
      takes: [{ name: "image", job: "ci/image", target: "/in", required: false }],
      want: ["  artifacts:", "    - name: dist", "      source: /app/dist", "    - artifactName: image", "      target: /in", "      required: false"] },
  ];
  for (const c of cases) {
    const lines = jobYAML({ ...job, artifacts: c.artifacts, takes: c.takes });
    const from = lines.indexOf("  artifacts:");
    assert.deepEqual(from < 0 ? [] : lines.slice(from, from + c.want.length), c.want, c.name + ": " + lines.join("\n"));
  }
});

test("jobYAML writes the cloud a job signs in to", () => {
  const job = { name: "ci/build", kind: "script", on: { push: {} }, permissions: ["repo.read"], checkout: true, script: "make" };
  const provider = "projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch";
  const cases = [
    { name: "none", cloud: undefined, want: [] },
    { name: "a provider", cloud: { google: { provider } }, want: ["  cloud:", "    google:", "      provider: " + provider] },
    { name: "a provider and a service account", cloud: { google: { provider, serviceAccount: "reader@p.iam.gserviceaccount.com" } },
      want: ["  cloud:", "    google:", "      provider: " + provider, "      serviceAccount: reader@p.iam.gserviceaccount.com"] },
  ];
  for (const c of cases) {
    const lines = jobYAML({ ...job, cloud: c.cloud });
    const from = lines.indexOf("  cloud:");
    assert.deepEqual(from < 0 ? [] : lines.slice(from, from + c.want.length), c.want, c.name + ": " + lines.join("\n"));
  }
});

test("jobYAML writes the queue a job waits its turn in, after its triggers", () => {
  const job = { name: "apply/network", kind: "script", on: { push: {} }, permissions: ["repo.read"], checkout: true, script: "make" };
  const cases = [
    { name: "none", queue: undefined, want: [] },
    { name: "a queue", queue: "terraform", want: ["  queue: terraform"] },
    { name: "a name with a slash", queue: "infra/apply", want: ["  queue: infra/apply"] },
  ];
  for (const c of cases) {
    const lines = jobYAML({ ...job, queue: c.queue });
    const at = lines.findIndex((l) => l.startsWith("  queue:"));
    assert.deepEqual(at < 0 ? [] : [lines[at]], c.want, c.name + ": " + lines.join("\n"));
    const permissionsAt = lines.findIndex((l) => l.startsWith("  permissions:"));
    if (at >= 0) assert.ok(lines.indexOf("  on:") < at && at < permissionsAt, c.name + ": " + lines.join("\n"));
  }
});

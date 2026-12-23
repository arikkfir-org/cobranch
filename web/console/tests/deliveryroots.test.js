// Tests of lib/deliveryroots.js, the card a delivery's page shows above a root's log: which roots get one, and what
// each kind's card says of its root. Run with `node --test web/console/tests/`.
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
const { countsSentence, objectsSentence, planSentence, resourceAction, resultsSentence, rootCard } = await import("../public/assets/lib/deliveryroots.js");

// texts are the texts of el's cells, in order: each element that holds text alone.
const texts = (el) => (typeof el === "string" ? [el] : el.children.every((c) => typeof c === "string") ? [el.children.join("")]
  : el.children.flatMap(texts));

const digest = "sha256:" + "9c1f4e2a7b3d".padEnd(64, "0");
const replaced = "sha256:" + "e41b90aa3c77".padEnd(64, "1");
const image = (state, destinations) => ({ image: [{ name: "site", state, source: "artifact image of run #412", sourceDigest: digest, destinations }] });
const bucket = (state, counts, objects, name) => ({ bucket: [{ name: "pages", state, source: "artifact pages of run #42",
  destination: "gs://example-docs/", bucket: name, counts, objects }] });
const terraform = (report) => ({ terraform: [{ name: "storage", resources: [], ...report }] });
const touched = (name, kind, action) => ({ group: "", version: "v1", kind, namespace: "shop", name, action });
const object = (name, kind, health, more) => ({ version: "v1", kind, namespace: "shop", name, health, message: "", root: "app", delivery: 18, ...more });

test("rootCard", async (t) => {
  const cases = [
    { name: "an image root's copies in a look for drift", root: { name: "site", kind: "image" }, look: true,
      reports: image("published", [{ reference: "r.example.com/site:main", digest, state: "copied", replacedDigest: replaced },
        { reference: "r.example.com/site:latest", digest, state: "present" }]),
      want: ["Image", "Published", "Source", "artifact image of run #412", "Digest", digest, "Drift", "1 of 2 tags held another image, and was put back",
        "Destinations", "2 tags · 1 copied", "Destination", "State", "Replaced", "r.example.com/site:main", "Copied", "sha256:e41b90aa3c77",
        "r.example.com/site:latest", "Already in place", "–"] },
    { name: "an image root's copies after a push say nothing of drift", root: { name: "site", kind: "image" },
      reports: image("published", [{ reference: "r.example.com/site:main", digest, state: "copied", replacedDigest: replaced }]),
      want: ["Image", "Published", "Source", "artifact image of run #412", "Digest", digest, "Destinations", "1 tag · 1 copied", "Destination", "State", "Replaced",
        "r.example.com/site:main", "Copied", "sha256:e41b90aa3c77"] },
    { name: "an image root's dry run", root: { name: "site", kind: "image", dependsOn: ["db"] },
      reports: image("pending", [{ reference: "r.example.com/site:main", digest: replaced, state: "differs" },
        { reference: "r.example.com/site:new", digest: "", state: "missing" }, { reference: "r.example.com/site:latest", digest, state: "present" }]),
      want: ["Image", "Would copy", "Source", "artifact image of run #412", "Digest", digest, "Dry run", "Nothing was copied", "Depends on", "db",
        "Destinations", "2 of 3 tags would change", "Destination", "State", "A delivery would", "r.example.com/site:main", "Differs",
        "Replace it", "r.example.com/site:new", "Missing", "Copy it", "r.example.com/site:latest", "Already in place", "—"] },
    { name: "an image root that reported nothing", root: { name: "site", kind: "image" }, reports: {}, want: null },
    { name: "a bucket root's changed objects, the unchanged counted", root: { name: "pages", kind: "bucket" },
      reports: bucket("published", { written: 1, deleted: 1, unchanged: 233 }, [{ key: "a.md", state: "written" }, { key: "old.md", state: "deleted" },
        { key: "same.md", state: "unchanged" }], "docs"),
      want: ["Bucket", "Published", "Source", "artifact pages of run #42", "Destination", "docs · gs://example-docs/", "Objects",
        "1 written · 1 deleted · 233 unchanged", "Objects", "2 changed of 235", "Object", "State", "a.md", "Written", "old.md", "Deleted"] },
    { name: "a bucket root's long list", root: { name: "pages", kind: "bucket" },
      reports: bucket("published", { written: 9, unchanged: 2 }, Array.from({ length: 9 }, (_, i) => ({ key: "f" + i, state: "written" }))),
      want: ["Bucket", "Published", "Source", "artifact pages of run #42", "Destination", "gs://example-docs/", "Objects", "9 written · 2 unchanged",
        "Objects", "9 changed of 11", "Object", "State", ...Array.from({ length: 8 }, (_, i) => ["f" + i, "Written"]).flat(),
        "Showing 8 of the 9 objects it changed. The 2 unchanged are counted, not listed.", "Show all 9"] },
    { name: "a bucket root's dry run", root: { name: "pages", kind: "bucket" },
      reports: bucket("pending", { missing: 1, differs: 1, extra: 1 }, [{ key: "new.md", state: "missing" }, { key: "a.md", state: "differs" },
        { key: "old.md", state: "extra" }]),
      want: ["Bucket", "Would publish", "Source", "artifact pages of run #42", "Destination", "gs://example-docs/", "Objects", "1 missing · 1 differ · 1 extra",
        "Dry run", "Nothing was written or deleted", "Objects", "3 would change of 3", "Object", "State", "A delivery would", "new.md", "Missing", "Write it",
        "a.md", "Differs", "Write it", "old.md", "Extra", "Delete it"] },
    { name: "a bucket root that changed nothing", root: { name: "pages", kind: "bucket" }, reports: bucket("unchanged", { unchanged: 4 }, []),
      want: ["Bucket", "Unchanged", "Source", "artifact pages of run #42", "Destination", "gs://example-docs/", "Objects", "4 unchanged", "Objects",
        "0 changed of 4", "Every object already matched: nothing to write or delete."] },
    { name: "a Terraform root's applied plan", root: { name: "storage", kind: "terraform", dependsOn: ["network"] },
      reports: terraform({ state: "applied", addCount: 1, changeCount: 1, destroyCount: 2, resources: [
        { address: "google_storage_bucket.docs", actions: ["update"], attributes: ["labels", "lifecycle_rule"] },
        { address: "module.cdn.backend", actions: ["delete", "create"], attributes: ["bucket_name"] },
        { address: "google_iam.legacy", actions: ["delete"] }] }),
      want: ["Terraform", "Applied", "Plan", "1 to add · 1 to change · 2 to destroy", "Depends on", "network", "Resources",
        "3 touched · the plan’s values are never shown", "Resource", "Action", "Changed attributes", "google_storage_bucket.docs", "Update",
        "labels, lifecycle_rule", "module.cdn.backend", "Replace", "bucket_name", "google_iam.legacy", "Delete", "–"] },
    { name: "a Terraform root whose apply failed", root: { name: "storage", kind: "terraform", reason: "terraform apply failed: exit status 1" },
      reports: terraform({ state: "failed", addCount: 1, resources: [{ address: "google_iam.writer", actions: ["create"] }] }),
      want: ["Terraform", "Failed", "Reason", "Terraform apply failed: exit status 1. The log says how far the apply got.", "Plan", "1 to add", "Resources",
        "1 planned · which of them were applied is only in the log", "Resource", "Action", "Changed attributes", "google_iam.writer", "Create", "–"] },
    { name: "a Terraform root's apply, each resource applied, and its outputs", root: { name: "storage", kind: "terraform" },
      reports: terraform({ state: "applied", addCount: 1, resources: [{ address: "google_storage_bucket.docs", actions: ["create"], result: "applied" }],
        outputs: [{ name: "bucket_url", sensitive: false, value: "gs://example-docs" }, { name: "empty", sensitive: false, value: "" },
          { name: "deploy_key", sensitive: true }] }),
      want: ["Terraform", "Applied", "Plan", "1 to add", "Resources", "1 touched · the plan’s values are never shown", "Resource", "Action",
        "Changed attributes", "Apply", "google_storage_bucket.docs", "Create", "–", "Applied", "Outputs", "3 outputs · 1 sensitive", "Output", "Value",
        "bucket_url", "gs://example-docs", "empty", "—", "deploy_key", "Sensitive"] },
    { name: "a Terraform root whose apply failed, each resource with how it ended", root: { name: "storage", kind: "terraform",
      reason: "terraform apply exited 1: Error 403" },
      reports: terraform({ state: "failed", addCount: 2, changeCount: 1, resources: [{ address: "google_storage_bucket.docs", actions: ["update"], result: "applied" },
        { address: "google_iam.writer", actions: ["create"], result: "failed", error: "Error 403: Permission denied" },
        { address: "google_iam.reader", actions: ["create"], result: "unreached" }] }),
      want: ["Terraform", "Failed", "Reason", "Terraform apply exited 1: Error 403.", "Plan", "2 to add · 1 to change", "Resources",
        "3 planned · 1 applied · 1 failed · 1 not reached", "Resource", "Action", "Changed attributes", "Apply", "google_storage_bucket.docs", "Update", "–",
        "Applied", "google_iam.writer", "Create", "–", "Failed", "Error 403: Permission denied", "google_iam.reader", "Create", "–", "Not reached"] },
    { name: "a Terraform root whose plan touches more than its pod reports", root: { name: "storage", kind: "terraform" },
      reports: terraform({ state: "planned", addCount: 600, resources: Array.from({ length: 500 }, (_, i) => ({ address: "r" + i, actions: ["create"] })) }),
      want: ["Terraform", "Planned", "Plan", "600 to add", "Resources", "500 planned · the plan’s values are never shown", "Resource", "Action", "Changed attributes",
        ...Array.from({ length: 500 }, (_, i) => ["r" + i, "Create", "–"]).flat(), "Showing the first 500 resources its plan touches; its log has them all."] },
    { name: "a Terraform root with nothing to change", root: { name: "storage", kind: "terraform" }, reports: terraform({ state: "unchanged" }),
      want: ["Terraform", "Unchanged", "Plan", "No changes", "Resources", "none touched", "Its plan touches no resources: what is live matches the commit."] },
    { name: "a Kubernetes root's objects, another root's left out, with what its apply did and what it pruned",
      root: { name: "app", kind: "kubernetes", objects: [touched("api", "Deployment", "configured"), touched("api", "Service", "unchanged"),
        touched("crd", "CustomResourceDefinition", "created"), touched("old", "ConfigMap", "pruned")] }, e: { namespace: "shop" },
      reports: { objects: [object("api", "Deployment", "healthy", { readiness: "2/2" }), object("worker", "Deployment", "progressing", { readiness: "1/2" }),
        object("api", "Service", "healthy"), object("crd", "CustomResourceDefinition", "healthy", { root: "crds" })] },
      want: ["Kubernetes", "Progressing", "Namespace", "shop", "Objects", "3 applied · 2 healthy · 1 progressing", "Objects", "3 applied by #18",
        "Object", "Kind", "Apply", "Health", "Ready", "api", "Deployment", "Configured", "Healthy", "2/2", "worker", "Deployment", "—", "Progressing", "1/2",
        "api", "Service", "Unchanged", "Healthy", "—", "old", "ConfigMap", "Pruned", "—", "—"] },
    { name: "the one root of a delivery that lists none holds the objects that name no root", root: { name: "*", kind: "kubernetes" },
      reports: { objects: [object("api", "Service", "healthy", { root: undefined, delivery: undefined })] },
      want: ["Kubernetes", "Healthy", "Objects", "1 applied · 1 healthy", "Objects", "1 applied", "Object", "Kind", "Apply", "Health", "Ready", "api", "Service", "—", "Healthy", "—"] },
    { name: "a Kubernetes root that pruned all it held", root: { name: "app", kind: "kubernetes", objects: [touched("old", "ConfigMap", "pruned")] },
      reports: { objects: [] },
      want: ["Kubernetes", "Objects", "1 object pruned", "Objects", "1 object pruned", "Object", "Kind", "Apply", "Health", "Ready", "old", "ConfigMap", "Pruned", "—", "—"] },
    { name: "a Kubernetes root the delivery didn't run, as its commit dropped it", e: { namespace: "shop" },
      root: { name: "worker", kind: "kubernetes", state: "succeeded", objects: [touched("worker", "Service", "pruned"), touched("worker", "Deployment", "pruned")] },
      reports: { objects: [object("api", "Service", "healthy")] },
      want: ["Kubernetes", "Namespace", "shop", "Objects", "2 objects pruned", "Objects", "2 objects pruned", "Object", "Kind", "Apply", "Health", "Ready",
        "worker", "Service", "Pruned", "—", "—", "worker", "Deployment", "Pruned", "—", "—"] },
    { name: "a teardown's Kubernetes root, its torn-down environment's last inventory holding what it deleted", e: { namespace: "shop" },
      root: { name: "app", kind: "kubernetes", state: "succeeded", startedAt: "2026-12-23T09:00:00Z",
        objects: [touched("api", "Deployment", "pruned"), touched("api", "Service", "pruned")] },
      reports: { objects: [object("api", "Deployment", "healthy", { readiness: "2/2", message: "All 2 replicas are ready" }), object("api", "Service", "healthy")] },
      want: ["Kubernetes", "Namespace", "shop", "Objects", "2 objects pruned", "Objects", "2 objects pruned", "Object", "Kind", "Apply", "Health", "Ready",
        "api", "Deployment", "Pruned", "—", "—", "api", "Service", "Pruned", "—", "—"] },
    { name: "a teardown's Kubernetes root still deleting, an object it left listed as the environment holds it, before one it deleted",
      e: { namespace: "shop" }, root: { name: "app", kind: "kubernetes", state: "running", startedAt: "2026-12-23T09:00:00Z", objects: [touched("api", "Service", "pruned")] },
      reports: { objects: [object("api", "Service", "healthy"), object("api", "Deployment", "healthy", { readiness: "2/2" })] },
      want: ["Kubernetes", "Healthy", "Namespace", "shop", "Objects", "1 applied · 1 healthy", "Objects", "1 applied by #18", "Object", "Kind", "Apply", "Health", "Ready",
        "api", "Deployment", "—", "Healthy", "2/2", "api", "Service", "Pruned", "—", "—"] },
    { name: "a teardown's root for what no root applied", root: { name: "", kind: "kubernetes", state: "succeeded", objects: [touched("old", "ConfigMap", "pruned")] },
      reports: { objects: [object("old", "ConfigMap", "healthy", { root: undefined })] },
      want: ["Kubernetes", "Objects", "1 object pruned", "Objects", "1 object pruned", "Object", "Kind", "Apply", "Health", "Ready", "old", "ConfigMap", "Pruned", "—", "—"] },
    { name: "a Kubernetes root whose environment holds none of its objects", root: { name: "app", kind: "kubernetes" }, reports: { objects: [] }, want: null },
    { name: "a Helm root's release, its objects and its notes", root: { name: "app", kind: "helm", state: "succeeded", dependsOn: ["cache"],
      release: { name: "shop", namespace: "shop", revision: 3, status: "deployed", chart: "shop", chartVersion: "0.4.0", notes: "Installed." },
      objects: [touched("shop", "ConfigMap", "created"), touched("old", "Secret", "pruned")] },
      reports: { objects: [object("shop", "ConfigMap", "healthy")] },
      want: ["Release", "Deployed", "revision 3", "Name", "shop", "Namespace", "shop", "Chart", "shop 0.4.0", "Depends on", "cache", "Objects", "1 in the release",
        "Object", "Kind", "Apply", "Health", "Ready", "shop", "ConfigMap", "Created", "Healthy", "—", "old", "Secret", "Pruned", "—", "—", "Notes", "NOTES.txt of revision 3", "1", "Installed."] },
    { name: "a Helm root's uninstall, with the objects it deleted", root: { name: "app", kind: "helm", state: "succeeded",
      release: { name: "shop", namespace: "shop", revision: 3, status: "uninstalled", chart: "shop", chartVersion: "0.4.0", uninstalled: true },
      objects: [touched("shop", "Deployment", "pruned"), touched("shop", "ConfigMap", "pruned")] },
      reports: { objects: [] },
      want: ["Release", "Uninstalled", "revision 3", "Name", "shop", "Namespace", "shop", "Chart", "shop 0.4.0", "Objects", "2 objects pruned",
        "Object", "Kind", "Apply", "Health", "Ready", "shop", "Deployment", "Pruned", "—", "—", "shop", "ConfigMap", "Pruned", "—", "—",
        "The commit no longer declares this root, so the delivery uninstalled its release."] },
    { name: "a Helm root Helm is at work on", root: { name: "app", kind: "helm", state: "running", release: { name: "shop", namespace: "shop" } }, reports: {},
      want: ["Release", "Name", "shop", "Namespace", "shop", "Helm is at work on it; its revision, status and chart show here once it is done."] },
    { name: "a Helm root planned before deliveries kept releases", root: { name: "app", kind: "helm" }, reports: {}, want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const card = rootCard(c.root, { e: c.e || null, reports: c.reports, ended: false, look: Boolean(c.look) });
      assert.deepEqual(card && texts(card), c.want);
    });
  }
});

test("the sentences of a root's card", async (t) => {
  const cases = [
    { name: "a bucket's counts, in the order its states read", got: countsSentence({ unchanged: 2, deleted: 1, written: 3 }), want: "3 written · 1 deleted · 2 unchanged" },
    { name: "a bucket that holds nothing", got: countsSentence({}), want: "None" },
    { name: "a plan that only destroys", got: planSentence({ addCount: 0, changeCount: 0, destroyCount: 2 }), want: "2 to destroy" },
    { name: "a plan that changes nothing", got: planSentence({}), want: "No changes" },
    { name: "a resource a plan creates before it deletes is replaced", got: resourceAction(["create", "delete"]), want: "replace" },
    { name: "a resource a plan updates", got: resourceAction(["update"]), want: "update" },
    { name: "an apply's results, those with none left out", got: resultsSentence([{ result: "unreached" }, { result: "applied" }, { result: "unreached" }]),
      want: "3 planned · 1 applied · 2 not reached" },
    { name: "objects by health, the healthy first", got: objectsSentence([{ health: "degraded" }, { health: "healthy" }, { health: "healthy" }]),
      want: "3 applied · 2 healthy · 1 degraded" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(c.got, c.want));
});

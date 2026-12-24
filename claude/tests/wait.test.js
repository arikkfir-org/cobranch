// Tests of the plugin's waiting script, skills/working-in-cobranch/scripts/wait-for-events.sh: which events end a wait,
// what each line says, what passes in silence, what it asks Cobranch for, and that every ending says where to wait
// from. The script itself runs, under bash with curl and jq, against a local server that answers its reads in order.
// Run with `node --test claude/tests/`.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import http from "node:http";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("../plugin/skills/working-in-cobranch/scripts/wait-for-events.sh", import.meta.url));
const branch = "fix-footer";
const sha = "abc1234def";

// wait runs the script with args against a server that answers its nth read with pages[n]: an array of events, as a
// page whose cursor is n+1, or {status, body} for any other answer. A read past the last page is held open, so the
// script waits until onRead, called with each read's number and the script's process, stops it. It answers the
// script's exit code, the lines it printed, what it wrote to stderr, and its reads.
async function wait(args, pages, { token = "test-token", onRead = () => {} } = {}) {
  const reads = [];
  let child;
  const server = http.createServer((request, response) => {
    const number = reads.length;
    reads.push({ query: new URL(request.url, "http://cobranch").searchParams, path: request.url.split("?")[0], authorization: request.headers.authorization });
    const page = pages[number];
    if (Array.isArray(page)) {
      response.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ events: page, cursor: String(number + 1), truncated: false }));
    } else if (page) {
      response.writeHead(page.status, { "content-type": page.type || "application/json" }).end(typeof page.body === "string" ? page.body : JSON.stringify(page.body));
    }
    if (page) response.on("finish", () => onRead(number, child));
    else onRead(number, child);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const env = { PATH: process.env.PATH, COBRANCH_URL: `http://127.0.0.1:${server.address().port}` };
  if (token) env.COBRANCH_TOKEN = token;
  child = spawn("bash", [script, ...args], { env });
  let out = "";
  let err = "";
  child.stdout.on("data", (data) => (out += data));
  child.stderr.on("data", (data) => (err += data));
  const code = await new Promise((resolve) => child.on("close", resolve));
  server.closeAllConnections();
  await new Promise((resolve) => server.close(resolve));
  return { code, lines: out.split("\n").filter(Boolean), err, reads };
}

// event is an event of kind as the feed answers it, done by Olivia unless fields say otherwise.
function event(kind, fields = {}) {
  return { id: "e-1", kind, at: "2026-12-24T14:00:00Z", actor: { id: "u-1", name: "Olivia", kind: "user" }, ...fields };
}

const run = (state, fields = {}) => event("run.ended", { actor: { name: "lint", kind: "job" }, run: { number: 7, state, sha, ref: "refs/heads/" + branch, job: { name: "lint" }, ...fields } });
const review = (id, state) => event("review.submitted", { actor: { name: "Reviewer", kind: "agent" }, review: { id, sha, state, branches: [{ name: branch }] } });
const message = (id, actor = {}) => event("message.posted", { actor: { name: "Olivia", kind: "user", ...actor }, branch: { name: branch }, thread: { id: "t-1" }, message: { id } });
const merged = event("branch.merged", { branch: { name: branch, head: sha } });
const autoMerge = (action, fields) => event("auto_merge.changed", { action, branch: { name: branch }, autoMerge: fields });
const delivery = (fields, target = "production") => event("delivery.ended", { actor: { name: target, kind: "environment" }, delivery: { number: 3, kind: "deliver", state: "succeeded", sha, environment: { branch: "main" }, ...fields } });
const push = (refs) => event("push", { push: { refs } });
const mergedLine = "Olivia merged it at abc1234.";

test("an event the wait names ends it with a line that says what happened, and every other passes in silence", async () => {
  const cases = [
    { name: "a failed run", events: [run("failed")], want: ["Run #7 (lint) failed at abc1234."] },
    { name: "a run that passed, and one that was cancelled", events: [run("succeeded"), run("cancelled")], want: [] },
    { name: "a review", events: [review("r-1", "changes_requested")], want: ["Reviewer submitted review r-1 of abc1234: changes requested."] },
    { name: "a person's message", events: [message("m-1")], want: ["Olivia posted message m-1 in thread t-1."] },
    { name: "an agent's message, whose review ends the wait instead", events: [message("m-2", { name: "Reviewer", kind: "agent" })], want: [] },
    { name: "the merge", events: [merged], want: [mergedLine] },
    { name: "the branch out of the queue, its auto-merge still on", events: [autoMerge("unqueued", {})], want: ["It left the merge queue: it is no longer Ready. Its auto-merge is still on."] },
    { name: "the queue ejecting the branch", events: [autoMerge("off", { reason: "ejected", message: "job lint failed on the candidate" })],
      want: ["It left the merge queue without merging, and its auto-merge is off (ejected): job lint failed on the candidate."] },
    { name: "a holder who may no longer merge", events: [autoMerge("off", { reason: "holder_cannot_merge" })],
      want: ["It left the merge queue without merging, and its auto-merge is off (holder cannot merge)."] },
    { name: "an auto-merge someone turned on, queued or turned off", events: [autoMerge("on", {}), autoMerge("queued", {}), autoMerge("off", { reason: "disabled" })], want: [] },
    { name: "a delivery of main that carries the branch's merge", events: [delivery({ branches: [{ name: "other" }, { name: branch }] })],
      want: ["Delivery #3 of abc1234 to production, which carries this branch’s merge, succeeded."] },
    { name: "a delivery of the branch's own environment", events: [delivery({ environment: { branch } }, "preview")], want: ["Delivery #3 of abc1234 to preview succeeded."] },
    { name: "a delivery that failed", events: [delivery({ state: "failed", branches: [{ name: branch }] })], want: ["Delivery #3 to production, which carries this branch’s merge, failed."] },
    { name: "a dry run and a teardown that failed, named as what they were", events: [delivery({ state: "failed", dryRun: true, number: 4 }), delivery({ state: "failed", kind: "teardown", number: 5 })],
      want: ["Dry delivery #4 to production failed.", "Teardown #5 to production failed."] },
    { name: "a dry run and a teardown that succeeded, and a delivery that was cancelled",
      events: [delivery({ dryRun: true }), delivery({ kind: "teardown" }), delivery({ state: "cancelled" })], want: [] },
    { name: "a run Cobranch can't start", events: [event("run.stalled", { action: "stalled", run: { number: 7, job: { name: "lint" }, reason: "no node fits its pod" } })],
      want: ["Run #7 (lint) can’t start yet: no node fits its pod."] },
    { name: "a delivery and a task Cobranch can't start", events: [event("delivery.stalled", { action: "stalled", delivery: { number: 3 } }), event("task.stalled", { action: "stalled", actor: { name: "Reviewer", kind: "agent" }, task: { number: 9, reason: "its image can't be pulled" } })],
      want: ["Delivery #3 can’t start yet: Cobranch couldn’t start it.", "Task #9 of Reviewer can’t start yet: its image can't be pulled."] },
    { name: "a stalled run that started after all", events: [event("run.stalled", { action: "resumed", run: { number: 7 } })], want: [] },
    { name: "a push and the branch turning Ready, which a wait must name", events: [push([{ name: "refs/heads/" + branch, new: "def5678" }]), event("branch.status_changed", { branch: { name: branch, status: "ready" } })], want: [] },
    { name: "a push, named", on: "push merged", events: [push([{ name: "refs/heads/other", new: "1111111" }, { name: "refs/heads/" + branch, new: "def5678abc" }])], want: ["Olivia pushed def5678."] },
    { name: "the branch deleted, named", on: "push merged", events: [push([{ name: "refs/heads/" + branch, new: "0000000000000000000000000000000000000000" }])], want: ["Olivia deleted the branch."] },
    { name: "the branch turning Ready, named, and turning Blocked", on: "ready merged",
      events: [event("branch.status_changed", { branch: { name: branch, status: "blocked" } }), event("branch.status_changed", { branch: { name: branch, status: "ready" } })], want: ["It is Ready to merge."] },
    { name: "a failed run and a review, with only the review named", on: "review merged", events: [run("failed"), review("r-1", "approved")], want: ["Reviewer submitted review r-1 of abc1234: approved."] },
    { name: "one's own message and review, skipped by ID", skip: "m-1,r-1", events: [message("m-1"), review("r-1", "approved"), message("m-3")], want: ["Olivia posted message m-3 in thread t-1."] },
    { name: "one's own commit, skipped by the start of its SHA", on: "push merged", skip: "def5678", events: [push([{ name: "refs/heads/" + branch, new: "def5678abc" }])], want: [] },
    { name: "several events, oldest first", events: [review("r-1", "approved"), run("failed"), merged], want: ["Reviewer submitted review r-1 of abc1234: approved.", "Run #7 (lint) failed at abc1234.", mergedLine] },
  ];
  for (const c of cases) {
    const args = ["acme/website", branch, "--from", "41.00000000-0000-0000-0000-000000000000.17"];
    if (c.on) args.push("--on", c.on);
    if (c.skip) args.push("--skip", c.skip);
    // A page that ends no wait is followed by the merge, which ends every wait here.
    const { code, lines, err } = await wait(args, [c.events, [merged]]);
    const want = c.want.length ? [...c.want, "Wait again with --from 1"] : [mergedLine, "Wait again with --from 2"];
    assert.deepEqual({ code, lines, err }, { code: 0, lines: want, err: "" }, c.name);
  }
});

test("a wait asks for its branch's events of the kinds it names, from a time or a cursor, and reads on from each answer's cursor", async () => {
  const defaults = ["run.ended", "review.submitted", "message.posted", "branch.merged", "auto_merge.changed", "delivery.ended", "run.stalled", "delivery.stalled", "task.stalled"];
  const cases = [
    { name: "from a time", args: ["--from", "2026-12-24T14:00:00Z"], start: { since: "2026-12-24T14:00:00Z", cursor: null }, kinds: defaults },
    { name: "from a cursor", args: ["--from", "349053.00000000-0000-0000-0000-000000000000.17"], start: { since: null, cursor: "349053.00000000-0000-0000-0000-000000000000.17" }, kinds: defaults },
    { name: "from now", args: [], start: { since: null, cursor: null }, kinds: defaults },
    { name: "of two names", args: ["--on", "failed push"], start: { since: null, cursor: null }, kinds: ["run.ended", "push"] },
  ];
  for (const c of cases) {
    const { reads } = await wait(["acme/website", "feature/login", ...c.args], [[], []], { onRead: (number, child) => number === 2 && child.kill("SIGTERM") });
    const [first, second] = reads.map((read) => read.query);
    assert.equal(reads[0].path, "/v1/orgs/acme/repos/website/webhook-events", c.name);
    assert.equal(reads[0].authorization, "Bearer test-token", c.name);
    assert.deepEqual({ branch: first.get("branch"), limit: first.get("limit"), waitSeconds: first.get("waitSeconds"), kinds: first.getAll("kind"), since: first.get("since"), cursor: first.get("cursor") },
      { branch: "feature/login", limit: "100", waitSeconds: "15", kinds: c.kinds, ...c.start }, c.name);
    assert.deepEqual({ since: second.get("since"), cursor: second.get("cursor"), kinds: second.getAll("kind") }, { since: null, cursor: "1", kinds: c.kinds }, c.name);
  }
});

test("a wait without a token sends none, for an environment that adds its own", async () => {
  const { reads } = await wait(["acme/website", branch], [[merged]], { token: "" });
  assert.equal(reads[0].authorization, undefined);
});

test("a wait that ends without an event says why, and where to wait from", async () => {
  const problem = (status, detail) => ({ status, type: "application/problem+json", body: { title: "Refused", detail } });
  const from = ["--from", "41.00000000-0000-0000-0000-000000000000.17"];
  const cases = [
    { name: "events cut short", pages: [{ status: 200, body: { events: [], cursor: "9", truncated: true } }], code: 3, out: /^Events were cut short/, last: "Wait again with --from 9" },
    { name: "a dead token", pages: [problem(401, "The token is unknown.")], code: 1, err: /Cobranch answered 401: The token is unknown\.\nThe token is unknown, expired or revoked/, last: "Wait again with --from 41.00000000-0000-0000-0000-000000000000.17" },
    { name: "a token without a permission", pages: [problem(403, "It takes issues.read.")], code: 1, err: /Cobranch answered 403: It takes issues\.read\.\nThe token lacks a permission/, last: "Wait again with --from 41.00000000-0000-0000-0000-000000000000.17" },
    { name: "no token, or a repository it can't read", pages: [problem(404, "There is no such repository.")], code: 1, err: /Cobranch answered 404: There is no such repository\.\nNo token reached Cobranch, or it may not read acme\/website/, last: "Wait again with --from 41.00000000-0000-0000-0000-000000000000.17" },
    { name: "an installation too old for what the wait asks", pages: [problem(400, "kind task.stalled is none of the kinds.")], code: 1, err: /Cobranch answered 400: kind task\.stalled is none of the kinds\.\nThe installation refused/, last: "Wait again with --from 41.00000000-0000-0000-0000-000000000000.17" },
    { name: "a refusal before any place is known", args: [], pages: [problem(401, "The token is unknown.")], code: 1, err: /Cobranch answered 401/, last: "Wait again without --from" },
    { name: "the tool's timeout, during a read", pages: [[]], stopAt: 1, code: 4, out: /^Stopped before any event it waits for\.$/, last: "Wait again with --from 1" },
    { name: "an answer that isn't Cobranch's, then the tool's timeout during the pause", pages: [{ status: 200, type: "text/html", body: "<html>a proxy's page</html>" }], stopAt: 0, code: 4, out: /^Stopped before/, last: "Wait again with --from 41.00000000-0000-0000-0000-000000000000.17" },
  ];
  for (const c of cases) {
    // A stop comes a moment after the read it follows, once the script waits again: on a held read, or in its pause.
    const onRead = (number, child) => number === c.stopAt && setTimeout(() => child.kill("SIGTERM"), 300);
    const { code, lines, err } = await wait(["acme/website", branch, ...(c.args || from)], c.pages, { onRead });
    assert.equal(code, c.code, c.name);
    assert.equal(lines.at(-1), c.last, c.name);
    if (c.out) assert.match(lines[0], c.out, c.name);
    if (c.err) assert.match(err, c.err, c.name);
  }
});

test("a wait refuses what it can't read: a name it doesn't know, a place that is neither a time nor a cursor, no branch or one Cobranch can't hold", async () => {
  for (const args of [["acme/website", branch, "--on", "failed pushed"], ["acme/website", branch, "--from", "yesterday"], ["acme/website", branch, "--from", "2026-12-24"], ["acme/website", branch, "--from", "2026-12-24T14:00Z"], ["acme/website", branch, "--from", "2026-12-24T14:00:00+0200"], ["acme/website", branch, "--from", "350431.00000000-0000"], ["acme/website"], ["website", branch], ["acme/website", ""], ["acme/website", "a\tb"], ["acme/website", "b".repeat(256)]]) {
    const { code, lines, reads } = await wait(args, []);
    assert.deepEqual({ code, lines, reads: reads.length }, { code: 2, lines: [], reads: 0 }, args.join(" "));
  }
});

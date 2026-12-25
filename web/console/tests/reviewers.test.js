// Tests of lib/reviewerdata.js, which says what the Console makes of review agents' data: how a reviewer's patterns
// and the repositories it takes read, the body its form sends, how a required reviewer's check and a person's or an
// agent's review of a branch's head stand, and which change requests are only advice. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which lib/format.js imports, looks the page's root up as it loads.
globalThis.document = { getElementById: () => null };
const { adviceFrom, andList, instructionsLine, latestReviews, lines, openTask, patternLists, patternText, pendingWhy, requiredReviewers, reviewerBody,
  reviewerStanding, reviewerState, reviewerStates, reviewersOf, reviewingShort, reviewsWhat, reviewsWords, takesEverything, takesWords } = await import("../public/assets/lib/reviewerdata.js");

const security = { id: "a-security", displayName: "Security", username: "security" };
const migrations = { id: "a-migrations", displayName: "Migrations", username: "migrations" };
const noa = { id: "p-noa", displayName: "Noa", username: "noa" };
const sha = "9f3c2e1";
// text is what parts read as: a detail or a sentence with the head as text.
const text = (parts) => [parts].flat(Infinity).join("");

test("andList joins names as a sentence lists them", () => {
  const cases = [
    { name: "none", names: [], want: "" },
    { name: "one", names: ["A"], want: "A" },
    { name: "two", names: ["A", "B"], want: "A and B" },
    { name: "three", names: ["A", "B", "C"], want: "A, B and C" },
  ];
  for (const c of cases) assert.equal(andList(c.names), c.want, c.name);
});

test("patternLists are the lists that narrow a reviewer's pushes, each with its label", () => {
  const cases = [
    { name: "every push", r: { repositories: [], branches: [], paths: [] }, want: [] },
    { name: "every push, as the API keeps it", r: { repositories: ["**"], branches: ["**"], paths: ["**"] }, want: [] },
    { name: "a repository's own reviewer", r: { branches: ["main"], paths: ["db/**"] }, want: [["Branches", ["main"]], ["Paths", ["db/**"]]] },
    { name: "all three", r: { repositories: ["api", "!legacy"], branches: ["!wip/**"], paths: ["db/**"] },
      want: [["Repositories", ["api", "!legacy"]], ["Branches", ["!wip/**"]], ["Paths", ["db/**"]]] },
  ];
  for (const c of cases) assert.deepEqual(patternLists(c.r), c.want, c.name);
});

test("takesWords counts the repositories a reviewer takes today and names the first few", () => {
  const cases = [
    { name: "none", r: { repositories: ["api"], takes: [] }, want: ["No repository", ""] },
    { name: "one, named", r: { repositories: ["api"], takes: ["api"] }, want: ["1 repository", "api"] },
    { name: "the only one, unnamed", r: { repositories: [], takes: ["api"] }, want: ["1 repository", "api"] },
    { name: "all, unnamed", r: { repositories: [], takes: ["api", "web"] }, want: ["All 2 repositories", "api, web"] },
    { name: "all, as the API keeps it", r: { repositories: ["**"], takes: ["api", "web"] }, want: ["All 2 repositories", "api, web"] },
    { name: "some, named", r: { repositories: ["*", "!legacy"], takes: ["api", "web", "db"] }, want: ["3 repositories", "api, web, db"] },
    { name: "more than four", r: { repositories: [], takes: ["a", "b", "c", "d", "e", "f"] }, want: ["All 6 repositories", "a, b, c, d, +2"] },
  ];
  for (const c of cases) assert.deepEqual(takesWords(c.r), c.want, c.name);
});

test("instructionsLine is the first line of a reviewer's instructions", () => {
  const cases = [
    { name: "none", r: { instructions: "" }, want: "No instructions beyond the agent’s own" },
    { name: "missing", r: {}, want: "No instructions beyond the agent’s own" },
    { name: "blank lines first", r: { instructions: "\n  \n  Check migrations.\nThen the rest." }, want: "Check migrations." },
  ];
  for (const c of cases) assert.equal(instructionsLine(c.r), c.want, c.name);
});

test("lines reads a textarea as one pattern a line", () => {
  const cases = [
    { name: "empty", text: "", want: [] },
    { name: "trimmed, blank lines left out", text: " api \n\n!legacy\n  ", want: ["api", "!legacy"] },
  ];
  for (const c of cases) assert.deepEqual(lines(c.text), c.want, c.name);
});

test("takesEverything tells a list that takes every name", () => {
  const cases = [
    { name: "missing", patterns: undefined, want: true },
    { name: "empty", patterns: [], want: true },
    { name: "** alone", patterns: ["**"], want: true },
    { name: "** and an exclusion", patterns: ["**", "!legacy"], want: false },
    { name: "a name", patterns: ["api"], want: false },
  ];
  for (const c of cases) assert.equal(takesEverything(c.patterns), c.want, c.name);
});

test("patternText shows a list one pattern a line, empty where it takes everything", () => {
  const cases = [
    { name: "missing", patterns: undefined, want: "" },
    { name: "** alone", patterns: ["**"], want: "" },
    { name: "patterns", patterns: ["api", "!legacy"], want: "api\n!legacy" },
  ];
  for (const c of cases) assert.equal(patternText(c.patterns), c.want, c.name);
});

test("reviewerBody is what the form sends", () => {
  const form = { agent: "security", required: true, repositories: "api\n!legacy", branches: "", paths: "db/**\n", instructions: "  Check it.  ",
    include: "docs/review.md" };
  const cases = [
    { name: "add, most diff lines left to the API", f: { ...form, maxDiffLines: "  " }, change: false,
      want: { agent: "security", required: true, repositories: ["api", "!legacy"], paths: ["db/**"], instructions: "Check it.", include: ["docs/review.md"] } },
    { name: "add, most diff lines set", f: { ...form, required: false, maxDiffLines: "800" }, change: false,
      want: { agent: "security", required: false, repositories: ["api", "!legacy"], paths: ["db/**"], instructions: "Check it.", include: ["docs/review.md"],
        maxDiffLines: 800 } },
    { name: "change, emptied lists sent as null", f: { ...form, include: " ", maxDiffLines: "800" }, change: true,
      want: { agent: "security", required: true, repositories: ["api", "!legacy"], branches: null, paths: ["db/**"], instructions: "Check it.", include: null,
        maxDiffLines: 800 } },
  ];
  for (const c of cases) assert.deepEqual(reviewerBody(c.f, c.change), c.want, c.name);
});

test("reviewerStates say how a required reviewer's check stands", () => {
  const cases = [
    { state: "waiting", detail: "Waiting for a member to start it", short: "Security waiting to start", pending: true,
      why: "Security, a required reviewer, waits for a member to start its review of 9f3c2e1." },
    { state: "queued", detail: "Queued", short: "Security queued", pending: true, why: "Security, a required reviewer, is queued to review 9f3c2e1." },
    { state: "running", detail: "Reviewing 9f3c2e1", short: "Security reviewing", pending: true, why: "Security, a required reviewer, is reviewing 9f3c2e1." },
    { state: "approved", detail: "Approved 9f3c2e1", short: "Security approved", why: "Security approved 9f3c2e1." },
    { state: "changes_requested", detail: "Changes requested on 9f3c2e1", short: "Security requested changes",
      why: "Security, a required reviewer, requested changes on 9f3c2e1." },
    { state: "not_approved", detail: "Reviewed 9f3c2e1 without approving it", short: "Security didn’t approve",
      why: "Security, a required reviewer, reviewed 9f3c2e1 without approving it." },
    { state: "unreviewed", detail: "Hasn’t reviewed 9f3c2e1", short: "Security hasn’t reviewed it",
      why: "Security, a required reviewer, hasn’t reviewed 9f3c2e1: ask them for a review." },
    { state: "failed", reason: "the agent has no model", detail: "Failed: the agent has no model", short: "Security’s review failed",
      why: "Security’s review of 9f3c2e1 failed: the agent has no model." },
    { state: "failed", detail: "Failed", short: "Security’s review failed", why: "Security’s review of 9f3c2e1 failed." },
    { state: "cancelled", reason: "the head moved.", detail: "Cancelled: the head moved.", short: "Security’s review was cancelled",
      why: "Security’s review of 9f3c2e1 was cancelled: the head moved." },
    { state: "not_reviewing", detail: "Doesn’t review this branch", short: "Security doesn’t review this branch",
      why: "This repository requires Security’s approval, and none of Security’s reviewers takes this branch’s push." },
    { state: "missing", detail: "No one has this username", short: "no one has the username Security",
      why: "This repository requires the approval of Security, and no one has that username." },
    { state: "cannot_approve", reason: "lacks reviews.submit on this repository", detail: "Can’t approve it: lacks reviews.submit on this repository",
      short: "Security can’t approve it", why: "Security, a required reviewer, can’t approve 9f3c2e1: lacks reviews.submit on this repository." },
  ];
  for (const c of cases) {
    const s = reviewerStates[c.state];
    const name = c.state + (c.reason ? " with a reason" : "");
    assert.equal(text(s.detail(sha, c.reason)), c.detail, name);
    assert.equal(s.short("Security"), c.short, name);
    assert.equal(text(s.why("Security", sha, c.reason)), c.why, name);
    assert.equal(!!s.pending, !!c.pending, name);
  }
});

test("reviewerState stands a state this Console doesn't know as not reviewed", () => {
  assert.equal(reviewerState("something_new"), reviewerStates.unreviewed);
  assert.equal(reviewerState("approved"), reviewerStates.approved);
});

test("openTask and reviewingShort name the review a check waits for", () => {
  const b = { reviewTasks: [{ agent: migrations, taskNumber: 16, state: "queued" }, { agent: security, taskNumber: 14, state: "running" }] };
  const cases = [
    { name: "approvals wait for a running task", b, c: { kind: "approvals", reviewerState: "running" }, task: 14, short: "Security reviewing" },
    { name: "approvals wait for a queued task", b, c: { kind: "approvals", reviewerState: "queued" }, task: 16, short: "Migrations queued" },
    { name: "approvals wait for a task the branch doesn't carry", b: {}, c: { kind: "approvals", reviewerState: "waiting" }, task: null,
      short: "an agent waiting to start" },
    { name: "a required reviewer waits for its own review", b, c: { kind: "reviewer", name: "Release", reviewerState: "running" }, task: 14,
      short: "Release reviewing" },
  ];
  for (const c of cases) {
    const t = openTask(c.b, c.c);
    assert.equal(t ? t.taskNumber : null, c.task, c.name);
    assert.equal(reviewingShort(c.b, c.c), c.short, c.name);
  }
});

test("pendingWhy says which review keeps the approvals short", () => {
  const cases = [
    { name: "waiting", c: { reviewerState: "waiting" }, t: { agent: security }, want: "Security waits for a member to start its review of 9f3c2e1, and its approval counts toward the approvals." },
    { name: "queued", c: { reviewerState: "queued" }, t: { agent: security }, want: "Security is queued to review 9f3c2e1, and its approval counts toward the approvals." },
    { name: "running, task unknown", c: { reviewerState: "running" }, t: null, want: "An agent is reviewing 9f3c2e1, and its approval counts toward the approvals." },
  ];
  for (const c of cases) assert.equal(text(pendingWhy(c.c, c.t, sha)), c.want, c.name);
});

test("a reviewer's detail and sentence keep the head as given, so a link to its commit can stand for it", () => {
  const link = { href: "/acme/api/commit/" + sha };
  const cases = [
    { name: "a detail", parts: reviewerStates.approved.detail(link) },
    { name: "a sentence", parts: reviewerStates.unreviewed.why("Security", link) },
    { name: "a sentence with a reason", parts: reviewerStates.failed.why("Security", link, "the agent has no model") },
    { name: "an open task's sentence", parts: pendingWhy({ reviewerState: "running" }, { agent: security }, link) },
    { name: "a reviewer's standing", parts: reviewerStanding({ reviewer: noa, agent: false, task: null }, [{ reviewer: noa, state: "approved" }], link).words },
  ];
  for (const c of cases) assert.ok([c.parts].flat(Infinity).includes(link), c.name);
});

test("latestReviews keeps each reviewer's latest review in the order they first reviewed", () => {
  const reviews = [{ reviewer: security, state: "changes_requested" }, { reviewer: noa, state: "approved" }, { state: "approved" },
    { reviewer: security, state: "approved" }];
  assert.deepEqual(latestReviews(reviews), [{ reviewer: security, state: "approved" }, { reviewer: noa, state: "approved" }, { state: "approved" }]);
  assert.deepEqual(latestReviews(undefined), []);
});

test("reviewerStanding says how a person or an agent reviewing the head stands", () => {
  const reviews = [{ reviewer: security, state: "changes_requested" }, { reviewer: migrations, state: "approved" }, { reviewer: noa, state: "neutral" },
    { reviewer: migrations, state: "neutral" }];
  const other = { id: "a-other", displayName: "Other" };
  const dana = { id: "p-dana", displayName: "dana" };
  const agent = (reviewer, task) => ({ reviewer, agent: true, task });
  const barred = { kind: "reviewer", reviewerState: "cannot_approve", reason: "suspended" };
  const cases = [
    { name: "waiting", a: agent(security, { state: "waiting" }), want: { icon: "circle-pause", tone: "neutral", words: "Waiting for a member to start it", open: true, waiting: true } },
    { name: "queued", a: agent(security, { state: "queued" }), want: { icon: "clock", tone: "neutral", words: "Queued", open: true } },
    { name: "running", a: agent(security, { state: "running" }), want: { icon: "loader-circle", tone: "info", words: "Reviewing 9f3c2e1", open: true } },
    { name: "failed", a: agent(security, { state: "failed", reason: "the agent has no model" }),
      want: { icon: "circle-x", tone: "danger", words: "Failed: the agent has no model" } },
    { name: "cancelled", a: agent(security, { state: "cancelled" }), want: { icon: "circle-x", tone: "danger", words: "Cancelled" } },
    { name: "succeeded, changes requested", a: agent(security, { state: "succeeded" }),
      want: { icon: "circle-alert", tone: "warning", words: "Changes requested on 9f3c2e1" } },
    { name: "succeeded, its latest review neutral", a: agent(migrations, { state: "succeeded" }),
      want: { icon: "message-square", tone: "neutral", words: "Commented on 9f3c2e1" } },
    { name: "succeeded without a review", a: agent(other, { state: "succeeded" }),
      want: { icon: "message-square", tone: "neutral", words: "Done without a review of 9f3c2e1" } },
    { name: "no task, but a review of the head", a: agent(security, null),
      want: { icon: "circle-alert", tone: "warning", words: "Changes requested on 9f3c2e1" } },
    { name: "an agent with no task and no review", a: agent(other, null), want: { icon: "circle-x", tone: "danger", words: "Hasn’t reviewed 9f3c2e1", waiting: true } },
    { name: "a person who hasn't reviewed it waits for nobody to start anything", a: { reviewer: dana, agent: false, task: null },
      want: { icon: "circle-x", tone: "danger", words: "Hasn’t reviewed 9f3c2e1", waiting: false } },
    { name: "a person's review", a: { reviewer: noa, agent: false, task: null }, want: { icon: "message-square", tone: "neutral", words: "Commented on 9f3c2e1" } },
    { name: "someone who can't approve it, even while reviewing", a: { reviewer: security, agent: true, task: { state: "running" }, check: barred },
      want: { icon: "circle-x", tone: "danger", words: "Can’t approve it: suspended" } },
  ];
  // shown is a standing with its words as text.
  const shown = (s) => ({ ...s, words: text(s.words) });
  for (const c of cases) assert.deepEqual(shown(reviewerStanding(c.a, reviews, sha)), c.want, c.name);
  assert.deepEqual(shown(reviewerStanding(agent(migrations, { state: "succeeded" }), [{ reviewer: migrations, state: "approved" }], sha)),
    { icon: "circle-check", tone: "success", words: "Approved 9f3c2e1" }, "succeeded, approved");
});

test("reviewersOf are the people and agents reviewing the head, required ones with no task among them", () => {
  const task = (agent) => ({ agent, taskNumber: 1, state: "running" });
  const check = (p, kind, reviewerState) => ({ kind: "reviewer", name: p.username, principalID: p.id, reviewerKind: kind, reviewerState });
  const cases = [
    { name: "nothing reviews it", b: { checks: [{ kind: "approvals" }] }, want: [] },
    { name: "tasks alone", b: { reviewTasks: [task(migrations), task(security)], checks: [check(security, "agent", "running")] },
      want: [{ reviewer: migrations, agent: true, username: "migrations", task: task(migrations), check: null },
        { reviewer: security, agent: true, username: "security", task: task(security), check: check(security, "agent", "running") }] },
    { name: "a required agent with no task yet, by username", b: { reviewTasks: [task(security)], checks: [check(migrations, "agent", "unreviewed")] },
      want: [{ reviewer: { id: migrations.id, displayName: "migrations" }, agent: true, username: "migrations", task: null, check: check(migrations, "agent", "unreviewed") },
        { reviewer: security, agent: true, username: "security", task: task(security), check: null }] },
    { name: "a required person, by username", b: { checks: [check(noa, "user", "unreviewed")] },
      want: [{ reviewer: { id: noa.id, displayName: "noa" }, agent: false, username: "noa", task: null, check: check(noa, "user", "unreviewed") }] },
    { name: "a required agent that doesn't review it, or a username no one has", b: { checks: [check(security, "agent", "not_reviewing"),
      { kind: "reviewer", name: "release", reviewerState: "missing" }] }, want: [] },
  ];
  for (const c of cases) assert.deepEqual(reviewersOf(c.b), c.want, c.name);
});

test("adviceFrom are the change requests of reviewers the branch doesn't require", () => {
  const b = { checks: [{ kind: "reviewer", name: "security", principalID: security.id, reviewerKind: "agent" }, { kind: "reviewer", name: "dana",
    principalID: "p-dana", reviewerKind: "user" }, { kind: "reviewer", name: "release" }, { kind: "approvals" }] };
  assert.deepEqual([...requiredReviewers(b)], [security.id, "p-dana"]);
  const cases = [
    { name: "none", reviews: [], want: [] },
    { name: "a required reviewer's blocks, not advice", reviews: [{ reviewer: security, state: "changes_requested" }], want: [] },
    { name: "a required person's blocks too", reviews: [{ reviewer: { id: "p-dana", displayName: "Dana" }, state: "changes_requested" }], want: [] },
    { name: "an agent's and a person's", reviews: [{ reviewer: migrations, state: "changes_requested" }, { reviewer: noa, state: "changes_requested" }],
      want: [migrations, noa] },
    { name: "approved since", reviews: [{ reviewer: migrations, state: "changes_requested" }, { reviewer: migrations, state: "approved" }], want: [] },
    { name: "a reviewer since gone", reviews: [{ state: "changes_requested" }], want: [] },
  ];
  for (const c of cases) assert.deepEqual(adviceFrom(b, c.reviews), c.want, c.name);
});

test("reviewsWords says what a base requires of a merge's reviews", () => {
  const cases = [
    { name: "no block", reviews: undefined, want: "Not required" },
    { name: "an empty block", reviews: { approvals: 1 }, want: "1 approval" },
    { name: "approvals", reviews: { approvals: 2, reviewers: [] }, want: "2 approvals" },
    { name: "reviewers alone", reviews: { approvals: 0, reviewers: ["Security"] }, want: "Security approves" },
    { name: "both", reviews: { approvals: 1, reviewers: ["Security", "Migrations"] }, want: "1 approval · Security and Migrations approve" },
    { name: "nothing", reviews: { approvals: 0, reviewers: [] }, want: "Not required" },
  ];
  for (const c of cases) assert.equal(reviewsWords(c.reviews), c.want, c.name);
});

test("reviewsWhat says what an agent reviews as the organization's reviewers have it", () => {
  const every = (agent, takes) => ({ agent, takes, branches: [], paths: [] });
  const cases = [
    { name: "no reviewer", reviewers: [], want: null },
    { name: "a reviewer that takes nothing", reviewers: [every(security, [])], want: null },
    { name: "every push", reviewers: [every(security, ["cobranch", "website"]), every(migrations, ["api"])], want: "Reviews every push in cobranch and website" },
    { name: "every push, as the API keeps it", reviewers: [{ agent: security, takes: ["api"], branches: ["**"], paths: ["**"] }], want: "Reviews every push in api" },
    { name: "some pushes", reviewers: [{ agent: security, takes: ["api"], branches: ["main"], paths: [] }], want: "Reviews pushes in api" },
    { name: "two reviewers, one narrowed", reviewers: [every(security, ["api"]), { agent: security, takes: ["web"], branches: [], paths: ["db/**"] }],
      want: "Reviews pushes in api and web" },
    { name: "more than three repositories", reviewers: [every(security, ["a", "b", "c", "d", "e"])], want: "Reviews every push in a, b, c and 2 more" },
  ];
  for (const c of cases) assert.equal(reviewsWhat(c.reviewers, security.id), c.want, c.name);
});

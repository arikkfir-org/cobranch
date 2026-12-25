// Tests of the Claude Code mod's hooks/summary.js, which says what the mod makes of a clone's Git remotes and of
// Cobranch's answers: the repository a remote names, the band's words on a branch, its threads, and the Console's
// pages. Run with `node --test claude/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

import {
  answerOf,
  cloneOf,
  deliveryPart,
  issueStatusText,
  latestRuns,
  openThreads,
  pageURLs,
  repositoryOf,
  reviewPart,
  runsPart,
  subjectText,
  withETag,
} from "../plugin/hooks/summary.js";

const installation = { gitURL: "https://git.cobranch.example.com", gitSSHURL: "ssh://git@git.cobranch.example.com", consoleURL: "https://cobranch.example.com" };
const website = { org: "acme", repo: "website" };

test("repositoryOf names a repository on the installation over HTTPS or SSH, and nothing elsewhere", () => {
  const withPort = { ...installation, gitSSHURL: "ssh://git@git.cobranch.example.com:2222" };
  const cases = [
    { name: "HTTPS", remote: "https://git.cobranch.example.com/acme/website.git", want: website },
    { name: "HTTPS without .git", remote: "https://git.cobranch.example.com/acme/website", want: website },
    { name: "HTTPS with a username", remote: "https://alice@git.cobranch.example.com/acme/website.git", want: website },
    { name: "HTTPS in capitals", remote: "https://GIT.cobranch.example.com/acme/website.git", want: website },
    { name: "SSH URL", remote: "ssh://git@git.cobranch.example.com/acme/website.git", want: website },
    { name: "scp form", remote: "git@git.cobranch.example.com:acme/website.git", want: website },
    { name: "another host", remote: "https://github.com/acme/website.git", want: null },
    { name: "another host over SSH", remote: "git@github.com:acme/website.git", want: null },
    { name: "too deep a path", remote: "https://git.cobranch.example.com/acme/website/more.git", want: null },
    { name: "too short a path", remote: "https://git.cobranch.example.com/website.git", want: null },
    { name: "a local path", remote: "/srv/git/website.git", want: null },
    { name: "SSH where the installation serves none", installation: { ...installation, gitSSHURL: undefined }, remote: "ssh://git@git.cobranch.example.com/acme/website.git", want: null },
    { name: "scp form where SSH takes a port", installation: withPort, remote: "git@git.cobranch.example.com:acme/website.git", want: null },
    { name: "SSH URL on the installation's port", installation: withPort, remote: "ssh://git@git.cobranch.example.com:2222/acme/website.git", want: website },
    { name: "SSH URL on another port", installation: withPort, remote: "ssh://git@git.cobranch.example.com/acme/website.git", want: null },
    { name: "SSH URL naming port 22", remote: "ssh://git@git.cobranch.example.com:22/acme/website.git", want: website },
    { name: "scp form where SSH names port 22", installation: { ...installation, gitSSHURL: "ssh://git@git.cobranch.example.com:22" }, remote: "git@git.cobranch.example.com:acme/website.git", want: website },
    { name: "SSH URL without a port where SSH names port 22", installation: { ...installation, gitSSHURL: "ssh://git@git.cobranch.example.com:22" }, remote: "ssh://git@git.cobranch.example.com/acme/website.git", want: website },
    { name: "HTTPS under a path", installation: { ...installation, gitURL: "https://cobranch.example.com/git/" }, remote: "https://cobranch.example.com/git/acme/website.git", want: website },
    { name: "HTTPS beside that path", installation: { ...installation, gitURL: "https://cobranch.example.com/git/" }, remote: "https://cobranch.example.com/acme/website.git", want: null },
    { name: "no Git server", installation: {}, remote: "https://git.cobranch.example.com/acme/website.git", want: null },
  ];
  for (const c of cases) {
    assert.deepEqual(repositoryOf(c.installation || installation, c.remote), c.want, c.name);
  }
});

test("cloneOf follows the checkout's upstream on the installation, or its branch on origin", () => {
  const remotes = [
    "mirror\thttps://github.com/acme/website.git (fetch)",
    "mirror\thttps://github.com/acme/website.git (push)",
    "origin\thttps://git.cobranch.example.com/acme/website.git (fetch)",
    "origin\thttps://git.cobranch.example.com/acme/website.git (push)",
  ].join("\n");
  const cases = [
    { name: "upstream on the installation", head: "local", upstream: "origin\trefs/heads/feature/footer", want: { ...website, branch: "feature/footer" } },
    { name: "no upstream", head: "fix-footer", upstream: "", want: { ...website, branch: "fix-footer" } },
    { name: "upstream elsewhere", head: "fix-footer", upstream: "mirror\trefs/heads/other", want: { ...website, branch: "fix-footer" } },
    { name: "no remote on the installation", head: "fix-footer", remotes: "mirror\thttps://github.com/acme/website.git (fetch)", upstream: "", want: null },
    { name: "no installation read", installation: null, head: "fix-footer", upstream: "", want: null },
    { name: "a detached head", head: "", upstream: "", want: null },
  ];
  for (const c of cases) {
    const inst = c.installation === undefined ? installation : c.installation;
    assert.deepEqual(cloneOf(inst, c.head, c.remotes || remotes, c.upstream), c.want, c.name);
  }
});

test("answerOf is a tool's answer, that it is unchanged, or the API's problem", () => {
  const text = (body) => [{ type: "text", text: JSON.stringify(body) }];
  const cases = [
    { name: "structured", result: { content: text({ name: "main" }), isError: false, structuredContent: { name: "main", etag: '"1"' } }, want: { value: { name: "main", etag: '"1"' } } },
    { name: "text only", result: { content: text({ name: "main" }), isError: false }, want: { value: { name: "main" } } },
    { name: "unchanged", result: { content: text({ etag: '"1"', unchanged: true }), isError: false, structuredContent: { etag: '"1"', unchanged: true } }, want: { unchanged: true } },
    { name: "a problem", result: { content: text({ status: 404, title: "Not Found", detail: "no branch fix" }), isError: true }, want: { error: { status: 404, detail: "no branch fix" } } },
    { name: "a plain error", result: { content: [{ type: "text", text: "the server is down" }], isError: true }, want: { error: { status: 0, detail: "the server is down" } } },
  ];
  for (const c of cases) {
    assert.deepEqual(answerOf(c.result), c.want, c.name);
  }
  assert.deepEqual(withETag({ org: "acme" }, ""), { org: "acme" });
  assert.deepEqual(withETag({ org: "acme" }, '"2"'), { org: "acme", ifNoneMatch: '"2"' });
});

test("runsPart counts each job once, at its latest attempt, and names those that failed", () => {
  const runs = latestRuns([
    { number: 1, attempt: 1, state: "failed", definition: { name: "test" } },
    { number: 3, attempt: 2, state: "succeeded", definition: { name: "test" } },
    { number: 2, attempt: 1, state: "failed", definition: { name: "lint" } },
    { number: 4, attempt: 1, state: "running", definition: { name: "build" } },
  ]);
  assert.deepEqual(runs.map((run) => run.number), [4, 2, 3]);
  const cases = [
    { name: "a failure", runs, want: [{ text: "runs 1/3", color: "error" }, { text: " ✗ lint", color: "error" }] },
    { name: "one still running", runs: runs.filter((run) => run.state !== "failed"), want: [{ text: "runs 1/2", color: "warning" }] },
    { name: "all succeeded", runs: runs.filter((run) => run.state === "succeeded"), want: [{ text: "runs 1/1", color: "success" }] },
    { name: "one cancelled", runs: [...runs.filter((run) => run.state === "succeeded"), { number: 5, attempt: 1, state: "cancelled", definition: { name: "e2e" } }], want: [{ text: "runs 1/2", color: "subtle" }] },
    { name: "none", runs: [], want: null },
  ];
  for (const c of cases) {
    assert.deepEqual(runsPart(c.runs), c.want, c.name);
  }
});

test("reviewPart says where a branch stands as a request to merge", () => {
  const cases = [
    { name: "merged", branch: { status: "merged", checks: [] }, want: { text: "merged", color: "merged" } },
    { name: "changes requested", branch: { status: "blocked", checks: [{ kind: "reviewer", met: false, name: "ada", reviewerState: "changes_requested" }] }, want: { text: "changes requested", color: "error" } },
    { name: "approvals short", branch: { status: "blocked", checks: [{ kind: "approvals", met: false, count: 0, required: 1 }] }, want: { text: "approvals 0/1", color: "warning" } },
    { name: "a required reviewer", branch: { status: "blocked", checks: [{ kind: "reviewer", met: false, name: "ada", reviewerState: "unreviewed" }] }, want: { text: "waiting for ada", color: "warning" } },
    { name: "ready", branch: { status: "ready", checks: [{ kind: "approvals", met: true, count: 1, required: 1 }] }, want: { text: "ready to merge", color: "success" } },
    { name: "ready, in the merge queue", branch: { status: "ready", checks: [], autoMerge: { queue: { position: 2 } } }, want: { text: "in the merge queue", color: "success" } },
    { name: "ready, auto-merge not yet placed", branch: { status: "ready", checks: [], autoMerge: {} }, want: { text: "ready to merge", color: "success" } },
    { name: "empty", branch: { status: "empty", checks: [] }, want: { text: "nothing to merge", color: "subtle" } },
    { name: "blocked otherwise", branch: { status: "blocked", checks: [{ kind: "up_to_date", met: false, count: 2 }] }, want: { text: "blocked", color: "error" } },
    { name: "approved while processing", branch: { status: "processing", checks: [{ kind: "approvals", met: true, count: 1, required: 1 }] }, want: { text: "approved", color: "success" } },
    { name: "processing", branch: { status: "processing", checks: [] }, want: null },
  ];
  for (const c of cases) {
    assert.deepEqual(reviewPart(c.branch), c.want, c.name);
  }
});

test("issueStatusText says an issue's status in words", () => {
  const cases = [["in_progress", "in progress"], ["blocked", "blocked"], ["in_review", "in review"], ["a_new_one", "a_new_one"]];
  for (const [status, want] of cases) {
    assert.equal(issueStatusText(status), want);
  }
});

test("deliveryPart says whether the branch's head is delivered", () => {
  const at = (state, sha = "abc") => ({ latestDelivery: { state, sha } });
  const cases = [
    { name: "no environments", environments: [], want: null },
    { name: "delivered", environments: [at("succeeded")], want: { text: "delivered", color: "success" } },
    { name: "an earlier head", environments: [at("succeeded", "old")], want: { text: "not delivered", color: "subtle" } },
    { name: "one never delivered", environments: [at("succeeded"), {}], want: { text: "not delivered", color: "subtle" } },
    { name: "under way", environments: [at("applying"), at("succeeded")], want: { text: "delivering", color: "warning" } },
    { name: "failed", environments: [at("failed"), at("applying")], want: { text: "delivery failed", color: "error" } },
  ];
  for (const c of cases) {
    assert.deepEqual(deliveryPart(c.environments, "abc"), c.want, c.name);
  }
});

test("openThreads follows a branch's threads through their updates", () => {
  const read = openThreads(new Map(), [
    { thread: { id: "t1", startedBy: { displayName: "Ada" }, messages: [{ id: "m1", body: "## Keep the footer?\nmore" }, { id: "m2", body: "Yes." }] } },
    { thread: { id: "t2", resolvedAt: "2026-12-16T10:00:00Z", messages: [{ id: "m3", body: "done" }] } },
  ]);
  assert.deepEqual(read.get("t1"), { open: true, text: "Keep the footer?", by: "Ada", first: "m1" });
  assert.equal(read.get("t2").open, false);
  const updated = openThreads(read, [
    { kind: "thread.resolved", thread: { id: "t1", resolvedAt: "2026-12-16T11:00:00Z" } },
    { kind: "thread.started", thread: { id: "t3", startedBy: { displayName: "Bob" } }, message: { id: "m4", body: "Why blue?" } },
    { kind: "message.posted", thread: { id: "t3" }, message: { id: "m5", body: "Because." } },
    { kind: "message.edited", thread: { id: "t1", resolvedAt: "2026-12-16T11:00:00Z" }, message: { id: "m2", body: "No." } },
  ]);
  assert.deepEqual(updated.get("t1"), { open: false, text: "Keep the footer?", by: "Ada", first: "m1" }, "a later message's edit keeps the text");
  assert.deepEqual(updated.get("t3"), { open: true, text: "Why blue?", by: "Bob", first: "m4" });
  assert.equal(read.get("t1").open, true, "the threads it was given stay as they were");
  const changed = openThreads(updated, [
    { kind: "message.edited", thread: { id: "t3" }, message: { id: "m4", body: "Why green?" } },
    { kind: "message.deleted", thread: { id: "t1", resolvedAt: "2026-12-16T11:00:00Z" }, message: { id: "m1", body: "", deletedAt: "2026-12-16T12:00:00Z" } },
  ]);
  assert.equal(changed.get("t3").text, "Why green?", "the first message's edit changes the text");
  assert.equal(changed.get("t1").text, "", "the first message's deletion empties it");
});

test("pageURLs link the Console's pages, or nothing without its address", () => {
  const urls = pageURLs("https://cobranch.example.com/", "acme", "website");
  const cases = [
    { name: "a branch whose name holds a slash", got: urls.branch("feature/a b"), want: "https://cobranch.example.com/acme/website/branches/feature/a%20b" },
    { name: "a run", got: urls.run(42), want: "https://cobranch.example.com/acme/website/runs/42" },
    { name: "an environment", got: urls.environment("e1"), want: "https://cobranch.example.com/acme/website/environments/e1" },
    { name: "an issue", got: urls.issue("ACME-7"), want: "https://cobranch.example.com/acme/issues/ACME-7" },
    { name: "no Console", got: pageURLs(undefined, "acme", "website").branch("main"), want: null },
  ];
  for (const c of cases) {
    assert.equal(c.got, c.want, c.name);
  }
});

test("subjectText shows a subject line's words without its Markdown's marks", () => {
  const cases = [
    { name: "plain words", title: "Fix the footer", want: "Fix the footer" },
    { name: "code", title: "Show pushes to `main`", want: "Show pushes to main" },
    { name: "code keeps its marks inside", title: "Rename `**x**`", want: "Rename **x**" },
    { name: "bold and italic", title: "Write the **onboarding** _guide_", want: "Write the onboarding guide" },
    { name: "nested", title: "A **big _and_ bold** ~~small~~ change", want: "A big and bold small change" },
    { name: "a link as its text", title: "Read [the design](https://example.com)", want: "Read the design" },
    { name: "an escape", title: "Count \\*stars\\*", want: "Count *stars*" },
    { name: "a lone mark", title: "2 * 3 and snake_case", want: "2 * 3 and snake_case" },
  ];
  for (const { name, title, want } of cases) assert.equal(subjectText(title), want, name);
});

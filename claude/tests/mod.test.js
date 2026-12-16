// Tests of the Claude Code mod's hooks module, hooks/cobranch.js: what the band and the /cobranch pane draw, and what
// the mod reads to draw them. A small stand-in for Claude Code fires the mod's hooks and answers its calls on `$`, so
// the module runs in Node as it would in a session. Run with `node --test claude/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// load is a fresh copy of the hooks module, so each test starts from nothing read.
let loads = 0;
async function load() {
  loads++;
  return import("../plugin/hooks/cobranch.js?" + loads);
}

// answers are what the installation answers each read tool, its etag among its properties; a call with the etag it
// last answered is unchanged.
function answers() {
  return {
    get_installation: { publicAccess: "forbidden", consoleURL: "https://cobranch.example.com", gitURL: "https://git.cobranch.example.com" },
    get_branch: {
      id: "b-1", name: "fix-footer", head: "abc", status: "blocked", etag: '"b1"',
      checks: [{ kind: "reviewer", met: false, name: "ada", reviewerState: "changes_requested" }],
    },
    list_runs: {
      etag: '"r1"',
      runs: [
        { number: 2, attempt: 1, state: "failed", sha: "abc", definition: { name: "lint" } },
        { number: 1, attempt: 1, state: "succeeded", sha: "abc", definition: { name: "build" } },
      ],
    },
    list_branch_threads: {
      updatesCursor: "c1",
      threads: [
        { id: "t1", startedBy: { displayName: "Ada" }, messages: [{ body: "Keep the footer?" }] },
        { id: "t2", startedBy: { displayName: "Bob" }, messages: [{ body: "Why blue?" }] },
        { id: "t3", resolvedAt: "2026-12-16T10:00:00Z", messages: [{ body: "Done." }] },
      ],
    },
    list_branch_chat_updates: { updatesCursor: "c1", updates: [] },
    list_environments: { etag: '"e1"', environments: [{ id: "env-1", target: { displayName: "preview" }, latestDelivery: { number: 3, state: "succeeded", sha: "old" } }] },
    whoami: { id: "u-1", username: "alice", etag: '"m1"' },
    list_organizations: { organizations: [{ slug: "acme" }], etag: '"o1"' },
    list_branches_needing_attention: { etag: '"a1"', branches: [{ repository: "website", branch: { name: "fix-footer" }, need: "review" }] },
    list_issues: { etag: '"i1"', issues: [{ identifier: "ACME-7", title: "Fix the footer", state: "todo" }] },
  };
}

// session is a stand-in for Claude Code around the mod: it registers the mod's hooks, answers its calls on `$` from
// replies, Git from git, and its connection from connect, and records what the mod asked.
async function session({ replies = answers(), git = clone, connect = connected, panes = [], refuse = "" } = {}) {
  const { register } = await load();
  const hooks = [];
  const on = (event, matcher, hook) => {
    hooks.push(typeof matcher === "function" ? { event, matcher: {}, hook: matcher } : { event, matcher, hook });
    return { catch: () => undefined };
  };
  register(on, {});
  const s = { calls: [], gits: [], opened: [], registered: [], timers: [], shownPanes: panes };
  const element = (type) => (props) => ({ type, props });
  const elements = { Box: element("Box"), Text: element("Text"), Button: element("Button"), Link: element("Link") };
  const $ = {
    command: {
      register: async (command) => {
        if (refuse) throw new Error(refuse);
        s.registered.push(command);
      },
    },
    clock: { every: (ms, fn) => { s.timers.push({ ms, fn }); return { cancel: () => undefined }; } },
    mcp: {
      connect: async (name) => connect(name),
      call: async (server, tool, args) => {
        s.calls.push({ server, tool, args });
        return reply(replies, tool, args);
      },
    },
    process: { run: async (argv, init) => { s.gits.push({ argv, init }); return git(argv); } },
    session: { cwd: async () => "/work" },
    ui: {
      open: async (pane) => { s.opened.push(pane); return { isPlaced: true }; },
      panes: async () => s.shownPanes,
      invalidate: () => undefined,
      resolve: () => elements,
    },
  };
  const fire = async (event, matcher, e) => {
    const passed = { passed: true };
    for (const h of hooks) {
      if (h.event === event && Object.entries(h.matcher).every(([k, v]) => matcher[k] === v)) {
        return h.hook($, e, async () => passed);
      }
    }
    return passed;
  };
  s.start = async (surface = "terminal") => {
    await fire("session.start", {}, { cwd: "/work", surface, isInteractive: surface !== null });
    await settle();
  };
  s.tick = async () => {
    for (const timer of s.timers) await timer.fn();
    await settle();
  };
  s.command = async () => {
    const out = await fire("command.run", { command: "cobranch" }, { command: "cobranch", args: "" });
    await settle();
    return out;
  };
  s.band = (props = {}) => fire("ui.render", { component: "AbovePrompt" }, { component: "AbovePrompt", surface: "terminal", props: { hasSurvey: false, isCollapsed: false, isWorking: false, maxRows: 10, bodyColumns: 100, ...props } });
  s.pane = (placement = "inline") => fire("ui.render", { component: "Pane" }, { component: "Pane", requestId: "cobranch", surface: "desktop", props: { title: "Cobranch", isFocused: true, bodyColumns: 80, placement } });
  return s;
}

// reply is a tool's result as an MCP server answers it: the answer as text and as structured content, unchanged
// while ifNoneMatch names its etag, or a problem as the tool's error. A reply that is a function answers by the call's
// arguments, as a list answers each of its pages.
function reply(replies, tool, args) {
  const body = typeof replies[tool] === "function" ? replies[tool](args) : replies[tool];
  if (body === undefined) throw new Error("no reply for " + tool);
  if (body.status >= 400) return { content: [{ type: "text", text: JSON.stringify(body) }], isError: true };
  const answer = args.ifNoneMatch && args.ifNoneMatch === body.etag ? { etag: body.etag, unchanged: true } : body;
  return { content: [{ type: "text", text: JSON.stringify(answer) }], isError: false, structuredContent: answer };
}

// clone answers Git as a clone of acme/website on the installation, on branch fix-footer.
function clone(argv) {
  const out = (stdout) => ({ exitCode: 0, stdout, stderr: "" });
  switch (argv[1]) {
    case "symbolic-ref": return out("fix-footer\n");
    case "remote": return out("origin\thttps://git.cobranch.example.com/acme/website.git (fetch)\norigin\thttps://git.cobranch.example.com/acme/website.git (push)\n");
    case "for-each-ref": return out("origin\trefs/heads/fix-footer\n");
    default: return { exitCode: 1, stdout: "", stderr: "unexpected" };
  }
}

// connected answers the plugin's server as connected.
function connected(name) {
  return name === "cobranch" ? { isConnected: true, server: "plugin:cobranch:cobranch" } : { isConnected: false, reason: "unlisted", message: "no " + name };
}

// settle lets the reads the mod started run to their end.
async function settle() {
  for (let i = 0; i < 20; i++) await new Promise((resolve) => setImmediate(resolve));
}

// textOf is what a drawn tree says, its links by their labels.
function textOf(node) {
  if (node === null || node === undefined) return "";
  if (typeof node === "string") return node;
  if (Array.isArray(node)) return node.map(textOf).join("");
  if (node.type === "Link") return node.props.label;
  if (node.type === "Box") return node.props.children.map((child) => textOf(child) + (node.props.flexDirection === "column" ? "\n" : "")).join("");
  if (node.type === "Button") return node.props.label;
  return textOf(node.props.children);
}

// find is the first element of a drawn tree that matches.
function find(node, match) {
  if (!node || typeof node !== "object") return undefined;
  if (Array.isArray(node)) {
    for (const child of node) {
      const found = find(child, match);
      if (found) return found;
    }
    return undefined;
  }
  if (match(node)) return node;
  return find(node.props?.children, match);
}

test("the band shows the clone's branch: its runs, review, open threads and delivery", async () => {
  const s = await session();
  await s.start();
  const band = await s.band();
  assert.equal(textOf(band), " website · fix-footer · runs 1/2 ✗ lint · changes requested · 2 threads · not delivered");
  assert.equal(find(band, (n) => n.type === "Link").props.href, "https://cobranch.example.com/acme/website/branches/fix-footer");
  assert.deepEqual(s.registered.map((c) => c.name), ["cobranch"]);
  assert.ok(s.gits.every((g) => g.argv[0] === "git" && g.init.cwd === "/work"), "it runs git alone, in the session's directory");
  assert.ok(s.calls.every((c) => c.server === "plugin:cobranch:cobranch"));
});

test("the band draws nothing outside a clone of a repository on the installation", async () => {
  const cases = [
    { name: "not a Git clone", git: () => ({ exitCode: 128, stdout: "", stderr: "not a git repository" }) },
    { name: "a clone of another host", git: (argv) => (argv[1] === "remote" ? { exitCode: 0, stdout: "origin\thttps://github.com/acme/website.git (fetch)\n", stderr: "" } : clone(argv)) },
  ];
  for (const c of cases) {
    const s = await session({ git: c.git });
    await s.start();
    assert.deepEqual(await s.band(), { passed: true }, c.name);
    assert.ok(!s.calls.some((call) => call.tool === "get_branch"), c.name + ": it reads no branch");
  }
});

test("the band says a branch Cobranch doesn't have is not on it", async () => {
  const replies = { ...answers(), get_branch: { status: 404, title: "Not Found", detail: "no branch fix-footer" } };
  const s = await session({ replies });
  await s.start();
  assert.equal(textOf(await s.band()), " website · fix-footer · not on Cobranch");
  assert.ok(!s.calls.some((call) => call.tool === "list_runs"), "it reads no runs of a branch it doesn't have");
});

test("nothing reads in a session without a surface, as in claude -p", async () => {
  const s = await session();
  await s.start(null);
  assert.deepEqual(s.calls, []);
  assert.deepEqual(s.timers, []);
  assert.deepEqual(s.registered.map((c) => c.name), ["cobranch"], "/cobranch is still there");
});

test("the band reads once a minute, with the etags and the cursor of its last read", async () => {
  const s = await session();
  await s.start();
  assert.equal(s.timers[0].ms, 15000);
  const first = s.calls.length;
  for (let i = 0; i < 3; i++) await s.tick();
  assert.equal(s.calls.length, first, "nothing reads while the pane is closed, before a minute is up");
  await s.tick();
  const again = s.calls.slice(first);
  assert.deepEqual(again.map((c) => c.tool), ["get_branch", "list_runs", "list_branch_chat_updates", "list_environments"]);
  assert.equal(again[0].args.ifNoneMatch, '"b1"');
  assert.equal(again[1].args.ifNoneMatch, '"r1"');
  assert.equal(again[2].args.updatesCursor, "c1");
  assert.equal(again[3].args.ifNoneMatch, '"e1"');
  assert.equal(textOf(await s.band()), " website · fix-footer · runs 1/2 ✗ lint · changes requested · 2 threads · not delivered", "an unchanged answer keeps what was read");
});

test("/cobranch opens the pane, which lists the branch, what waits for you and your issues", async () => {
  const s = await session();
  await s.start();
  assert.deepEqual(await s.command(), {});
  assert.deepEqual(s.opened, [{ id: "cobranch", title: "Cobranch", focus: true, closeOnEscape: true }]);
  const issues = s.calls.find((c) => c.tool === "list_issues");
  assert.deepEqual(issues.args, { org: "acme", assignee: "u-1", limit: 100 });

  let pane = await s.pane();
  assert.match(textOf(pane), /acme\/website · fix-footer\nReview changes requested\nRuns\n✓ build #1 succeeded\n✗ lint #2 failed\nThreads\nAda: Keep the footer\?\nBob: Why blue\?\nDelivery\npreview #3 succeeded, of an earlier head\n/);
  assert.equal(find(pane, (n) => n.type === "Link" && n.props.label === "lint").props.href, "https://cobranch.example.com/acme/website/runs/2");

  find(pane, (n) => n.props?.key === "tab-attention").props.onPress();
  pane = await s.pane();
  assert.match(textOf(pane), /acme\/website · fix-footer waiting for your review/);

  find(pane, (n) => n.props?.key === "tab-issues").props.onPress();
  pane = await s.pane();
  assert.match(textOf(pane), /ACME-7 Fix the footer to do/);
  assert.equal(find(pane, (n) => n.type === "Link").props.href, "https://cobranch.example.com/acme/issues/ACME-7");
});

test("the pane reads every fifteen seconds while it is shown", async () => {
  const s = await session({ panes: [{ id: "cobranch", isShown: true }] });
  await s.start();
  await s.command();
  const before = s.calls.length;
  await s.tick();
  const read = s.calls.slice(before).map((c) => c.tool);
  assert.deepEqual(read, ["get_branch", "list_runs", "list_branch_chat_updates", "list_environments", "whoami", "list_organizations", "list_branches_needing_attention", "list_issues"]);
  assert.ok(s.calls.slice(before).every((c) => c.tool === "list_branch_chat_updates" || c.args.ifNoneMatch), "every read but the chat's carries its etag");
});

test("the pane says why Cobranch isn't connected, and the band draws nothing", async () => {
  const s = await session({ connect: (name) => ({ isConnected: false, reason: "auth", message: name + " needs you to sign in" }) });
  await s.start();
  await s.command();
  assert.match(textOf(await s.pane()), /Cobranch is not connected: cobranch needs you to sign in/);
  assert.deepEqual(await s.band(), { passed: true });
  assert.deepEqual(s.calls, []);
});

test("the mod reads through the account connector when the plugin's own server isn't connected", async () => {
  const connect = (name) => (name === "claude.ai cobranch" ? { isConnected: true, server: "claude.ai cobranch" } : { isConnected: false, reason: "auth", message: "sign in" });
  const s = await session({ connect });
  await s.start();
  assert.ok(s.calls.length > 0);
  assert.ok(s.calls.every((c) => c.server === "claude.ai cobranch"));
});

test("a pane shrunk to a widget shows the band's line", async () => {
  const s = await session();
  await s.start();
  assert.equal(textOf(await s.pane("widget")), " website · fix-footer · runs 1/2 ✗ lint · changes requested · 2 threads · not delivered");
});

test("a failed call drops the connection, which the next read makes again", async () => {
  const replies = answers();
  const connects = [];
  const s = await session({ replies, connect: (name) => { connects.push(name); return connected(name); } });
  await s.start();
  // The stand-in throws for a tool it has no reply for, as a call over a dropped connection would.
  delete replies.get_branch;
  await s.command();
  replies.get_branch = answers().get_branch;
  await s.command();
  assert.deepEqual(connects, ["cobranch", "cobranch"]);
  assert.equal(textOf(await s.band()), " website · fix-footer · runs 1/2 ✗ lint · changes requested · 2 threads · not delivered");
});

test("a /cobranch another plugin holds leaves the band reading", async () => {
  const s = await session({ refuse: '"/cobranch" refused: another plugin holds it' });
  await s.start();
  assert.deepEqual(s.registered, []);
  assert.equal(s.timers.length, 1, "the clock still runs");
  assert.equal(textOf(await s.band()), " website · fix-footer · runs 1/2 ✗ lint · changes requested · 2 threads · not delivered");
});

test("the mod reads every page of the head's runs, the branch's threads and your issues", async () => {
  const replies = answers();
  const first = answers();
  replies.list_runs = (args) => (args.cursor === "runs-2" ? { runs: [{ number: 3, attempt: 1, state: "failed", sha: "abc", definition: { name: "test" } }] } : { ...first.list_runs, nextCursor: "runs-2" });
  replies.list_branch_threads = (args) => (args.cursor === "threads-2" ? { updatesCursor: "c2", threads: [{ id: "t4", startedBy: { displayName: "Cy" }, messages: [{ body: "And the header?" }] }] } : { ...first.list_branch_threads, nextCursor: "threads-2" });
  replies.list_issues = (args) => (args.cursor === "issues-2" ? { issues: [{ identifier: "ACME-8", title: "Fix the header", state: "todo" }] } : { ...first.list_issues, nextCursor: "issues-2" });
  const s = await session({ replies, panes: [{ id: "cobranch", isShown: true }] });
  await s.start();
  await s.command();
  assert.deepEqual(s.calls.find((c) => c.args.cursor === "runs-2").args, { org: "acme", repo: "website", branch: "fix-footer", sha: "abc", limit: 100, cursor: "runs-2" });
  assert.equal(textOf(await s.band()), " website · fix-footer · runs 1/3 ✗ lint, test · changes requested · 3 threads · not delivered");
  const pane = await s.pane();
  find(pane, (n) => n.props?.key === "tab-issues").props.onPress();
  assert.match(textOf(await s.pane()), /ACME-7 Fix the footer to do\nACME-8 Fix the header to do/);
  const before = s.calls.length;
  await s.tick();
  const again = s.calls.slice(before);
  assert.equal(again.find((c) => c.tool === "list_branch_chat_updates").args.updatesCursor, "c1", "it follows the threads from the first page's cursor");
  for (const tool of ["list_runs", "list_issues"]) {
    assert.deepEqual(again.filter((c) => c.tool === tool).map((c) => [c.args.cursor, c.args.ifNoneMatch]), [[undefined, undefined], [tool.replace("list_", "") + "-2", undefined]], tool + " is read in full again: its etag covers its first page alone");
  }
});

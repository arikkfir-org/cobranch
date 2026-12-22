// Tests of lib/inlinechanges.js, which finds what changed inside a diff's paired lines. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { changedRanges, lineChanges } from "../public/assets/lib/inlinechanges.js";

// marked is text with each of ranges wrapped in [ ], to read a case's answer at a glance.
const marked = (text, ranges) => {
  let out = "", at = 0;
  for (const [start, end] of ranges) {
    out += text.slice(at, start) + "[" + text.slice(start, end) + "]";
    at = end;
  }
  return out + text.slice(at);
};

test("changedRanges", async (t) => {
  const cases = [
    { name: "a renamed call and its argument",
      before: "    if err := w.client.Ack(ctx, p.ID); err != nil {", after: "    if err := w.graph.Write(ctx, p); err != nil {",
      want: ["    if err := w.[client].[Ack](ctx, p[.ID]); err != nil {", "    if err := w.[graph].[Write](ctx, p); err != nil {"] },
    { name: "words replaced by several, joined across the spaces between them",
      before: `return fmt.Errorf("acknowledging %s", err)`, after: `return fmt.Errorf("writing graph for %s", err)`,
      want: [`return fmt.Errorf("[acknowledging] %s", err)`, `return fmt.Errorf("[writing graph for] %s", err)`] },
    { name: "text added at the end marks on the new line alone",
      before: "f(a)", after: "f(a, b)",
      want: ["f(a)", "f(a[, b])"] },
    { name: "a change of whitespace alone marks the whitespace",
      before: "  arikkfir-docs   = { public = true }", after: "  arikkfir-docs                 = { public = true }",
      want: ["  arikkfir-docs[   ]= { public = true }", "  arikkfir-docs[                 ]= { public = true }"] },
    { name: "the same text marks nothing", before: "    }", after: "    }", want: ["    }", "    }"] },
    { name: "lines that differ almost entirely mark nothing", before: "import os", after: "return render(page, data)", want: null },
    { name: "indentation alone doesn't make lines alike", before: "        alpha beta", after: "        gamma delta", want: null },
    { name: "a line that grew a lot around text that stayed marks what was added",
      before: "global config (`.claude.json`), replacing servers of the same name. Running it again changes nothing. If anything fails",
      after: "global config (`.claude.json`), replacing servers of the same name. Given a Google credential in `GOOGLE_APPLICATION_CREDENTIALS_B64`, its JSON in base64, it also writes it to `~/.config/gcloud/application_default_credentials.json`, for that user alone ([why](docs/claude-code-setup/designs/claude-code-cluster-access.md#a-credential-file-from-the-setup-script)). Running it again changes nothing. If anything fails",
      want: ["global config (`.claude.json`), replacing servers of the same name. Running it again changes nothing. If anything fails",
        "global config (`.claude.json`), replacing servers of the same name. [Given a Google credential in `GOOGLE_APPLICATION_CREDENTIALS_B64`, its JSON in base64, it also writes it to `~/.config/gcloud/application_default_credentials.json`, for that user alone ([why](docs/claude-code-setup/designs/claude-code-cluster-access.md#a-credential-file-from-the-setup-script)).] Running it again changes nothing. If anything fails"] },
    { name: "a line that shrank a lot to text it held marks what was cut",
      before: "it warns and exits 0, so a broken download never blocks a session; set `ARIKKFIR_CLAUDE_STRICT=1` to fail instead, as CI does, and say so in the log", after: "it warns and exits 0, so a broken download",
      want: ["it warns and exits 0, so a broken download [never blocks a session; set `ARIKKFIR_CLAUDE_STRICT=1` to fail instead, as CI does, and say so in the log]", "it warns and exits 0, so a broken download"] },
    { name: "a short line found inside a long one isn't that line", before: "return x;", after: "if (ready) { return x; } else { queue.push(() => render(page, data)); }", want: null },
    { name: "a long line that keeps too little of a shorter one isn't that line",
      before: "the reviewer resolves the thread once satisfied", after: "Every approval counts, a person's or an agent's, except one by whoever pushed or wrote the head of the branch", want: null },
    { name: "an empty line beside one of whitespace", before: "", after: "  ", want: ["", "[  ]"] },
    { name: "words of other scripts are whole tokens", before: "שלום עולם", after: "שלום חבר", want: ["שלום [עולם]", "שלום [חבר]"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const got = changedRanges(c.before, c.after);
      assert.deepEqual(got && [marked(c.before, got.before), marked(c.after, got.after)], c.want);
    });
  }
  // edited is a line of count words beside the same line with every fourth word replaced: count / 2 differences.
  const edited = (count) => {
    const words = Array.from({ length: count }, (_, i) => "w" + i);
    return [words.join(" "), words.map((w, i) => (i % 4 === 0 ? "v" + i : w)).join(" ")];
  };
  await t.test("a long paragraph with a few edits marks them", () => {
    const after = "**Decision**: root `external-secrets` of this repository's delivery installs External Secrets Operator, its controller, webhook and cert controller, as Helm release `external-secrets` of chart `external-secrets` `2.13.0` from its own chart repository, in namespace `external-secrets`. Root `external-secrets-dependencies` holds the namespace and the three disruption budgets before it, and root `secret-store` holds admission policy `secret-stores` after it. Every namespace that reads Secret Manager has a SecretStore of its own, which signs in to Google as a ServiceAccount of the namespace. Root `gcp` grants that account the namespace's secrets alone: `grafana`, `keycloak`, `auth`, the seven CI tenants, `octomaton` and `cobranch-app` ([namespace stores](#namespace-stores)). There is no ClusterSecretStore: the last one served Fin's production alone, and went with it on 2026-12-18. External Secrets' installation guide gives only its chart, so it stays a Helm release, which Cobranch installs and upgrades with Helm itself; the static manifest it attaches to each release is that chart rendered with its default values. Argo CD installed the same chart with the same values, and the same manifests, from `delivery` until 2026-12-16 ([delivery#155](https://github.com/arikkfir-org/delivery/pull/155)); the three roots took its objects on their first delivery ([how the roots are delivered](delivery.md#kubernetes-roots)). **Removing root `external-secrets` deletes its 25 CRDs, and with them every ExternalSecret and generator in the cluster, and the Secrets they own.**";
    const before = after.replace("`octomaton` and `cobranch-app` (", "`octomaton`, `cobranch-app`, and `delivery`'s `argocd` (");
    const got = changedRanges(before, after);
    assert.deepEqual([got.before.map(([s, e]) => before.slice(s, e)), got.after.map(([s, e]) => after.slice(s, e))],
      [[",", ", and `delivery`'s `argocd`"], ["and"]]);
  });
  await t.test("lines with too many differences to compare mark nothing", () => {
    const [before, after] = edited(2000);
    assert.equal(changedRanges(before, after), null);
  });
  await t.test("comparisons stop marking once a task's budget is spent, and mark again in the next", async () => {
    const nextTask = () => new Promise((resolve) => setTimeout(resolve));
    // Each pair takes about 183,000 steps of the 250,000 one may; 21 fit the budget.
    const [before, after] = edited(1200);
    await nextTask();
    const marks = Array.from({ length: 22 }, () => changedRanges(before, after) !== null);
    assert.deepEqual(marks, [...Array(21).fill(true), false]);
    await nextTask();
    assert.notEqual(changedRanges(before, after), null);
  });
});

test("lineChanges", async (t) => {
  // lines are a hunk's lines, each given as its kind's sign and its text.
  const lines = (...ls) => ls.map(([sign, text]) => ({ kind: { " ": "context", "+": "added", "-": "removed" }[sign], text }));
  // answer is each line of ls that has changes, as its text with them marked.
  const answer = (ls) => {
    const changes = lineChanges(ls);
    return ls.filter((l) => changes.has(l)).map((l) => l.kind[0] + " " + marked(l.text, changes.get(l)));
  };
  const cases = [
    { name: "a removed line pairs with the added line after it",
      lines: lines([" ", "a"], ["-", "x = 1"], ["+", "x = 2"], [" ", "b"]), want: ["r x = [1]", "a x = [2]"] },
    { name: "runs pair line by line, the longer run's rest unpaired",
      lines: lines(["-", "one(1)"], ["-", "two(2)"], ["+", "one(10)"], ["+", "two(20)"], ["+", "three(3)"]),
      want: ["r one([1])", "r two([2])", "a one([10])", "a two([20])"] },
    { name: "added lines before removed ones don't pair", lines: lines(["+", "x = 2"], ["-", "x = 1"]), want: [] },
    { name: "a run broken by unchanged lines pairs within itself",
      lines: lines(["-", "a(1)"], [" ", "keep"], ["+", "a(2)"]), want: [] },
    { name: "a pair that differs almost entirely has none", lines: lines(["-", "import os"], ["+", "return render(page, data)"]), want: [] },
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(answer(c.lines), c.want));
});

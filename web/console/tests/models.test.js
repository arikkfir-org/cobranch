// Tests of lib/modeldata.js, which says what the Console makes of the organization's models: how a price and a provider
// read, the day a provider retires a model, whether an agent runs on a model the catalog has, and the models a picker
// offers. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// lib/dom.js, which lib/format.js imports, looks the page's root up as it loads.
globalThis.document = { getElementById: () => null };
const { byProviderName, dollars, inCatalog, modelGroups, modelKey, providerLists, providerName, retires } = await import("../public/assets/lib/modeldata.js");

const model = (provider, name, listed = true) => ({ provider, name, listed, inputPrice: "5.00", outputPrice: "25.00" });
const opus = model("anthropic", "claude-opus-5-5");
const haiku = model("anthropic", "claude-haiku-5-5");
const gpt = model("openai", "gpt-5.6");
const unlisted = model("openai", "gpt-5.5", false);

test("dollars", () => {
  for (const [amount, want] of [["5.00", "$5.00"], ["0.125", "$0.125"], ["", "$0.00"], [undefined, "$0.00"]]) {
    assert.equal(dollars(amount), want, String(amount));
  }
});

test("providerName", () => {
  for (const [name, want] of [["openai", "OpenAI"], ["xai", "xAI"], ["deepseek", "DeepSeek"], ["anthropic", "Anthropic"]]) {
    assert.equal(providerName(name), want, name);
  }
});

test("byProviderName", () => {
  for (const [names, want] of [
    [["deepseek", "anthropic", "google", "openai", "xai"], ["anthropic", "deepseek", "google", "openai", "xai"]],
    [["xai", "openai", "ollama"], ["ollama", "openai", "xai"]],
    [["openai", "anthropic"], ["anthropic", "openai"]],
    [[], []],
  ]) {
    assert.deepEqual([...names].sort(byProviderName), want, names.join(","));
  }
});

test("providerLists", () => {
  const connected = (name) => ({ name, version: 1 });
  for (const [label, providers, available, wantAll, wantUnconnected] of [
    ["connected ones among the rest", [connected("deepseek")], ["anthropic", "deepseek", "google", "openai", "xai"],
      ["anthropic", "deepseek*", "google", "openai", "xai"], ["anthropic", "google", "openai", "xai"]],
    ["unconnected ones out of order", [connected("openai"), connected("anthropic")], ["xai", "ollama", "openai", "anthropic"],
      ["anthropic*", "ollama", "openai*", "xai"], ["ollama", "xai"]],
    ["all connected", [connected("xai"), connected("deepseek")], ["deepseek", "xai"], ["deepseek*", "xai*"], []],
    ["none connected", [], ["xai", "anthropic"], ["anthropic", "xai"], ["anthropic", "xai"]],
    ["a connected one the installation no longer knows", [connected("google")], ["anthropic"], ["anthropic", "google*"], ["anthropic"]],
    ["none at all", [], [], [], []],
  ]) {
    const { all, unconnected } = providerLists(providers, available);
    assert.deepEqual(all.map((e) => e.name + (e.provider ? "*" : "")), wantAll, label);
    assert.deepEqual(unconnected, wantUnconnected, label);
  }
});

test("retires", () => {
  const today = new Date(2026, 11, 15);
  for (const [date, want] of [
    ["2026-12-31", "Retires Dec 31"],
    ["2026-12-15", "Retires Dec 15"],
    ["2026-12-14", "Retired Dec 14"],
    ["2027-02-01", "Retires Feb 1, 2027"],
    ["2025-06-30", "Retired Jun 30, 2025"],
  ]) {
    assert.equal(retires(date, today), want, date);
  }
});

test("inCatalog", () => {
  const models = [opus, unlisted];
  for (const [name, list, agent, want] of [
    ["one of the models", models, { provider: "anthropic", model: "claude-opus-5-5" }, true],
    ["one the catalog no longer lists", models, { provider: "openai", model: "gpt-5.5" }, true],
    ["one the models lack", models, { provider: "anthropic", model: "claude-3-opus" }, false],
    ["the name under another provider", models, { provider: "openai", model: "claude-opus-5-5" }, false],
    ["no model", models, { provider: "", model: "" }, true],
    ["models that didn't load", null, { provider: "anthropic", model: "claude-3-opus" }, true],
  ]) {
    assert.equal(inCatalog(list, agent), want, name);
  }
});

test("modelGroups", () => {
  const models = [haiku, opus, gpt, unlisted];
  const choice = (m) => ({ value: modelKey(m.provider, m.name), text: m.name + " ($5.00 · $25.00)" });
  for (const [name, current, want] of [
    ["the listed ones, by provider", "", [{ label: "Anthropic", choices: [choice(haiku), choice(opus)] }, { label: "OpenAI", choices: [choice(gpt)] }]],
    ["and the unlisted one the agent runs on", modelKey("openai", "gpt-5.5"),
      [{ label: "Anthropic", choices: [choice(haiku), choice(opus)] }, { label: "OpenAI", choices: [choice(gpt), choice(unlisted)] }]],
    ["none for a model the models lack", modelKey("anthropic", "claude-3-opus"),
      [{ label: "Anthropic", choices: [choice(haiku), choice(opus)] }, { label: "OpenAI", choices: [choice(gpt)] }]],
  ]) {
    assert.deepEqual(modelGroups(models, current), want, name);
  }
  assert.deepEqual(modelGroups([unlisted], ""), [], "no provider without a listed model");
});

// What the Console makes of the organization's models, which the installation's catalog brings, apart from the pages
// that draw them (Settings · Models and Settings · Agents): how a price and a provider read, the day a provider retires
// a model, whether an agent runs on a model the catalog has, and the models a picker offers.
import { capitalized } from "./format.js";

// dollars writes an amount as the API sends it, which keeps the digits a fraction of a cent takes: $0.00015.
export const dollars = (amount) => "$" + (amount || "0.00");

// providerNames are the model providers' names as they write them, where capitalizing the installation's name for one
// would misspell it.
const providerNames = { openai: "OpenAI", deepseek: "DeepSeek", xai: "xAI" };
export const providerName = (name) => providerNames[name] || capitalized(name);

// byProviderName orders providers by the names they show, alphabetically and whatever their case (xAI after OpenAI):
// the order of every list of providers, connected or not.
export const byProviderName = (a, b) => providerName(a).localeCompare(providerName(b), "en", { sensitivity: "base" });

// providerLists are the providers Settings · Models lists, from those the organization connected (connected, as the
// API sends them) and the names of those the installation knows (available): all of them, each a provider's name and,
// once connected, the provider, and the names of those not yet connected, which Add provider and Connect offer, both
// by byProviderName.
export function providerLists(connected, available) {
  const unconnected = available.filter((name) => !connected.some((p) => p.name === name)).sort(byProviderName);
  const all = [...connected.map((p) => ({ name: p.name, provider: p })), ...unconnected.map((name) => ({ name }))]
    .sort((a, b) => byProviderName(a.name, b.name));
  return { all, unconnected };
}

// retires is the day, as the catalog writes it (2027-02-01), that a model's provider retires it, as its tag says it on
// today: Retires Feb 1, or Retired once the day is gone, with its year when that isn't today's.
export function retires(date, today = new Date()) {
  const [year, month, day] = date.split("-").map(Number);
  const at = new Date(year, month - 1, day);
  const words = at.toLocaleDateString("en-US", { month: "short", day: "numeric", year: year === today.getFullYear() ? undefined : "numeric" });
  return (at < new Date(today.getFullYear(), today.getMonth(), today.getDate()) ? "Retired " : "Retires ") + words;
}

// modelKey is a model's value in a picker: its provider and name, which together name it.
export const modelKey = (provider, name) => provider + "\n" + name;

// inCatalog says whether agent a runs on one of the organization's models, the ones the installation's catalog brings
// for its providers: an agent on another fails its tasks until it is given one. An agent without a model, or models
// that didn't load (null), says yes, as there is nothing to mark.
export const inCatalog = (models, a) => !models || !a.model || models.some((m) => m.provider === a.provider && m.name === a.model);

// modelGroups are the models a picker offers, by provider in the order the list has them: those the catalog lists,
// and the one the agent runs on (current, a modelKey) even once the catalog no longer lists it. Each choice says what a
// million input and output tokens cost.
export function modelGroups(models, current) {
  const offered = models.filter((m) => m.listed || modelKey(m.provider, m.name) === current);
  return [...new Set(offered.map((m) => m.provider))].map((provider) => ({
    label: providerName(provider),
    choices: offered.filter((m) => m.provider === provider).map((m) => ({ value: modelKey(m.provider, m.name),
      text: m.name + " (" + dollars(m.inputPrice) + " · " + dollars(m.outputPrice) + ")" })),
  }));
}

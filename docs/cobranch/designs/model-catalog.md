# Cobranch models and prices from LiteLLM

> **Snapshot.** This design lives in its [models and prices page](https://claude.ai/artifact/ENWRUQxMYrJs8ete5d22uL),
> linked with Cobranch's other designs; this file is generated from it, with its diagrams, as of 2026-12-15, and synced
> again once Cobranch's shape settles.

**Status**: Agreed 2026-12-15 · Replaces the hand-kept models of [providers and models](agents.md#providers-and-models)
and the prices of [spend and caps](agents.md#spend-and-caps) · Extends maintenance, the Admin server, the APIs and the
Console; no new workload · Built in two slices: [ENG-415](https://linear.app/arikkfir/issue/ENG-415) the catalog,
[ENG-416](https://linear.app/arikkfir/issue/ENG-416) organizations on it

An organization connects a provider by its key, and that is all: the provider’s models and what they cost come from
LiteLLM’s catalog, which every installation carries bundled, refreshes every hour, and refreshes at once when an
administrator presses Sync. Nobody adds a model or types a price, and an agent runs only on a model the catalog holds.

## Scope

Today an organization's admin adds each model by typing its provider's name for it and its prices per million tokens
([providers and models](agents.md#providers-and-models)). A mistyped name fails at the first task, and a price left
empty or stale makes [spend and caps](agents.md#spend-and-caps) wrong. LiteLLM keeps one public file of every provider's
models and prices, `model_prices_and_context_window.json`; Cobranch reads it instead.

**The installation holds one catalog; every organization reads it**

![The installation holds one catalog; every organization reads it](model-catalog/overview.svg)

Nobody types a model’s name or price again: connecting a provider is the whole setup.

- **LiteLLM here is its catalog, not its proxy.** Model calls still go from each task's own [model
  proxy](agents.md#the-agents-pod) straight to the provider, through Cobranch's adapters, and the provider's key stays
  in that pod alone. See [Decisions](#decisions) for the proxy.
- **Out of scope:** providers beyond the five Cobranch has adapters for; an organization's own prices, such as a
  negotiated discount, which no provider's answer reports; LiteLLM's prices for ways of calling that agents don't use
  (batch, flex and priority tiers, audio, images, search).

## The catalog

| Cobranch's provider | LiteLLM's `litellm_provider` | Chat models in the file today |
| --- | --- | --- |
| `anthropic` | `anthropic` | 24 |
| `openai` | `openai` | about 120 |
| `google` | `gemini` | about 55 |
| `xai` | `xai` | about 50 |
| `deepseek` | `deepseek` | about 10 |

- **A catalog row is a provider's model:** its name as the provider's API takes it, what a million tokens of each kind
  cost ([pricing a call](#pricing-a-call)), its token limits and the date its provider retires it.
- **What is read from the file:** entries of those five providers whose `mode` is `chat` and that carry
  `input_cost_per_token` and `output_cost_per_token`. LiteLLM's own prefix (`gemini/`, `xai/`, `deepseek/`) is dropped,
  a model listed with and without it counts once, and fine-tunes (`ft:`) are left out.
- **Prices convert exactly:** LiteLLM's dollars per token times a million, in Cobranch's millionths of a dollar. `3e-06`
  is `$3.00` per million.
- **Nothing else of the file is kept.** It is read as data: names and numbers within bounds (a name of 200 characters, a
  price of $10,000 per million at most), from a file of 32 MB at most.

## Pricing a call

A provider's answer says how many tokens of each kind the call used, never what it cost. Cobranch prices each kind at
its own price, where today cached input is charged as fresh input and overstates the cost.

**A call’s cost is each kind of token at its own price**

![A call’s cost is each kind of token at its own price](model-catalog/pricing.svg)

Tokens travel, never dollars, as today; only the breakdown is new.

| Kind of token | LiteLLM's price | Without that price |
| --- | --- | --- |
| Fresh input | `input_cost_per_token` | The model isn't in the catalog |
| Input read from the cache | `cache_read_input_token_cost` | Priced as fresh input |
| Input written to the cache | `cache_creation_input_token_cost`, and `…_above_1hr` for an hour's cache | Priced as fresh input |
| Output, thinking included | `output_cost_per_token` | The model isn't in the catalog |
| Any of them in a long call | The same prices `…_above_200k_tokens` or `…_above_272k_tokens`, once the call's input passes that many | The plain price |

- **Written in Go, in Cobranch.** LiteLLM's own calculator, `completion_cost`, is Python, and no Go library does this;
  running it would put a Python process beside every model proxy. The sum is small: tokens of each kind times that
  kind's price.
- **Checked against LiteLLM.** The tests hold sample answers of each of the five providers with the cost LiteLLM's
  calculator gives for each, and Cobranch's must equal it to the millionth of a dollar.
- **The model proxy reports the breakdown,** as it reports tokens today ([spend and caps](agents.md#spend-and-caps)):
  each adapter reads its provider's own usage fields, and the REST server prices the report at the catalog's prices
  then. A provider's answer that does carry a cost is used as it is.
- **A task's spend shows the breakdown:** tokens read fresh, read from the cache, written to it and written out.

## Bundled, then synced

**A sync replaces the catalog whole, or leaves it as it was**

![A sync replaces the catalog whole, or leaves it as it was](model-catalog/sync.svg)

One piece of code syncs, whoever asks: maintenance on its hour, the Admin server on the button.

- **Bundled:** the repository holds a snapshot of the catalog, already trimmed to Cobranch's rows and pinned to the
  LiteLLM commit it was read from, built into the binary. `cobranch migrate` seeds the catalog from it on install, and
  on upgrade when the snapshot is newer than the last sync. An installation that never reaches GitHub runs on the
  snapshot of its release.
- **Automatic:** maintenance, which already runs every hour, syncs from `models.catalog.url`, by default LiteLLM's file
  on GitHub's `main`. It sends the last ETag, so an unchanged file costs one request. An empty URL turns syncing off.
- **On demand:** the Back-office's Models page shows when the catalog last synced, from where, how many models it holds
  for each provider and the last failure, with **Sync**. It takes `installation.manage`.
- **Whole or not at all:** a sync replaces the catalog in one transaction. A file that doesn't arrive, doesn't parse, or
  yields no model for a provider that had some, changes nothing and is recorded as the last failure, which the
  Back-office shows and maintenance logs.

**A model an agent runs on never vanishes under it**

![A model an agent runs on never vanishes under it](model-catalog/life.svg)

LiteLLM dropping a model stops new picks at once, and running agents only when their admin moves them.

- **A model LiteLLM drops** leaves the catalog, so nobody newly picks it. One an agent runs on stays, marked unlisted,
  at its last price, until no agent does.

## What organizations get

- **Connecting a provider is the whole setup.** Its models appear at once, with their prices. Settings · Models lists
  them, read-only, with the unlisted and soon-retired ones marked; Add model, a model's prices and Remove are gone.
- **The default model stays** the organization's choice: one of its connected providers' listed models, which new agents
  start on. A sync that drops or unlists it leaves the organization with no default until an admin picks one, even once
  the catalog lists it again.
- **An agent runs only on a catalog model** of a provider its organization connected. The APIs refuse any other, 400
  `agent.model_unknown`, and so does an [agent a repository declares](repo-agents.md#scope) on one. An agent already on
  a model the catalog no longer lists may stay on it.
- **A call is priced at the catalog's prices when it is made,** each kind of token at its own ([pricing a
  call](#pricing-a-call)). A price LiteLLM changes applies to the next call; what a task already spent stays as
  recorded.
- **A model LiteLLM doesn't list yet can't be used** until it does and the catalog syncs. This reverses "a new model
  works the day it ships" ([agents, decisions](agents.md#decisions)).

## Moving over

| What an organization has today | After |
| --- | --- |
| A model the catalog holds, whatever its price | The catalog's model, at the catalog's price |
| A model the catalog lacks, with no agent on it | Gone |
| A model the catalog lacks, with agents on it | Gone. Those agents keep naming it, marked in Settings · Agents, and their tasks fail with "its model isn't in this installation's catalog" until an admin picks another |
| A default model the catalog lacks | No default until an admin picks one |

## APIs

| REST | Change |
| --- | --- |
| `GET /v1/orgs/{org}/models` | Answers the catalog's models of the organization's providers: `inputPrice`, `outputPrice`, `cacheReadPrice`, `cacheWritePrice`, limits, `deprecationDate`, `listed`, `default`; `createdBy` and `createdAt`, deprecated, stay in v1 |
| A task's spend, and `GET /v1/orgs/{org}/spend` | Gain `cacheReadTokens` and `cacheWriteTokens` beside the input and output tokens |
| `PUT /v1/orgs/{org}/models/{provider}/{model}` | Sets `default` only; a price in its body other than the catalog's is refused, so a client written before the catalog, which sends the prices it read, still sets the default. On a model the catalog lacks: 404. Adding a model and setting its prices are deprecated: an add (`If-None-Match: *`) answers 409 `model.catalog_kept` (412 for a model the organization has), and a price of its own 400 `model.price_read_only`, each with `Deprecation` and `Sunset` |
| `DELETE /v1/orgs/{org}/models/{provider}/{model}` | Deprecated: answers 409 `model.catalog_kept`, with `Deprecation` and `Sunset` |
| `PUT /v1/orgs/{org}/agents/{agent}/model` | Refuses a model the catalog lacks or lists no more, unless the agent already runs on it |
| Admin `GET /model-catalog` | New: the sync's state and the count of models per provider |
| Admin `POST /model-catalog/sync` | New: syncs now, and answers the state |

- **GraphQL and the MCP tools** change with REST: the same fields, `removeModel` deprecated and refused
  (`model.catalog_kept`), and `remove_model` gone, as an MCP client lists the tools anew each session.
- **v1 stays additive.** Its fields stay, `createdBy` and `createdAt` deprecated; a client that set a model's prices
  can no longer, as the catalog sets them, and is refused only when the prices it sends aren't the catalog's.

## The chart

- **One value:** `models.catalog.url`, LiteLLM's file by default, empty to stay on the bundled snapshot.
- **Maintenance and the Admin server reach that URL.** Both already reach the internet's HTTPS where the cluster lets
  them; an installation with its own egress rules admits the URL's host or empties the value.

## Data model

**One table for the catalog, one row for its sync; organizations’ own models go**

![One table for the catalog, one row for its sync; organizations’ own models go](model-catalog/data.svg)

The catalog has no organization: it is the installation’s, and every organization reads the same prices.

- **`model_catalog` is the installation's:** no `org_id`, so no row-level policy; closed to visitors; Cobranch alone
  writes it, so it isn't audited.
- **`models` went in two steps,** since old and new pods run side by side through an upgrade: first nothing read it,
  then a later migration dropped it ([ENG-417](https://linear.app/arikkfir/issue/ENG-417)).

## Slices

**Two slices: the catalog, then organizations on it**

![Two slices: the catalog, then organizations on it](model-catalog/rollout.svg)

After slice 1 the catalog fills and syncs, unused; slice 2 switches every organization to it at once.

- **Figma first** for both screens, the Back-office's Models page and the Console's Settings · Models and model pickers
  ([design to code](design-system.md#screens)).

## Risks

- **LiteLLM's file is community-kept.** A wrong price there makes spend and caps wrong here, for every organization at
  once. Each catalog row links nothing and trusts nothing but its numbers, and the Back-office shows what the catalog
  holds.
- **A new model waits for LiteLLM,** usually a day or less, then at most an hour, or a press of Sync.
- **GitHub unreachable:** the catalog stays as it was; nothing stops.
- **Discounted keys** are priced at list price: spend then overstates, and caps trip early rather than late.
- **A kind of token Cobranch doesn't know yet,** such as one a provider adds, is priced as fresh input or output until
  the calculation learns it, so it is never free.

## Decisions

| Proposal | Why | Decision |
| --- | --- | --- |
| Use LiteLLM’s catalog file, not its proxy | Models and prices are that one file. The proxy is a Python workload with its own database and upgrades, and as the gateway it would hold every organization's keys in one shared pod, where today each task's pod holds one | Agreed |
| The catalog is the installation's, one for all organizations | The ask: "the installation's LiteLLM", with one Sync | Agreed |
| Sync hourly in maintenance, conditional on the ETag | No new workload or schedule; an unchanged file costs one request | Agreed |
| Follow LiteLLM's `main`, not a pinned commit | The point is to get new models and prices without a release; the bundled snapshot is the pinned one | Agreed |
| Price each kind of token in Go, checked against LiteLLM's calculator | Closest to the real cost without a Python process; the owner's ask, 2026-12-15 | Agreed |
| No prices of an organization's own | The ask removes hand-kept models; an override is the same upkeep under another name | Agreed |
| A model an agent runs on survives LiteLLM dropping it, unlisted | Agents shouldn't stop overnight because a community file changed | Agreed |
| An agent on a model the catalog never held stops until moved | The ask: restrict to the catalog's models; Cobranch can't price the model | Agreed |

Cobranch is a Kfirs project, created by Arik Kfir.

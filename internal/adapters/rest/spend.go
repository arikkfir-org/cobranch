package rest

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"cobranch.dev/internal/services/agents"
)

// usd is an amount as the API shows it, such as 8.00.
func usd(u agents.USD) string { return u.String() }

// optionalUSD is an amount as the API shows it, or nil for 0, which is none.
func optionalUSD(u agents.USD) *string {
	if u == 0 {
		return nil
	}
	return new(u.String())
}

// parseUSD reads the amount a request names for field, refusing one that isn't with 400 code.
func parseUSD(s, field, code string) (agents.USD, error) {
	u, err := agents.ParseUSD(s)
	if err != nil {
		return 0, refuse(http.StatusBadRequest, code, "The "+field+" is an amount of US dollars such as 8.00, with at most six digits after the point.")
	}
	return u, nil
}

func model(m agents.Model) Model {
	out := Model{Provider: m.Provider, Name: m.Name, InputPrice: usd(m.Prices.Input), CacheReadPrice: usd(m.Prices.CacheRead),
		CacheWritePrice: usd(m.Prices.CacheWrite), OutputPrice: usd(m.Prices.Output), MaxInputTokens: optionalCount(m.MaxInputTokens),
		MaxOutputTokens: optionalCount(m.MaxOutputTokens), Listed: m.Listed, Default: m.IsDefault,
		Agents: make([]Principal, 0, len(m.Agents)), CreatedAt: m.UpdatedAt.UTC(), UpdatedAt: m.UpdatedAt.UTC(), Version: m.Version}
	if !m.DeprecationDate.IsZero() {
		out.DeprecationDate = &openapi_types.Date{Time: m.DeprecationDate}
	}
	for _, a := range m.Agents {
		out.Agents = append(out.Agents, *agentPrincipal(&a))
	}
	return out
}

// optionalCount is a count as the API shows it, or nil for 0, which the catalog leaves unsaid.
func optionalCount(n int64) *int64 {
	if n == 0 {
		return nil
	}
	return &n
}

// taggedModel is m as the API shows it, with its ETag.
func taggedModel(m agents.Model) (Model, string, error) {
	body := model(m)
	tag, err := versionTag(m.Version, body)
	return body, tag, err
}

// ListModels lists the organization's models, each with the agents on it; with If-None-Match and wait, it waits up to
// wait seconds for the list to change before it answers 304.
func (a api) ListModels(ctx context.Context, req ListModelsRequestObject) (ListModelsResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]agents.Model, error) {
		list, err := a.agents.Models(ctx, v, orgID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []agents.Model, error) {
		lists, err := a.agents.FollowModels(ctx, v, orgID)
		return lists, fail(err, "organization")
	}, func(list []agents.Model) (ListModelsResponseObject, bool, error) {
		return listedModels(list, req.Params.IfNoneMatch)
	})
}

// listedModels is list as ListModels answers it: 304 while it is the one tag names, which it says.
func listedModels(list []agents.Model, tag *IfNoneMatch) (ListModelsResponseObject, bool, error) {
	body := ModelList{Models: mapAll(list, model)}
	return listAnswer("models", body, tag,
		func(etag string) ListModelsResponseObject {
			return ListModels200JSONResponse{Body: body, Headers: ListModels200ResponseHeaders{ETag: etag}}
		},
		func(etag string) ListModelsResponseObject {
			return ListModels304Response{Headers: ListModels304ResponseHeaders{ETag: etag}}
		})
}

// GetModel answers one of the organization's models.
func (a api) GetModel(ctx context.Context, req GetModelRequestObject) (GetModelResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	m, err := a.agents.Model(ctx, v, orgID, req.Provider, req.Model)
	if err != nil {
		return nil, fail(err, "model")
	}
	body, tag, err := taggedModel(m)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetModel304Response{Headers: GetModel304ResponseHeaders{ETag: tag}}, nil
	}
	return GetModel200JSONResponse{Body: body, Headers: GetModel200ResponseHeaders{ETag: tag}}, nil
}

// SetModel makes one of the organization's models its default, or stops it being; the catalog sets the rest, so a
// body that names a price other than the catalog's is refused with 400 model.price_read_only. One that names the
// catalog's is a client written before the catalog, which sent a model's prices with its default.
func (a api) SetModel(ctx context.Context, req SetModelRequestObject) (SetModelResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	version, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	if req.Body.InputPrice != nil || req.Body.OutputPrice != nil {
		if err := a.catalogPrices(ctx, v, orgID, req.Provider, req.Model, req.Body.InputPrice, req.Body.OutputPrice); err != nil {
			return nil, err
		}
	}
	isDefault := req.Body.Default != nil && *req.Body.Default
	m, err := a.agents.SetDefaultModel(ctx, v, orgID, req.Provider, req.Model, isDefault, version)
	if err != nil {
		return nil, fail(err, "model")
	}
	body, tag, err := taggedModel(m)
	if err != nil {
		return nil, err
	}
	return SetModel200JSONResponse{Body: body, Headers: SetModel200ResponseHeaders{ETag: tag}}, nil
}

// catalogPrices refuses input and output, the prices a client written before the catalog sends with a model's default,
// with 400 model.price_read_only unless they are the model's prices in the catalog.
func (a api) catalogPrices(ctx context.Context, v agents.Viewer, orgID uuid.UUID, provider, name string, input, output *string) error {
	m, err := a.agents.Model(ctx, v, orgID, provider, name)
	if err != nil {
		return fail(err, "model")
	}
	for _, price := range []struct {
		sent    *string
		catalog agents.USD
	}{{input, m.Prices.Input}, {output, m.Prices.Output}} {
		if price.sent == nil {
			continue
		}
		if sent, err := agents.ParseUSD(*price.sent); err != nil || sent != price.catalog {
			return refuse(http.StatusBadRequest, "model.price_read_only", "The installation's catalog sets a model's prices: send default alone.")
		}
	}
	return nil
}

// Deprecated routes announce their end with these headers (RFC 9745 and RFC 8594): removing a model went when the
// installation's catalog took the organizations' models over, and goes two minor releases later.
const (
	modelRemovalDeprecation = "@1797292800" // 2026-12-15
	modelRemovalSunset      = "Mon, 15 Mar 2027 00:00:00 GMT"
)

// RemoveModel answers 409 model.catalog_kept for one of the organization's models: deprecated, as the installation's
// catalog keeps them, and a provider's removal takes its models with it.
func (a api) RemoveModel(ctx context.Context, req RemoveModelRequestObject) (RemoveModelResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	if _, err := a.agents.Model(ctx, v, orgID, req.Provider, req.Model); err != nil {
		return nil, fail(err, "model")
	}
	deprecation, sunset := modelRemovalDeprecation, modelRemovalSunset
	return RemoveModel409ApplicationProblemPlusJSONResponse{Headers: RemoveModel409ResponseHeaders{Deprecation: &deprecation, Sunset: &sunset},
		Body: problem(ctx, http.StatusConflict, "model.catalog_kept",
			"The installation's catalog keeps an organization's models: removing their provider removes them.")}, nil
}

// RecordMyTaskSpend records a call of the model of the task the request's task token works, and answers what the task
// spent.
func (a api) RecordMyTaskSpend(ctx context.Context, req RecordMyTaskSpendRequestObject) (RecordMyTaskSpendResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	u, err := usage(*req.Body)
	if err != nil {
		return nil, err
	}
	spend, err := a.agents.RecordSpend(ctx, v, u)
	if err != nil {
		return nil, fail(err, "task")
	}
	return RecordMyTaskSpend200JSONResponse{SpentUSD: usd(spend.Spent), InputTokens: spend.InputTokens, CacheReadTokens: spend.CacheReadTokens,
		CacheWriteTokens: spend.CacheWriteTokens, OutputTokens: spend.OutputTokens, Cap: optionalUSD(spend.Cap), Ended: spend.Ended}, nil
}

// usage is the call a report describes, its absent counts 0, refusing a cost that isn't an amount with 400
// spend.cost_invalid.
func usage(b TaskUsage) (agents.Usage, error) {
	u := agents.Usage{ID: b.Id, Model: b.Model, InputTokens: b.InputTokens, CacheReadTokens: deref(b.CacheReadTokens),
		CacheWriteTokens: deref(b.CacheWriteTokens), CacheWrite1hTokens: deref(b.CacheWrite1hTokens), OutputTokens: b.OutputTokens,
		ReasoningTokens: deref(b.ReasoningTokens)}
	if b.CostUSD != nil {
		cost, err := parseUSD(*b.CostUSD, "call's cost", "spend.cost_invalid")
		if err != nil {
			return agents.Usage{}, err
		}
		u.ProviderCost = &cost
	}
	return u, nil
}

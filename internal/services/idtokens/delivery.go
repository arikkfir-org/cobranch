package idtokens

import (
	"context"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Action is what a delivery does with its Terraform roots, as its token says it.
type Action string

// What a delivery does with its Terraform roots: ActionPlan only looks for drift, ActionApply plans and applies, and
// ActionDestroy destroys.
const (
	ActionPlan    Action = "plan"
	ActionApply   Action = "apply"
	ActionDestroy Action = "destroy"
)

// Delivery is what a token says of the delivery it is issued to, every part of it read from the delivery's own rows.
type Delivery struct {
	ID, OrgID, RepoID, EnvironmentID uuid.UUID
	// OrgSlug, RepoSlug and Environment are the names, which may change hands; the IDs never do.
	OrgSlug, RepoSlug, Environment string
	// Ref is the environment's branch, in full, and SHA the commit whose roots the delivery runs.
	Ref, SHA string
	// Workspace is the Terraform workspace the delivery's roots run in.
	Workspace string
	Action    Action
	Number    int64
}

// deliveryClaims is a delivery's token's payload.
type deliveryClaims struct {
	registered
	OrgID          uuid.UUID `json:"org_id"`
	Org            string    `json:"org"`
	RepoID         uuid.UUID `json:"repo_id"`
	Repo           string    `json:"repo"`
	Ref            string    `json:"ref"`
	RefType        string    `json:"ref_type"`
	SHA            string    `json:"sha"`
	Environment    string    `json:"environment"`
	EnvironmentID  uuid.UUID `json:"environment_id"`
	Workspace      string    `json:"workspace"`
	Action         Action    `json:"action"`
	DeliveryID     uuid.UUID `json:"delivery_id"`
	DeliveryNumber int64     `json:"delivery_number"`
}

// DeliverySubject is what a token names its delivery by, for systems that match on the subject alone: the
// repository's ID, the ref and the environment.
func DeliverySubject(d Delivery) string {
	return "repo:" + d.RepoID.String() + ":ref:" + d.Ref + ":environment:" + d.Environment
}

// SignDelivery issues delivery d a token for audience, as Sign issues a run its own: from its organization's issuer,
// valid for TokenLifetime, with the same refusals. Whoever calls it has checked that the caller is the delivery.
func (s *Service) SignDelivery(ctx context.Context, d Delivery, audience string) (_ Token, err error) {
	ctx, span := tracer.Start(ctx, "idtokens.Service.SignDelivery", trace.WithAttributes(attribute.String("cobranch.organization.id", d.OrgID.String()),
		attribute.String("cobranch.repository.id", d.RepoID.String()), attribute.String("cobranch.delivery.id", d.ID.String())))
	defer span.End()
	defer func() { record(span, err) }()
	return s.issue(ctx, d.OrgID, audience, "delivery "+d.ID.String(), func(r registered) any {
		r.Subject = DeliverySubject(d)
		return deliveryClaims{registered: r, OrgID: d.OrgID, Org: d.OrgSlug, RepoID: d.RepoID, Repo: d.RepoSlug, Ref: d.Ref,
			RefType: refType(d.Ref), SHA: d.SHA, Environment: d.Environment, EnvironmentID: d.EnvironmentID, Workspace: d.Workspace,
			Action: d.Action, DeliveryID: d.ID, DeliveryNumber: d.Number}
	})
}

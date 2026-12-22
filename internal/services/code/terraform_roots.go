package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/orgs"
)

// TerraformRootState is where a delivery stands with one of its Terraform roots, as its pod last reported it.
type TerraformRootState string

// The states of a delivery's Terraform root. Its plan found nothing to change (unchanged) or something (planned); a
// plan with changes is then applied (applying, applied). A teardown destroys what the root manages (destroying,
// destroyed). A root whose plan, apply or destroy failed is failed.
const (
	TerraformUnchanged  TerraformRootState = "unchanged"
	TerraformPlanned    TerraformRootState = "planned"
	TerraformApplying   TerraformRootState = "applying"
	TerraformApplied    TerraformRootState = "applied"
	TerraformDestroying TerraformRootState = "destroying"
	TerraformDestroyed  TerraformRootState = "destroyed"
	TerraformFailed     TerraformRootState = "failed"
)

// terraformRootStates are the states a pod may report.
var terraformRootStates = []TerraformRootState{TerraformUnchanged, TerraformPlanned, TerraformApplying, TerraformApplied,
	TerraformDestroying, TerraformDestroyed, TerraformFailed}

// The most a report of a Terraform root holds: resources, for each resource the attributes it names, outputs, and the
// bytes of an error or of an output's value. A plan that touches more is cut there by the pod, and its counts still
// say how many it touches.
const (
	MaxTerraformResources  = 500
	MaxTerraformAttributes = 50
	MaxTerraformOutputs    = 100
	MaxTerraformTextBytes  = 4096
	maxTerraformNameLength = 1024
)

// TerraformResult is how the apply of a root's plan ended for one resource the plan touches.
type TerraformResult string

// A resource's results: the apply did all the plan does to it, Terraform reported an error for it, or the apply
// failed before it got to it.
const (
	TerraformResourceApplied   TerraformResult = "applied"
	TerraformResourceFailed    TerraformResult = "failed"
	TerraformResourceUnreached TerraformResult = "unreached"
)

// terraformResults are the results a report may give a resource; none before the plan's apply ended.
var terraformResults = []TerraformResult{"", TerraformResourceApplied, TerraformResourceFailed, TerraformResourceUnreached}

// TerraformResource is a resource a Terraform root's plan touches: its address, what the plan does to it (create,
// update, delete, in the order Terraform does them), the names of the attributes that change, and, once the plan's
// apply ended, how it ended for the resource, with Terraform's error for one that failed. Never the attributes'
// values: a plan's values hold secrets Cobranch has no way to tell from the rest.
type TerraformResource struct {
	Address    string          `json:"address"`
	Actions    []string        `json:"actions"`
	Attributes []string        `json:"attributes"`
	Result     TerraformResult `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// TerraformOutput is an output of a Terraform root: its name, whether Terraform marks it sensitive, and its value as
// text, a string as it is and anything else as JSON, which a sensitive one never has.
type TerraformOutput struct {
	Name      string `json:"name"`
	Sensitive bool   `json:"sensitive"`
	Value     string `json:"value,omitempty"`
}

// TerraformRootReport is what a delivery's pod reports of one of its Terraform roots: where it stands, how many
// resources its plan adds, changes and destroys, which, and the root's outputs once it holds what its commit says.
type TerraformRootReport struct {
	Name         string
	State        TerraformRootState
	AddCount     int
	ChangeCount  int
	DestroyCount int
	Resources    []TerraformResource
	Outputs      []TerraformOutput
	// ReportedAt is when the pod last reported it; the store sets it.
	ReportedAt time.Time
}

// ErrNotRunningTerraform is a report of a Terraform root for a delivery that runs none now, or not that root.
var ErrNotRunningTerraform = errors.New("the delivery runs no such Terraform root now")

// TerraformStore keeps what deliveries' pods report of their Terraform roots.
type TerraformStore interface {
	// ReportTerraformRoot keeps what a delivery's pod reported of one of its Terraform roots, over what it reported
	// before: ErrNotRunningTerraform when the delivery has ended or runs no root of that name. A look whose plan
	// holds changes turns its environment Out of sync.
	ReportTerraformRoot(ctx context.Context, deliveryID uuid.UUID, report TerraformRootReport) error
	// TerraformRoots lists what a delivery's pod reported of its Terraform roots, in the order it runs them.
	TerraformRoots(ctx context.Context, deliveryID uuid.UUID) ([]TerraformRootReport, error)
	// IssueDeliveryIDToken issues the delivery numbered number an ID token for audience, in one transaction that
	// holds the delivery: repos.ErrNotFound for one that ended or runs no Terraform root, ErrIDTokenLimit once limit
	// were issued since a time; otherwise sign signs the token of the delivery it found, and the store appends event
	// delivery.id_token_issued, as the delivery's target, with the audience and the token's ID sign answered. What
	// sign refuses, it answers, and records nothing.
	IssueDeliveryIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string, limit int, since time.Time,
		sign func(d idtokens.Delivery) (uuid.UUID, error)) error
}

// ReportTerraformRoot keeps what the pod of one of the repository's deliveries reports of one of its Terraform roots,
// with the delivery's own token: ErrForbidden under any other credential, ErrNotRunningTerraform when the delivery
// runs no such root now, and an orgs.ValidationError for a report that names an unknown state or holds too much. The
// delivery's page shows it, and the controller reads from it whether a failed delivery had begun to apply.
func (s *Service) ReportTerraformRoot(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, report TerraformRootReport) error {
	ctx, span := tracer.Start(ctx, "code.Service.ReportTerraformRoot")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number),
		attribute.String("cobranch.terraform.root", report.Name), attribute.String("cobranch.terraform.state", string(report.State)))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return recordFailure(span, "reporting the Terraform root", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return recordFailure(span, "reporting the Terraform root", err)
	}
	if err := s.authz.Renders(ctx, d.ID); err != nil {
		return recordFailure(span, "reporting the Terraform root", err)
	}
	if err := checkTerraformReport(report); err != nil {
		return recordFailure(span, "reporting the Terraform root", err)
	}
	if err := s.store.ReportTerraformRoot(ctx, d.ID, report); err != nil {
		return recordFailure(span, "reporting the Terraform root", err)
	}
	return nil
}

// TerraformRoots lists what the pod of one of the repository's deliveries reported of its Terraform roots, in the
// order it runs them; it takes repo.read, as reading the delivery does.
func (s *Service) TerraformRoots(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) ([]TerraformRootReport, error) {
	ctx, span := tracer.Start(ctx, "code.Service.TerraformRoots")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return nil, recordFailure(span, "listing the delivery's Terraform roots", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's Terraform roots", err)
	}
	reports, err := s.store.TerraformRoots(ctx, d.ID)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's Terraform roots", err)
	}
	return reports, nil
}

// checkTerraformReport refuses a report the store would not keep as it is: an unknown state, a negative count, or
// more resources, attributes or text than a report holds.
func checkTerraformReport(r TerraformRootReport) error {
	switch {
	case r.Name == "":
		return &orgs.ValidationError{Field: "name", Code: "name.invalid", Message: "A report names its Terraform root."}
	case !slices.Contains(terraformRootStates, r.State):
		return &orgs.ValidationError{Field: "state", Code: "state.invalid", Message: fmt.Sprintf("%q is not a state of a Terraform root.", r.State)}
	case r.AddCount < 0 || r.ChangeCount < 0 || r.DestroyCount < 0:
		return &orgs.ValidationError{Field: "addCount", Code: "addCount.invalid", Message: "A plan's counts are never negative."}
	case len(r.Resources) > MaxTerraformResources:
		return &orgs.ValidationError{Field: "resources", Code: "resources.invalid", Message: fmt.Sprintf("A report names at most %d resources.", MaxTerraformResources)}
	}
	for _, resource := range r.Resources {
		if resource.Address == "" || len(resource.Address) > maxTerraformNameLength {
			return &orgs.ValidationError{Field: "resources", Code: "resources.invalid", Message: "A resource has an address of at most 1024 bytes."}
		}
		if len(resource.Attributes) > MaxTerraformAttributes || len(resource.Actions) > 2 {
			return &orgs.ValidationError{Field: "resources", Code: "resources.invalid", Message: fmt.Sprintf("A resource names at most 2 actions and %d attributes.", MaxTerraformAttributes)}
		}
		if slices.ContainsFunc(append(slices.Clone(resource.Attributes), resource.Actions...), func(name string) bool { return len(name) > maxTerraformNameLength }) {
			return &orgs.ValidationError{Field: "resources", Code: "resources.invalid", Message: "An action or attribute name is at most 1024 bytes."}
		}
		if !slices.Contains(terraformResults, resource.Result) || len(resource.Error) > MaxTerraformTextBytes {
			return &orgs.ValidationError{Field: "resources", Code: "resources.invalid",
				Message: fmt.Sprintf("A resource's result is applied, failed or unreached, and its error at most %d bytes.", MaxTerraformTextBytes)}
		}
	}
	return checkTerraformOutputs(r.Outputs)
}

// checkTerraformOutputs refuses outputs the store would not keep as they are: too many, one with no name or too much
// text, and a sensitive one that has a value, which must never leave its pod.
func checkTerraformOutputs(outputs []TerraformOutput) error {
	if len(outputs) > MaxTerraformOutputs {
		return &orgs.ValidationError{Field: "outputs", Code: "outputs.invalid", Message: fmt.Sprintf("A report names at most %d outputs.", MaxTerraformOutputs)}
	}
	for _, output := range outputs {
		switch {
		case output.Name == "" || len(output.Name) > maxTerraformNameLength || len(output.Value) > MaxTerraformTextBytes:
			return &orgs.ValidationError{Field: "outputs", Code: "outputs.invalid",
				Message: fmt.Sprintf("An output has a name of at most 1024 bytes and a value of at most %d.", MaxTerraformTextBytes)}
		case output.Sensitive && output.Value != "":
			return &orgs.ValidationError{Field: "outputs", Code: "outputs.invalid", Message: "A sensitive output's value is never reported."}
		}
	}
	return nil
}

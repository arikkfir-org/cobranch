package terraform

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/services/code"
)

// Reporter tells Cobranch's REST API where a delivery's Terraform roots stand, with the delivery's own token.
type Reporter struct {
	// URL is the delivery's Terraform roots, where a report is posted, and Token the delivery's.
	URL, Token string
	Client     *http.Client
	// Tries is how many times a report that the server didn't take is sent, Wait apart and then twice as long each
	// time: the server restarting must not fail an apply.
	Tries int
	Wait  time.Duration
}

// rootReport is a report as the REST API takes it.
type rootReport struct {
	Name         string                   `json:"name"`
	State        code.TerraformRootState  `json:"state"`
	AddCount     int                      `json:"addCount"`
	ChangeCount  int                      `json:"changeCount"`
	DestroyCount int                      `json:"destroyCount"`
	Resources    []code.TerraformResource `json:"resources"`
	Outputs      []code.TerraformOutput   `json:"outputs"`
}

// Report posts report, again while the server can't be reached or answers that it failed, and fails with the
// server's problem when it refuses it.
func (r Reporter) Report(ctx context.Context, report code.TerraformRootReport) error {
	body, err := json.Marshal(rootReport{Name: report.Name, State: report.State, AddCount: report.AddCount, ChangeCount: report.ChangeCount,
		DestroyCount: report.DestroyCount, Resources: append([]code.TerraformResource{}, report.Resources...),
		Outputs: append([]code.TerraformOutput{}, report.Outputs...)})
	if err != nil {
		return fmt.Errorf("encoding root %s's report: %w", report.Name, err)
	}
	if err := podreport.Poster(r).Post(ctx, body); err != nil {
		return fmt.Errorf("root %s: %w", report.Name, err)
	}
	return nil
}

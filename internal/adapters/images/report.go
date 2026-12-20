package images

import (
	"context"
	"encoding/json"
	"fmt"

	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/services/code"
)

// Reporter tells Cobranch's REST API where a delivery's image root stands, with the delivery's own token, through
// Poster, whose URL is the delivery's image roots.
type Reporter struct {
	Poster podreport.Poster
}

// rootReport is a report as the REST API takes it.
type rootReport struct {
	Name         string                  `json:"name"`
	State        code.ImageRootState     `json:"state"`
	Source       string                  `json:"source"`
	SourceDigest string                  `json:"sourceDigest,omitempty"`
	Destinations []code.ImageDestination `json:"destinations"`
}

// Report posts report, again while the server can't be reached or answers that it failed, and fails with the
// server's problem when it refuses it.
func (r Reporter) Report(ctx context.Context, report code.ImageRootReport) error {
	body, err := json.Marshal(rootReport{Name: report.Name, State: report.State, Source: report.Source, SourceDigest: report.SourceDigest,
		Destinations: append([]code.ImageDestination{}, report.Destinations...)})
	if err != nil {
		return fmt.Errorf("encoding root %s's report: %w", report.Name, err)
	}
	if err := r.Poster.Post(ctx, body); err != nil {
		return fmt.Errorf("root %s: %w", report.Name, err)
	}
	return nil
}

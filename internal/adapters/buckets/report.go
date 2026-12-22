package buckets

import (
	"context"
	"encoding/json"
	"fmt"

	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/services/code"
)

// Reporter tells Cobranch's REST API where a delivery's bucket root stands, with the delivery's own token, through
// Poster, whose URL is the delivery's bucket roots.
type Reporter struct {
	Poster podreport.Poster
}

// rootReport is a report as the REST API takes it.
type rootReport struct {
	Name        string                   `json:"name"`
	State       code.BucketRootState     `json:"state"`
	Source      string                   `json:"source"`
	Bucket      string                   `json:"bucket,omitempty"`
	Destination string                   `json:"destination"`
	Counts      map[code.ObjectState]int `json:"counts"`
	Objects     []code.BucketObject      `json:"objects"`
}

// Report posts report, again while the server can't be reached or answers that it failed, and fails with the
// server's problem when it refuses it.
func (r Reporter) Report(ctx context.Context, report code.BucketRootReport) error {
	counts := report.Counts
	if counts == nil {
		counts = map[code.ObjectState]int{}
	}
	body, err := json.Marshal(rootReport{Name: report.Name, State: report.State, Source: report.Source, Bucket: report.Bucket, Destination: report.Destination,
		Counts: counts, Objects: append([]code.BucketObject{}, report.Objects...)})
	if err != nil {
		return fmt.Errorf("encoding root %s's report: %w", report.Name, err)
	}
	if err := r.Poster.Post(ctx, body); err != nil {
		return fmt.Errorf("root %s: %w", report.Name, err)
	}
	return nil
}

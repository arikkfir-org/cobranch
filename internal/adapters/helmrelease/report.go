package helmrelease

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/services/code"
)

// Reporter tells Cobranch's REST API where a Helm root's release stands, with the delivery's own token.
type Reporter struct {
	// URL is the delivery's releases, where a report is posted, and Token the delivery's.
	URL, Token string
	Client     *http.Client
	// Tries is how many times a report that the server didn't take is sent, Wait apart and then twice as long each
	// time: the server restarting must not fail a release Helm made.
	Tries int
	Wait  time.Duration
}

// releaseReport is a report as the REST API takes it.
type releaseReport struct {
	Root         string          `json:"root"`
	Revision     int             `json:"revision"`
	Status       string          `json:"status,omitempty"`
	Chart        string          `json:"chart,omitempty"`
	ChartVersion string          `json:"chartVersion,omitempty"`
	Notes        string          `json:"notes,omitempty"`
	ChartDigest  string          `json:"chartDigest,omitempty"`
	ValuesDigest string          `json:"valuesDigest,omitempty"`
	Changes      []string        `json:"changes"`
	Objects      []releaseObject `json:"objects"`
}

// releaseObject is one object of a report as the REST API takes it.
type releaseObject struct {
	Group     string `json:"group,omitempty"`
	Version   string `json:"version"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Action    string `json:"action,omitempty"`
}

// Report posts report, again while the server can't be reached or answers that it failed, and fails with the
// server's problem when it refuses it.
func (r Reporter) Report(ctx context.Context, report code.ReleaseReport) error {
	in := releaseReport{Root: report.Root, Revision: report.Revision, Status: report.Status, Chart: report.Chart,
		ChartVersion: report.ChartVersion, Notes: report.Notes, ChartDigest: report.ChartDigest, ValuesDigest: report.ValuesDigest,
		Changes: append([]string{}, report.Changes...), Objects: make([]releaseObject, 0, len(report.Objects))}
	for _, o := range report.Objects {
		in.Objects = append(in.Objects, releaseObject{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace,
			Name: o.Name, Action: string(o.Action)})
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encoding root %s's report: %w", report.Root, err)
	}
	if err := podreport.Poster(r).Post(ctx, body); err != nil {
		return fmt.Errorf("root %s: %w", report.Root, err)
	}
	return nil
}

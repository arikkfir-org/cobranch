package helmrelease

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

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
}

// Report posts report, again while the server can't be reached or answers that it failed, and fails with the
// server's problem when it refuses it.
func (r Reporter) Report(ctx context.Context, report code.ReleaseReport) error {
	in := releaseReport{Root: report.Root, Revision: report.Revision, Status: report.Status, Chart: report.Chart,
		ChartVersion: report.ChartVersion, Notes: report.Notes, ChartDigest: report.ChartDigest, ValuesDigest: report.ValuesDigest,
		Changes: append([]string{}, report.Changes...), Objects: make([]releaseObject, 0, len(report.Objects))}
	for _, o := range report.Objects {
		in.Objects = append(in.Objects, releaseObject(o))
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encoding root %s's report: %w", report.Root, err)
	}
	wait := r.Wait
	for try := 1; ; try++ {
		again, err := r.post(ctx, body)
		if err == nil || !again || try >= r.Tries {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("reporting root %s: %w", report.Root, ctx.Err())
		case <-time.After(wait):
			wait *= 2
		}
	}
}

// post sends one report, and answers whether sending it again may help when it failed.
func (r Reporter) post(ctx context.Context, body []byte) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("reporting to %s: %w", r.URL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Token)
	resp, err := r.Client.Do(req)
	if err != nil {
		return true, fmt.Errorf("reporting: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read to its end or abandoned; nothing to tell
	if resp.StatusCode == http.StatusCreated {
		return false, nil
	}
	var problem struct{ Title, Detail string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&problem) // a body that isn't a problem says nothing more
	why := slices.DeleteFunc([]string{resp.Status, problem.Title, problem.Detail}, func(s string) bool { return s == "" })
	return resp.StatusCode >= http.StatusInternalServerError, fmt.Errorf("reporting: %s", strings.Join(why, ": "))
}

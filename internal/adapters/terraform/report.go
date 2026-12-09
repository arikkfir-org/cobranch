package terraform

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
}

// Report posts report, again while the server can't be reached or answers that it failed, and fails with the
// server's problem when it refuses it.
func (r Reporter) Report(ctx context.Context, report code.TerraformRootReport) error {
	body, err := json.Marshal(rootReport{Name: report.Name, State: report.State, AddCount: report.AddCount, ChangeCount: report.ChangeCount,
		DestroyCount: report.DestroyCount, Resources: append([]code.TerraformResource{}, report.Resources...)})
	if err != nil {
		return fmt.Errorf("encoding root %s's report: %w", report.Name, err)
	}
	wait := r.Wait
	for try := 1; ; try++ {
		again, err := r.post(ctx, body)
		if err == nil || !again || try >= r.Tries {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("reporting root %s: %w", report.Name, ctx.Err())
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

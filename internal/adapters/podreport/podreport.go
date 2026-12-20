// Package podreport posts what a delivery's pod reports of one of its roots to Cobranch's REST API, with the
// delivery's own token: the Terraform roots', the Helm releases' and the image roots' reporters send through it.
package podreport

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
)

// Poster posts a pod's reports to one URL of the REST API.
type Poster struct {
	// URL is where a report is posted, and Token the delivery's.
	URL, Token string
	Client     *http.Client
	// Tries is how many times a report that the server didn't take is sent, Wait apart and then twice as long each
	// time: the server restarting must not fail what the pod did.
	Tries int
	Wait  time.Duration
}

// Post posts body, a root's report, again while the server can't be reached or answers that it failed, and fails
// with the server's problem when it refuses it.
func (p Poster) Post(ctx context.Context, body []byte) error {
	wait := p.Wait
	for try := 1; ; try++ {
		again, err := p.post(ctx, body)
		if err == nil || !again || try >= p.Tries {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("reporting: %w", ctx.Err())
		case <-time.After(wait):
			wait *= 2
		}
	}
}

// post sends one report, and answers whether sending it again may help when it failed.
func (p Poster) post(ctx context.Context, body []byte) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("reporting to %s: %w", p.URL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.Client.Do(req)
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

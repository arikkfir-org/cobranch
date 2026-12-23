// Package webhook posts webhook runs, and webhooks' deliveries of events, to their receivers over HTTPS, never into
// the cluster: it connects only to addresses outside the ranges runs may not reach, unless the operator allowed them,
// checked at each address it dials rather than at the name it resolved, and it follows no redirect
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "Webhooks").
package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/adapters/egress"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/webhooks"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/webhook")

// timeout is how long one post may take, connecting included: a receiver that takes longer has failed it.
const timeout = 10 * time.Second

// Poster posts webhook runs (runner.Poster) and webhooks' deliveries (webhooks.Poster).
type Poster struct {
	client *http.Client
}

var (
	_ runner.Poster   = (*Poster)(nil)
	_ webhooks.Poster = (*Poster)(nil)
)

// New returns a Poster that never connects to an address in except, the ranges runs may not reach, unless allowed, the
// private ranges the operator lets webhooks reach, holds it too; the unspecified addresses it never reaches.
func New(except, allowed []string) (*Poster, error) {
	deny, err := egress.Prefixes(except)
	if err != nil {
		return nil, fmt.Errorf("reading the ranges webhooks may not reach: %w", err)
	}
	allow, err := egress.Prefixes(allowed)
	if err != nil {
		return nil, fmt.Errorf("reading the ranges webhooks may reach: %w", err)
	}
	dialer := egress.Guard{Deny: deny, Allow: allow, Refused: runner.ErrUnreachable}.Dialer(timeout)
	transport := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: timeout, ForceAttemptHTTP2: true,
		MaxIdleConns: 10, IdleConnTimeout: 90 * time.Second}
	// No Proxy: a proxy would connect for it, past the address check.
	return &Poster{client: &http.Client{Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Post posts body to an https target with headers, and answers nil once the receiver answers 2xx (runner.Poster).
func (p *Poster) Post(ctx context.Context, targetURL string, body []byte, headers map[string]string) (err error) {
	ctx, span := tracer.Start(ctx, "webhook.Poster.Post")
	defer span.End()
	defer func() { recordError(span, err) }()
	answer, host, err := p.post(ctx, targetURL, body, headers)
	if err != nil {
		return err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", answer.StatusCode))
	if answer.StatusCode < 200 || answer.StatusCode > 299 {
		return fmt.Errorf("%s answered %s", host, answer.Status)
	}
	return nil
}

// Deliver posts body to an https target with headers, and answers the receiver's answer, whatever its status
// (webhooks.Poster): a webhook's delivery records it, and waits as long as Retry-After asks.
func (p *Poster) Deliver(ctx context.Context, targetURL string, body []byte, headers map[string]string) (_ webhooks.Answer, err error) {
	ctx, span := tracer.Start(ctx, "webhook.Poster.Deliver")
	defer span.End()
	defer func() { recordError(span, err) }()
	answer, _, err := p.post(ctx, targetURL, body, headers)
	if err != nil {
		return webhooks.Answer{}, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", answer.StatusCode))
	return answer, nil
}

// post posts body to an https target with headers, and answers the receiver's answer and the target's host; an error
// when no answer came, runner.ErrUnreachable for an address webhooks may not reach.
func (p *Poster) post(ctx context.Context, targetURL string, body []byte, headers map[string]string) (webhooks.Answer, string, error) {
	u, err := url.Parse(targetURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return webhooks.Answer{}, "", fmt.Errorf("%w: not an https URL", runner.ErrUnreachable)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("server.address", u.Hostname()))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return webhooks.Answer{}, u.Host, fmt.Errorf("making the post: %w", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if errors.Is(err, runner.ErrUnreachable) {
			return webhooks.Answer{}, u.Host, fmt.Errorf("posting to %s: %w", u.Host, unreachable(err))
		}
		return webhooks.Answer{}, u.Host, fmt.Errorf("posting to %s: %w", u.Host, err)
	}
	// The body is drained below, so a failed close leaves nothing to report.
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // drained so the connection is reused; what's left is the receiver's
	return webhooks.Answer{StatusCode: resp.StatusCode, Status: resp.Status, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}, u.Host, nil
}

// retryAfter is how long a Retry-After header's value asks to wait from now: its seconds, or until its HTTP date; 0
// for none, or for one that can't be read.
func retryAfter(value string, now time.Time) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		return max(time.Duration(seconds)*time.Second, 0)
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(at.Sub(now), 0)
	}
	return 0
}

// recordError records err on span, if any.
func recordError(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
}

// unreachable is the address check's error within err, so a run's reason names the address rather than the dial.
func unreachable(err error) error {
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return op.Err
	}
	return err
}

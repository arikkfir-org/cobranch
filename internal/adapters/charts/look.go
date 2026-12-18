package charts

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"cobranch.dev/internal/adapters/egress"
	"cobranch.dev/internal/services/deliverer"
)

// dialTimeout is how long the controller's look waits to connect to a repository or a registry.
const dialTimeout = 30 * time.Second

// Look reads, for the controller, which version of a chart a Helm root's range admits now (deliverer.Charts), as the
// root's pod would read it, under the pod's rules: over TLS alone, anonymously, within the same caps and two minutes.
// The controller sits inside the installation's network, where the pod's egress doesn't reach, so its client also
// connects to no address the pod may not reach: a repository's file must never have the controller call an internal
// address.
type Look struct {
	source Source
}

var _ deliverer.Charts = Look{}

// NewLook returns a Look that connects to no address in except, the ranges job pods may not reach, nor to an
// unspecified one, checked at each address it dials, after DNS. It keeps base's TLS settings, a fresh transport's when
// nil, and connects through no proxy, which would connect for it past that check.
func NewLook(except []string, base *http.Transport) (Look, error) {
	deny, err := egress.Prefixes(except)
	if err != nil {
		return Look{}, fmt.Errorf("reading the ranges charts may not be in: %w", err)
	}
	transport := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true, MaxIdleConns: 10,
		IdleConnTimeout: 90 * time.Second}
	if base != nil {
		transport = base.Clone()
	}
	transport.Proxy, transport.DialTLSContext = nil, nil
	transport.DialContext = egress.Guard{Deny: deny, Refused: ErrRefused}.Dialer(dialTimeout).DialContext
	return Look{source: Source{Client: &http.Client{Transport: transport}}}, nil
}

// Newest is the newest version of source's chart that source's version admits, read from its chart repository's
// index or its registry's tags, without downloading the chart (deliverer.Charts).
func (l Look) Newest(ctx context.Context, source deliverer.ChartSource) (string, error) {
	return l.source.Newest(ctx, Ref(source))
}

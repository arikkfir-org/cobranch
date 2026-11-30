package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestClientAddress(t *testing.T) {
	tests := []struct {
		name              string
		remoteAddr        string
		forwardedFor      []string
		trustedProxyCount int
		want              string
	}{
		{name: "no proxy", remoteAddr: "203.0.113.7:4711", want: "203.0.113.7/32"},
		{name: "no proxy trusts no header", remoteAddr: "203.0.113.7:4711", forwardedFor: []string{"198.51.100.1"}, want: "203.0.113.7/32"},
		{name: "one proxy", remoteAddr: "10.0.0.2:4711", forwardedFor: []string{"198.51.100.1"}, trustedProxyCount: 1, want: "198.51.100.1/32"},
		{name: "one proxy, after what the caller wrote", remoteAddr: "10.0.0.2:4711", forwardedFor: []string{"192.0.2.66, 198.51.100.1"},
			trustedProxyCount: 1, want: "198.51.100.1/32"},
		{name: "two proxies", remoteAddr: "10.0.0.2:4711", forwardedFor: []string{"192.0.2.66, 198.51.100.1", "10.0.0.9"},
			trustedProxyCount: 2, want: "198.51.100.1/32"},
		{name: "fewer entries than proxies", remoteAddr: "10.0.0.2:4711", forwardedFor: []string{"198.51.100.1"}, trustedProxyCount: 2,
			want: "10.0.0.2/32"},
		{name: "an IPv6 address counts by its /64", remoteAddr: "[2001:db8:1:2:3:4:5:6]:4711", want: "2001:db8:1:2::/64"},
		{name: "an IPv4 address mapped into IPv6", remoteAddr: "[::ffff:203.0.113.7]:4711", want: "203.0.113.7/32"},
		{name: "an address nobody can read", remoteAddr: "10.0.0.2:4711", forwardedFor: []string{"unknown"}, trustedProxyCount: 1,
			want: "invalid Prefix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remoteAddr
			for _, value := range tt.forwardedFor {
				r.Header.Add("X-Forwarded-For", value)
			}
			if got := ClientAddress(r, tt.trustedProxyCount).String(); got != tt.want {
				t.Errorf("ClientAddress = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestVisitorLimits(t *testing.T) {
	first, second := netip.MustParsePrefix("203.0.113.7/32"), netip.MustParsePrefix("198.51.100.1/32")
	type ask struct {
		after     time.Duration
		address   netip.Prefix
		allowance Allowance
		// wantRetryAfter is how long the refusal says to wait, 0 for none.
		wantRetryAfter time.Duration
	}
	tests := []struct {
		name                    string
		requests, costlyReads   int
		asks                    []ask
		wantRememberedAddresses int
	}{
		{name: "a minute's worth at once, then none", requests: 2, costlyReads: 2, asks: []ask{
			{address: first}, {address: first}, {address: first, wantRetryAfter: 30 * time.Second},
		}, wantRememberedAddresses: 1},
		{name: "one more at the rate", requests: 2, costlyReads: 2, asks: []ask{
			{address: first}, {address: first}, {after: 30 * time.Second, address: first},
			{address: first, wantRetryAfter: 30 * time.Second},
		}, wantRememberedAddresses: 1},
		{name: "each address has its own", requests: 1, costlyReads: 1, asks: []ask{
			{address: first}, {address: second}, {address: first, wantRetryAfter: time.Minute},
		}, wantRememberedAddresses: 2},
		{name: "costly reads have their own", requests: 10, costlyReads: 1, asks: []ask{
			{address: first, allowance: CostlyReads}, {address: first},
			{address: first, allowance: CostlyReads, wantRetryAfter: time.Minute},
		}, wantRememberedAddresses: 1},
		{name: "0 limits none", requests: 0, costlyReads: 1, asks: []ask{
			{address: first}, {address: first}, {address: first},
		}},
		{name: "an address idle for a minute is forgotten", requests: 1, costlyReads: 1, asks: []ask{
			{address: first}, {after: time.Minute, address: second},
		}, wantRememberedAddresses: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
			l := NewVisitorLimits(tt.requests, tt.costlyReads, 0)
			l.SetClock(func() time.Time { return now })
			for i, a := range tt.asks {
				now = now.Add(a.after)
				err := l.draw(a.address, a.allowance)
				var limited *RateLimitedError
				switch {
				case a.wantRetryAfter == 0 && err != nil:
					t.Errorf("ask %d: %v, want it allowed", i, err)
				case a.wantRetryAfter != 0 && (!errors.As(err, &limited) || limited.RetryAfter != a.wantRetryAfter || limited.Allowance != a.allowance):
					t.Errorf("ask %d: %v, want %s refused for %s", i, err, a.allowance, a.wantRetryAfter)
				}
			}
			if got := len(l.byAddress); got != tt.wantRememberedAddresses {
				t.Errorf("remembers %d addresses, want %d", got, tt.wantRememberedAddresses)
			}
		})
	}
}

func TestDraw(t *testing.T) {
	l := NewVisitorLimits(1, 1, 1)
	var errs []error
	h := LimitVisitors(l, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		errs = append(errs, Draw(r.Context(), Requests))
	}))
	for _, forwardedFor := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.1"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-Forwarded-For", forwardedFor)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	var limited *RateLimitedError
	if errs[0] != nil || errs[1] != nil || !errors.As(errs[2], &limited) || limited.RetryAfterSeconds() != 60 {
		t.Errorf("draws = %v, want the third, from the first's address again, refused for 60 seconds", errs)
	}
	if err := Draw(t.Context(), Requests); err != nil {
		t.Errorf("a request served without limits: %v, want it allowed", err)
	}
}

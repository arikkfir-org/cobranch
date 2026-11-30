package server

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Allowance names one of what an address may ask of a server a minute as a visitor.
type Allowance int

// The allowances: every request, and of those the costly reads, which take the most of a server and what it calls,
// such as a diff, blame, a tree's last commits or a run's logs.
const (
	Requests Allowance = iota
	CostlyReads
)

// String names the allowance, for errors.
func (a Allowance) String() string {
	if a == CostlyReads {
		return "costly reads"
	}
	return "requests"
}

// RateLimitedError refuses a visitor's request past its address's allowance, which holds another in RetryAfter.
type RateLimitedError struct {
	Allowance  Allowance
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("too many %s from this address: try again in %d seconds", e.Allowance, e.RetryAfterSeconds())
}

// RetryAfterSeconds is RetryAfter in whole seconds, rounded up, as Retry-After says it: at least 1.
func (e *RateLimitedError) RetryAfterSeconds() int {
	return max(1, int(math.Ceil(e.RetryAfter.Seconds())))
}

// VisitorLimits hold visitors to so many requests a minute from one address, and to fewer costly reads: a server
// answers anyone who asks, and nothing else bounds what a caller with no credential, or one who holds nothing where
// they read, asks of it. Members are never limited. Each allowance refills at its rate and holds at most a minute's
// worth, so an address may ask a minute's worth at once and then at the rate. A replica holds its own, in memory: an
// address gets as much of each replica, which is enough to bound one, and no store is shared for it.
type VisitorLimits struct {
	// perMinute are each allowance's requests a minute, by Allowance; 0 limits none.
	perMinute [2]int
	// trustedProxyCount is how many proxies in front of the server append the address they saw to X-Forwarded-For.
	trustedProxyCount int
	now               func() time.Time

	mu        sync.Mutex
	byAddress map[netip.Prefix]*allowances
	sweptAt   time.Time
}

// allowances are an address's limiters, by Allowance, and when it last asked.
type allowances struct {
	limiters [2]*rate.Limiter
	askedAt  time.Time
}

// NewVisitorLimits holds a visitor to requestsPerMinute requests and costlyReadsPerMinute costly reads a minute from
// one address, 0 limiting none, and reads the address as trustedProxyCount proxies in front of the server saw it
// (ClientAddress).
func NewVisitorLimits(requestsPerMinute, costlyReadsPerMinute, trustedProxyCount int) *VisitorLimits {
	return &VisitorLimits{perMinute: [2]int{requestsPerMinute, costlyReadsPerMinute}, trustedProxyCount: trustedProxyCount,
		now: time.Now, byAddress: map[netip.Prefix]*allowances{}}
}

// SetClock makes l read the time from now, for tests.
func (l *VisitorLimits) SetClock(now func() time.Time) { l.now = now }

// draw takes one of allowance a from address, or returns the RateLimitedError that says when it holds one again.
func (l *VisitorLimits) draw(address netip.Prefix, a Allowance) error {
	perMinute := l.perMinute[a]
	if perMinute <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)
	held := l.byAddress[address]
	if held == nil {
		held = &allowances{}
		l.byAddress[address] = held
	}
	held.askedAt = now
	limiter := held.limiters[a]
	if limiter == nil {
		limiter = rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)
		held.limiters[a] = limiter
	}
	if limiter.AllowN(now, 1) {
		return nil
	}
	missing := 1 - limiter.TokensAt(now)
	return &RateLimitedError{Allowance: a, RetryAfter: time.Duration(missing / float64(limiter.Limit()) * float64(time.Second))}
}

// sweep forgets, once a minute, the addresses that asked nothing for a minute: their allowances are full again, as a
// new address's are, so the map holds only the addresses of the last minutes.
func (l *VisitorLimits) sweep(now time.Time) {
	if now.Sub(l.sweptAt) < time.Minute {
		return
	}
	l.sweptAt = now
	for address, held := range l.byAddress {
		if now.Sub(held.askedAt) >= time.Minute {
			delete(l.byAddress, address)
		}
	}
}

// visitorLimitsKey keys a request's visitorDraw in its context.
type visitorLimitsKey struct{}

// visitorDraw is what a request draws its visitor's allowances from: the limits and the address it came from.
type visitorDraw struct {
	limits  *VisitorLimits
	address netip.Prefix
}

// LimitVisitors returns next with l in each request's context, with the address it came from (ClientAddress), so that
// the API draws a visitor's requests from that address's allowances (Draw).
func LimitVisitors(l *VisitorLimits, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		draw := visitorDraw{limits: l, address: ClientAddress(r, l.trustedProxyCount)}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), visitorLimitsKey{}, draw)))
	})
}

// Draw takes one of allowance a from the address the request ctx belongs to came from, or returns a
// *RateLimitedError that says when it holds one again. A request served without LimitVisitors draws nothing.
func Draw(ctx context.Context, a Allowance) error {
	draw, ok := ctx.Value(visitorLimitsKey{}).(visitorDraw)
	if !ok {
		return nil
	}
	return draw.limits.draw(draw.address, a)
}

// ClientAddress is the address r came from, as the outermost of trustedProxyCount proxies in front of the server saw
// it: each appends the address it saw to X-Forwarded-For, so the trustedProxyCount-th entry from its end is that one's,
// and any entry before it is what the caller wrote. With no proxies, or fewer entries than proxies, it is the
// connection's. An IPv6 address counts by its /64, which one host commonly holds whole, and an IPv4 one alone.
func ClientAddress(r *http.Request, trustedProxyCount int) netip.Prefix {
	address := r.RemoteAddr
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	if trustedProxyCount > 0 {
		var entries []string
		for _, header := range r.Header.Values("X-Forwarded-For") {
			entries = append(entries, strings.Split(header, ",")...)
		}
		if len(entries) >= trustedProxyCount {
			address = strings.TrimSpace(entries[len(entries)-trustedProxyCount])
		}
	}
	parsed, err := netip.ParseAddr(address)
	if err != nil {
		return netip.Prefix{} // an address nobody can read: such requests share one allowance
	}
	parsed = parsed.Unmap().WithZone("")
	bits := 32
	if parsed.Is6() {
		bits = 64
	}
	prefix, _ := parsed.Prefix(bits) // bits suits the address's family, so it never fails
	return prefix
}

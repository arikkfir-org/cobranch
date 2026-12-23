package deliverer_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/deliverer"
)

// shop and cart are the registry's charts the environments of TestFollowRanges follow, by range ^1.2.
const (
	shop = "oci://registry.example.com/charts/shop"
	cart = "oci://registry.example.com/charts/cart"
)

// rangeLook is one look at version ranges: when it runs, past the first, what the registry answers then, or whether
// its reads of shop hang, and the events it adds, in any order.
type rangeLook struct {
	at     time.Duration
	newest string
	err    error
	hang   bool
	want   []string
}

// rangeCase is environments in namespaces, each holding release web of chart shop 1.2.0, and release cart of chart
// cart 1.2.0 if it says, through looks every interval, 30 seconds unless it says.
type rangeCase struct {
	name         string
	interval     time.Duration
	cart         bool
	environments []string
	looks        []rangeLook
}

// check runs the looks in order, each at its time, and checks the events each adds.
func (tt rangeCase) check(t *testing.T) {
	t.Helper()
	w, s := newWorld(), settings
	s.VersionRangeInterval = cmp.Or(tt.interval, 30*time.Second)
	for _, namespace := range tt.environments {
		releases := []deliverer.Release{{Root: "web", Name: "web", Namespace: namespace, Revision: 2, Chart: "shop", ChartVersion: "1.2.0",
			Source: deliverer.ChartSource{Chart: shop, Version: "^1.2"}}}
		if tt.cart {
			releases = append(releases, deliverer.Release{Root: "cart", Name: "cart", Namespace: namespace, Revision: 2, Chart: "cart",
				ChartVersion: "1.2.0", Source: deliverer.ChartSource{Chart: cart, Version: "^1.2"}})
		}
		w.rangeObservations = append(w.rangeObservations, deliverer.Observation{
			Environment: deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), Namespace: namespace}, Revision: "abc", Releases: releases})
	}
	svc := service(w, s, false)
	for _, look := range tt.looks {
		svc.SetClock(func() time.Time { return now.Add(look.at) })
		w.events, w.chartsErr = nil, look.err
		w.newestCharts, w.hangingCharts = map[string]string{shop: look.newest, cart: look.newest}, map[string]bool{shop: look.hang}
		if err := svc.FollowRanges(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got, want := slices.Sorted(slices.Values(w.events)), slices.Sorted(slices.Values(look.want)); !slices.Equal(got, want) {
			t.Errorf("look at %s: events = %q, want %q", look.at, got, want)
		}
	}
}

// TestFollowRanges looks at version ranges every 30 seconds, as the controller does: a version pushed into a range
// queues a delivery of each environment whose release has another at the next look, a chart is read once however many
// environments name it, nothing is queued while the newest version is the release's, and a registry that fails, or
// hangs past the interval, is read again only after its backoff, doubled for each failure in a row and at most the
// drift interval, a read that succeeds ending it.
func TestFollowRanges(t *testing.T) {
	read := "read the versions of " + shop + " in range ^1.2"
	queued := func(namespace string) string {
		return namespace + " at abc drifted: drift: release web: chart shop 1.3.0 is the newest in its range, the release has 1.2.0 (a release drifted)"
	}
	readCart := "read the versions of " + cart + " in range ^1.2"
	cartQueued := "website-x at abc drifted: drift: release cart: chart cart 1.3.0 is the newest in its range, the release has 1.2.0 (a release drifted)"
	unavailable := errors.New("registry.example.com answered 503")
	tests := []rangeCase{
		{name: "a version pushed into the range delivers at the next look", environments: []string{"website-x"}, looks: []rangeLook{
			{newest: "1.2.0", want: []string{read}},
			{at: 30 * time.Second, newest: "1.3.0", want: []string{read, queued("website-x")}},
		}},
		{name: "nothing new, nothing queued", environments: []string{"website-x"}, looks: []rangeLook{
			{newest: "1.2.0", want: []string{read}},
			{at: 30 * time.Second, newest: "1.2.0", want: []string{read}},
			{at: time.Minute, newest: "1.2.0", want: []string{read}},
		}},
		{name: "environments that name one chart read it once", environments: []string{"website-x", "website-y"}, looks: []rangeLook{
			{newest: "1.3.0", want: []string{read, queued("website-x"), queued("website-y")}},
		}},
		{name: "a registry that fails backs off until a read succeeds", environments: []string{"website-x"}, looks: []rangeLook{
			{err: unavailable, want: []string{read}},
			{at: 30 * time.Second, err: unavailable},
			{at: time.Minute, err: unavailable, want: []string{read}},
			{at: 150 * time.Second, err: unavailable},
			{at: 180 * time.Second, newest: "1.3.0", want: []string{read, queued("website-x")}},
			{at: 210 * time.Second, newest: "1.2.0", want: []string{read}},
		}},
		{name: "a chart whose reads hang fails once the interval ends, and no other with it", interval: 20 * time.Millisecond, cart: true,
			environments: []string{"website-x"}, looks: []rangeLook{
				{hang: true, newest: "1.3.0", want: []string{read, readCart, cartQueued}},
				{at: 20 * time.Millisecond, newest: "1.2.0", want: []string{readCart}},
				{at: 40 * time.Millisecond, newest: "1.2.0", want: []string{read, readCart}},
			}},
		{name: "a registry that keeps failing is read every drift interval at most", environments: []string{"website-x"}, looks: []rangeLook{
			{err: unavailable, want: []string{read}},
			{at: time.Minute, err: unavailable, want: []string{read}},
			{at: 3 * time.Minute, err: unavailable, want: []string{read}},
			{at: 7 * time.Minute, err: unavailable, want: []string{read}},
			{at: 15 * time.Minute, err: unavailable, want: []string{read}},
			{at: 25*time.Minute - time.Second, err: unavailable},
			{at: 25 * time.Minute, err: unavailable, want: []string{read}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.check(t) })
	}
}

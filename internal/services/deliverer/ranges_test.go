package deliverer_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/deliverer"
)

// shop is the registry's chart the environments of TestFollowRanges follow, by range ^1.2.
const shop = "oci://registry.example.com/charts/shop"

// rangeLook is one look at version ranges: when it runs, past the first, what the registry answers then, and the
// events it adds.
type rangeLook struct {
	at     time.Duration
	newest string
	err    error
	want   []string
}

// rangeCase is environments in namespaces, each holding release web of chart shop 1.2.0, through looks.
type rangeCase struct {
	name         string
	environments []string
	looks        []rangeLook
}

// check runs the looks in order, each at its time, the interval being 30 seconds, and checks the events each adds.
func (tt rangeCase) check(t *testing.T) {
	t.Helper()
	w, s := newWorld(), settings
	s.VersionRangeInterval = 30 * time.Second
	for _, namespace := range tt.environments {
		w.rangeObservations = append(w.rangeObservations, deliverer.Observation{
			Environment: deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), Namespace: namespace}, Revision: "abc",
			Releases: []deliverer.Release{{Root: "web", Name: "web", Namespace: namespace, Revision: 2, Chart: "shop", ChartVersion: "1.2.0",
				Source: deliverer.ChartSource{Chart: shop, Version: "^1.2"}}}})
	}
	svc := service(w, s, false)
	for _, look := range tt.looks {
		svc.SetClock(func() time.Time { return now.Add(look.at) })
		w.events, w.newestCharts, w.chartsErr = nil, map[string]string{shop: look.newest}, look.err
		if err := svc.FollowRanges(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(w.events, look.want) {
			t.Errorf("look at %s: events = %q, want %q", look.at, w.events, look.want)
		}
	}
}

// TestFollowRanges looks at version ranges every 30 seconds, as the controller does: a version pushed into a range
// queues a delivery of each environment whose release has another at the next look, a chart is read once however many
// environments name it, nothing is queued while the newest version is the release's, and a registry that fails is
// read again only after its backoff, doubled for each failure in a row and at most the drift interval, a read that
// succeeds ending it.
func TestFollowRanges(t *testing.T) {
	read := "read the versions of " + shop + " in range ^1.2"
	queued := func(namespace string) string {
		return namespace + " at abc drifted: drift: release web: chart shop 1.3.0 is the newest in its range, the release has 1.2.0 (a release drifted)"
	}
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

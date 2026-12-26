package issues_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

// orderFixture is epicsFixture with ACME-9 and ACME-10, about website, in ACME-4 too, which then holds ACME-6, 7, 9 and
// 10, and ACME-7 is the one that Wren doesn't read.
func orderFixture(t *testing.T) (f *fixture, rae, wren issues.Viewer) {
	t.Helper()
	f, rae, wren = epicsFixture(t)
	for _, title := range []string{"Sign up", "Sign out"} {
		f.create(t, f.olivia, issues.Input{Title: title, EpicNumber: 4, RepositoryID: f.website.ID})
	}
	return f, rae, wren
}

func (f *fixture) listed(t *testing.T, v issues.Viewer, req issues.ListRequest) []int {
	t.Helper()
	page, err := f.service.List(context.Background(), v, f.acme.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	return numbersOf(page.Issues)
}

func TestPlace(t *testing.T) {
	t.Parallel()
	before := func(number int) issues.Place { return issues.Place{BeforeNumber: number} }
	after := func(number int) issues.Place { return issues.Place{AfterNumber: number} }
	refusal := func(code string) error { return &orgs.ValidationError{Code: code} }
	asMax := func(f *fixture, _, _ issues.Viewer) issues.Viewer { return f.max }
	wren := func(_ *fixture, _, wren issues.Viewer) issues.Viewer { return wren }
	rae := func(_ *fixture, rae, _ issues.Viewer) issues.Viewer { return rae }
	for _, tc := range []struct {
		name         string
		viewer       func(f *fixture, rae, wren issues.Viewer) issues.Viewer
		epic, number int
		place        issues.Place
		want         []int
		err          error
	}{
		{"up, before another", asMax, 4, 9, before(6), []int{9, 6, 7, 10}, nil},
		{"down, before another", asMax, 4, 6, before(10), []int{7, 9, 6, 10}, nil},
		{"up, after another", asMax, 4, 10, after(6), []int{6, 10, 7, 9}, nil},
		{"last", asMax, 4, 6, after(10), []int{7, 9, 10, 6}, nil},
		{"where it stands", asMax, 4, 9, before(10), []int{6, 7, 9, 10}, nil},
		{"beside itself", asMax, 4, 6, before(6), []int{6, 7, 9, 10}, nil},
		{"by who doesn't read them all", wren, 4, 9, after(6), []int{6, 9, 7, 10}, nil},
		{"beside one they don't read", wren, 4, 9, before(7), nil, issues.ErrNotFound},
		{"one they don't read", wren, 4, 7, before(6), nil, issues.ErrNotFound},
		{"in an epic they don't read", asMax, 5, 8, before(8), nil, issues.ErrNotFound},
		{"by who writes no issue", rae, 4, 9, before(6), nil, auth.ErrForbidden},
		{"by an outsider", func(f *fixture, _, _ issues.Viewer) issues.Viewer { return f.nia }, 4, 9, before(6), nil, auth.ErrForbidden},
		{"beside nothing", asMax, 4, 9, issues.Place{}, nil, refusal("place.invalid")},
		{"between two", asMax, 4, 9, issues.Place{BeforeNumber: 6, AfterNumber: 7}, nil, refusal("place.invalid")},
		{"in no epic", asMax, 6, 9, before(10), nil, refusal("epic.invalid")},
		{"an issue of another epic", asMax, 4, 8, before(6), nil, refusal("place.outside_epic")},
		{"beside an issue of another epic", asMax, 4, 6, after(8), nil, refusal("place.outside_epic")},
		{"beside the epic itself", asMax, 4, 6, after(4), nil, refusal("place.outside_epic")},
		{"an issue that isn't", asMax, 4, 42, before(6), nil, issues.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, rae, wren := orderFixture(t)
			err := f.service.Place(context.Background(), tc.viewer(f, rae, wren), f.acme.ID, tc.epic, tc.number, tc.place)
			if failed(t, "Place", err, tc.err) {
				return
			}
			if got := f.listed(t, f.olivia, issues.ListRequest{EpicNumber: ptr(4)}); !slices.Equal(got, tc.want) {
				t.Errorf("the epic lists %v, want %v", got, tc.want)
			}
		})
	}
}

// TestListAnEpic lists an epic's issues once ACME-10 was placed first: in that order until a sort is asked for.
func TestListAnEpic(t *testing.T) {
	t.Parallel()
	f, rae, _ := orderFixture(t)
	if err := f.service.Place(context.Background(), f.max, f.acme.ID, 4, 10, issues.Place{BeforeNumber: 6}); err != nil {
		t.Fatal(err)
	}
	byStatus := &[]issues.Property{issues.PropertyStatus}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		req    issues.ListRequest
		want   []int
	}{
		{"in the epic's order", f.olivia, issues.ListRequest{EpicNumber: ptr(4)}, []int{10, 6, 7, 9}},
		{"within the groups", f.olivia, issues.ListRequest{EpicNumber: ptr(4), GroupBy: byStatus}, []int{10, 9, 7, 6}},
		{"sorted", f.olivia, issues.ListRequest{EpicNumber: ptr(4), Sort: &[]issues.SortKey{{Property: issues.PropertyIdentifier}}}, []int{6, 7, 9, 10}},
		{"in a view without a sort", f.olivia, issues.ListRequest{EpicNumber: ptr(4), View: "all"}, []int{10, 9, 7, 6}},
		{"by who doesn't read them all", rae, issues.ListRequest{EpicNumber: ptr(4)}, []int{10, 6, 9}},
		{"of an epic they don't read", rae, issues.ListRequest{EpicNumber: ptr(5)}, []int{}},
		{"of an issue", f.olivia, issues.ListRequest{EpicNumber: ptr(6)}, []int{}},
		{"of nothing", f.olivia, issues.ListRequest{EpicNumber: ptr(42)}, []int{}},
		{"of number 0", f.olivia, issues.ListRequest{EpicNumber: ptr(0)}, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := f.listed(t, tc.viewer, tc.req); !slices.Equal(got, tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
			tc.req.Sort = nil
			if groups, err := f.service.Groups(context.Background(), tc.viewer, f.acme.ID, tc.req); err != nil || groups.Count != len(tc.want) {
				t.Errorf("Groups counts %d, %v; want %d", groups.Count, err, len(tc.want))
			}
		})
	}
}

func TestPlaceFails(t *testing.T) {
	t.Parallel()
	f, _, _ := orderFixture(t)
	f.store.Fail = errors.New("the database is gone")
	if err := f.service.Place(context.Background(), f.max, f.acme.ID, 4, 9, issues.Place{BeforeNumber: 6}); !errors.Is(err, f.store.Fail) {
		t.Errorf("Place = %v, want the store's failure", err)
	}
}

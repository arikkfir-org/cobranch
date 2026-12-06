package postgres

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/repos"
)

// homePaths names entries, organization/repository, in their order.
func homePaths(entries []repos.HomeEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.OrganizationSlug+"/"+e.Slug)
	}
	return out
}

// addFruit gives Globex three more public repositories, and answers their IDs by slug: apple and banana pushed to at
// pushedAt, and cherry never.
func (f *visitorsFixture) addFruit(t *testing.T, pushedAt time.Time) map[string]uuid.UUID {
	t.Helper()
	added := map[string]uuid.UUID{"apple": uuid.New(), "banana": uuid.New(), "cherry": uuid.New()}
	for slug, id := range added {
		f.exec(t, `INSERT INTO repositories (id, org_id, slug, name, description) VALUES ($1, $2, $3, $3, 'A fruit.')`, id, f.globex, slug)
		f.grant(t, rolePublicReader, "repository", id)
		if slug != "cherry" {
			f.exec(t, `INSERT INTO pushes (id, org_id, repo_id, transport, ref_updates, received_at, committed_at)
				VALUES ($1, $2, $3, 'https', '[]', $4, $4)`, uuid.New(), f.globex, id, pushedAt)
		}
	}
	return added
}

// TestRepoStorePublicEntries checks the home's one read across organizations: it lists a repository only while it and
// its organization are public, the installation allows public access, the organization isn't being deleted and
// somebody pushed to it (apple and banana a day after ledger, cherry never); newest push first, then by slugs, a page after a cursor; and no column but the home's. Its
// steps share the fixture, each building on the one before, so they run in order.
func TestRepoStorePublicEntries(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := t.Context()
	store := &RepoStore{db: f.db}
	pushedAt := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Microsecond)
	added := f.addFruit(t, pushedAt)
	apple := repos.HomeEntry{RepoID: added["apple"], OrganizationSlug: "globex", OrganizationName: "Globex", Slug: "apple", Name: "apple",
		Description: "A fruit.", Visibility: repos.VisibilityPublic, PushedAt: pushedAt}
	appleCursor, bananaCursor := apple.Cursor(), repos.HomeCursor{PushedAt: &pushedAt, OrganizationSlug: "globex", Slug: "banana"}
	steps := []struct {
		name    string
		before  func()
		without []uuid.UUID
		after   *repos.HomeCursor
		limit   int
		want    []string
	}{
		{name: "public repositories of public organizations that were pushed to: not private vault, Acme's website nor cherry",
			limit: 10, want: []string{"globex/apple", "globex/banana", "globex/ledger"}},
		{name: "at most the limit", limit: 2, want: []string{"globex/apple", "globex/banana"}},
		{name: "after one of two pushed to at one moment", after: &appleCursor, limit: 10, want: []string{"globex/banana", "globex/ledger"}},
		{name: "after the last of that moment", after: &bananaCursor, limit: 10, want: []string{"globex/ledger"}},
		{name: "after one never pushed to, which it never lists", after: &repos.HomeCursor{OrganizationSlug: "globex", Slug: "cherry"}, limit: 10},
		{name: "without the viewer's own", without: []uuid.UUID{added["apple"], f.ledger}, limit: 10, want: []string{"globex/banana"}},
		{name: "a repository turned private", before: func() {
			f.exec(t, `DELETE FROM grants WHERE principal_id = '00000000-0000-7000-8000-000000000001' AND scope_id = $1`, added["banana"])
		}, limit: 10, want: []string{"globex/apple", "globex/ledger"}},
		{name: "an organization being deleted", before: func() { f.exec(t, `UPDATE organizations SET deleting_at = now() WHERE id = $1`, f.globex) }, limit: 10},
		{name: "live again", before: func() { f.exec(t, `UPDATE organizations SET deleting_at = NULL WHERE id = $1`, f.globex) },
			limit: 10, want: []string{"globex/apple", "globex/ledger"}},
		{name: "the installation forbids public access", before: func() { f.allow(t, "forbidden") }, limit: 10},
	}
	for _, tt := range steps {
		if tt.before != nil {
			tt.before()
		}
		got, err := store.PublicEntries(ctx, tt.without, tt.after, tt.limit)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if !slices.Equal(homePaths(got), tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, homePaths(got), tt.want)
		}
		if len(got) == 0 || got[0].Slug != "apple" {
			continue
		}
		if first := got[0]; first.PushedAt.Equal(apple.PushedAt) {
			first.PushedAt = apple.PushedAt // the same moment, whatever zone the driver read it in
			if first != apple {
				t.Errorf("%s: apple = %+v, want %+v", tt.name, first, apple)
			}
		} else {
			t.Errorf("%s: apple pushed at %s, want %s", tt.name, first.PushedAt, apple.PushedAt)
		}
	}
}

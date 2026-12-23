package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// activityLine says what a is as "kind by repo: what", naming its actor from who.
func activityLine(a code.Activity, who map[uuid.UUID]string) string {
	line := fmt.Sprintf("%s by %s in %s", a.Kind, who[a.Actor.ID], a.Repo)
	if a.Actor.App.Name != "" {
		line = fmt.Sprintf("%s by %s via %s in %s", a.Kind, who[a.Actor.ID], a.Actor.App.Name, a.Repo)
	}
	switch a.Kind {
	case code.ActivityPushed:
		for _, u := range a.Refs {
			line += " " + strings.TrimPrefix(u.Name, "refs/heads/") + "@" + u.New[:1]
		}
		line += fmt.Sprintf(" (%d commits)", a.CommitCount)
	case code.ActivityMerged:
		for _, h := range a.MergedHeads {
			line += " " + h.Branch + "@" + h.SHA[:1]
		}
	case code.ActivityReviewed:
		line += fmt.Sprintf(" %s %s on %q", a.Review, a.SHA[:1], a.Branch)
	case code.ActivityDelivered:
		line += fmt.Sprintf(" #%d %s %s to %s: %s", a.Delivery.Number, a.Delivery.Kind, a.SHA[:1], a.Delivery.Environment, a.Delivery.State)
	case code.ActivityMirrorDrifted:
		line += fmt.Sprintf(" %s: %d refs, %s", a.Mirror.URL, a.Mirror.DriftedRefCount, a.Mirror.SyncResult)
	case code.ActivityMirrorFailed:
		line += fmt.Sprintf(" %s: %s", a.Mirror.URL, a.Mirror.Reason)
	case code.ActivityCreated:
	}
	return line
}

// seedActivity gives f's website, beside its pushes, a review Max submits through an app he let act as him, a merge
// into main and two deliveries that ended, the second applying a render again, and names who acted in it by their IDs.
func seedActivity(t *testing.T, f *jobsFixture) map[uuid.UUID]string {
	t.Helper()
	ctx := context.Background()
	repo := f.website.ID
	production, preview := f.pushTwoDeliveries(t)
	app := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: f.max, Kind: auth.KindUser}}, Credential: auth.Credential{
		Kind: auth.CredentialOAuth, PrincipalID: f.max, OAuth: auth.OAuthGrant{Client: auth.OAuthClient{ID: "https://claude.ai/oauth/mcp-oauth-client-metadata", Name: "Claude"}}}}
	if _, err := f.c.SubmitReview(auth.WithViewer(ctx, app), f.max, repo, shaB, code.ReviewInput{State: code.ReviewApproved}); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, f.pool, "UPDATE deliveries SET state = 'succeeded', ended_at = now() WHERE repo_id = $1 AND number = 1", repo)
	exec(ctx, t, f.pool, "UPDATE deliveries SET kind = 'resync', state = 'succeeded', ended_at = now() WHERE repo_id = $1 AND number = 2", repo)
	merge := pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
	merge.Brought = []git.Brought{{Branch: "main", Heads: []git.Head{{Branch: "feature/login", SHA: shaB}}}}
	f.push(t, merge)
	return map[uuid.UUID]string{f.olivia: "Olivia", f.max: "Max", f.nia: "Nia", production.Target.ID: "production", preview.Target.ID: "previews"}
}

// TestCodeStoreActivity checks that an organization's activity lists, newest first, its repositories' creation, pushes,
// merges, reviews and the deliveries that ended, but those that applied a render again, as their target; only in the
// repositories asked for, a page at a time.
func TestCodeStoreActivity(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	who := seedActivity(t, f)
	all := []string{
		"merged by Olivia in website feature/login@b",
		"delivered by production in website #1 deliver a to main: succeeded",
		`reviewed by Max via Claude in website approved b on "feature/login"`,
		"pushed by Nia in website feature/login@b (1 commits)",
		"pushed by Olivia in website main@a (1 commits)",
		"created by Olivia in secret",
		"created by Olivia in website",
	}
	both := []uuid.UUID{f.website.ID, f.secret.ID}
	full, err := f.c.Activity(ctx, f.acme.ID, both, code.ActivityCursor{}, 100)
	if err != nil || len(full) != len(all) {
		t.Fatalf("Activity() = %d, %v, want %d", len(full), err, len(all))
	}
	tests := []struct {
		name   string
		repos  []uuid.UUID
		before code.ActivityCursor
		limit  int
		want   []string
	}{
		{name: "everything, newest first", repos: both, limit: 100, want: all},
		{name: "a page", repos: both, limit: 2, want: all[:2]},
		{name: "the next page", repos: both, before: code.ActivityCursor{At: full[1].At, ID: full[1].ID}, limit: 3, want: all[2:5]},
		{name: "only the repositories asked for", repos: []uuid.UUID{f.secret.ID}, limit: 100, want: all[5:6]},
		{name: "no repositories", limit: 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.c.Activity(ctx, f.acme.ID, tt.repos, tt.before, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, a := range got {
				lines = append(lines, activityLine(a, who))
				if a.Actor.DisplayName == "" || a.Actor.Kind == "" || a.At.IsZero() {
					t.Errorf("Activity() %s acted by %+v at %v, want a named actor of a kind, and a time", a.Kind, a.Actor, a.At)
				}
			}
			if !slices.Equal(lines, tt.want) {
				t.Errorf("Activity() =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
	if other, err := f.c.Activity(ctx, uuid.New(), both, code.ActivityCursor{}, 100); err != nil || len(other) != 0 {
		t.Errorf("another organization's Activity() = %v, %v, want none", other, err)
	}
}

// TestCodeStoreActivityOfMirrors checks that an organization's activity lists a mirror's drift, repaired, waiting or
// failed to repair, and its failure, by the mirror and in its repository, and leaves out the syncs that only pushed.
func TestCodeStoreActivityOfMirrors(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	mirror, remoteURL := uuid.New(), "https://git.example.com/acme/website.git"
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, created_at, org_id) VALUES ($1, 'mirror', 'git.example.com/acme/website.git', now(), $2)",
		mirror, f.acme.ID)
	events := []struct{ kind, details string }{
		{"mirror.synced", `"createdCount": 3`},
		{"mirror.drifted", `"refCount": 2, "repaired": true, "paused": false`},
		{"mirror.drifted", `"refCount": 1, "repaired": false, "paused": true`},
		{"mirror.drifted", `"refCount": 3, "repaired": false, "paused": false`},
		{"mirror.failed", `"reason": "The remote hung up."`},
	}
	for i, e := range events {
		exec(ctx, t, f.pool, "INSERT INTO events (at, actor_id, kind, subject_id, details, org_id) VALUES (now() + make_interval(mins => $1), $2, $3, $4, $5::jsonb, $6)",
			i+1, mirror, e.kind, uuid.New(), fmt.Sprintf(`{"repo": %q, "url": %q, %s}`, f.website.ID, remoteURL, e.details), f.acme.ID)
	}
	who := map[uuid.UUID]string{mirror: "the mirror"}
	tests := []struct {
		name  string
		repos []uuid.UUID
		want  []string
	}{
		{name: "in the mirror's repository, newest first", repos: []uuid.UUID{f.website.ID}, want: []string{
			"mirror_failed by the mirror in website " + remoteURL + ": The remote hung up.",
			"mirror_drifted by the mirror in website " + remoteURL + ": 3 refs, failed",
			"mirror_drifted by the mirror in website " + remoteURL + ": 1 refs, waiting",
			"mirror_drifted by the mirror in website " + remoteURL + ": 2 refs, synced",
		}},
		{name: "not in another repository", repos: []uuid.UUID{f.secret.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.c.Activity(ctx, f.acme.ID, tt.repos, code.ActivityCursor{}, 100)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, a := range got {
				if a.Mirror == nil {
					continue
				}
				lines = append(lines, activityLine(a, who))
				if a.Actor.Kind != "mirror" || a.Actor.DisplayName == "" {
					t.Errorf("Activity() %s acted by %+v, want the mirror", a.Kind, a.Actor)
				}
			}
			if !slices.Equal(lines, tt.want) {
				t.Errorf("Activity() =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

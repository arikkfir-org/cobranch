package rest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// activityID is the ID of website's activity numbered n.
func activityID(n int) uuid.UUID {
	return uuid.MustParse("00000000-0000-7000-8000-00000000a00" + strconv.Itoa(n))
}

// restoredID is the ID of the archived branch the push of website's activity restored.
var restoredID = uuid.MustParse("00000000-0000-4000-8000-0000000000ad")

// websiteActivity is what happened in website, oldest first, a minute apart: Olivia restored archived branch
// feature/login, then merged it, then a target delivered main, then Max reviewed feature's head.
func websiteActivity(f *orgFixture) []code.Activity {
	olivia := code.Actor{ID: f.olivia.User.ID, DisplayName: "Olivia", Kind: "user"}
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes) * time.Minute) }
	return []code.Activity{
		{ID: activityID(1), At: at(1), Kind: code.ActivityPushed, Actor: olivia, RepoID: f.website.ID, Repo: "website", CommitCount: 2,
			Refs: []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaOf("c")}}, RestoredBranchID: restoredID},
		{ID: activityID(2), At: at(2), Kind: code.ActivityMerged, Actor: olivia, RepoID: f.website.ID, Repo: "website", CommitCount: 0,
			Refs:        []git.RefUpdate{{Name: "refs/heads/main", Old: shaOf("b"), New: shaOf("c")}},
			MergedHeads: []git.Head{{Branch: "feature/login", SHA: shaOf("c")}}},
		{ID: activityID(3), At: at(3), Kind: code.ActivityDelivered, Actor: code.Actor{ID: uuid.New(), DisplayName: "production", Kind: "target"},
			RepoID: f.website.ID, Repo: "website", SHA: shaOf("c"),
			Delivery: &code.ActivityDelivery{Number: 4, Kind: code.DeliverCommit, Environment: "main", State: code.DeliverySucceeded}},
		{ID: activityID(4), At: at(4), Kind: code.ActivityReviewed, Actor: code.Actor{ID: f.max.User.ID, DisplayName: "Max", Kind: "user"},
			RepoID: f.website.ID, Repo: "website", SHA: shaOf("d"), Review: code.ReviewApproved, Branch: "feature"},
	}
}

func wantActivity(want ...string) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		var got []string
		for _, a := range decode[struct{ Activity []Activity }](t, body).Activity {
			got = append(got, string(a.Kind))
		}
		if !slices.Equal(got, want) {
			t.Errorf("activity = %v, want %v", got, want)
		}
	}
}

func TestOrganizationActivity(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list, newest first, with what each kind names", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/activity"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				wantActivity("reviewed", "delivered", "merged", "pushed")(t, f, body)
				list := decode[struct{ Activity []Activity }](t, body).Activity
				reviewed, delivered, merged, pushed := list[0], list[1], list[2], list[3]
				if reviewed.Actor.Id != f.max.User.ID || reviewed.Actor.Kind != "user" || reviewed.Repository != "website" || reviewed.Sha == nil ||
					*reviewed.Sha != shaOf("d") || reviewed.ReviewState == nil || *reviewed.ReviewState != "approved" || reviewed.Branch == nil ||
					*reviewed.Branch != "feature" || reviewed.Refs != nil || reviewed.Delivery != nil {
					t.Errorf("a review = %+v", reviewed)
				}
				if d := delivered.Delivery; d == nil || d.Number != 4 || d.Kind != "deliver" || orEmpty(d.EnvironmentBranch) != "main" || d.State != "succeeded" ||
					delivered.Actor.DisplayName != "production" || delivered.Actor.Kind != "target" || delivered.Sha == nil || *delivered.Sha != shaOf("c") {
					t.Errorf("a delivery = %+v", delivered)
				}
				if merged.MergedHeads == nil || len(*merged.MergedHeads) != 1 || (*merged.MergedHeads)[0].Branch != "feature/login" || merged.Refs == nil ||
					(*merged.Refs)[0].Name != "refs/heads/main" || merged.RestoredBranchID != nil {
					t.Errorf("a merge = %+v", merged)
				}
				if pushed.Refs == nil || len(*pushed.Refs) != 1 || (*pushed.Refs)[0].OldSHA != git.ZeroSHA || pushed.Commits == nil || *pushed.Commits != 2 ||
					pushed.MergedHeads != nil || pushed.ReviewState != nil || !pushed.At.Equal(now.Add(time.Minute)) || pushed.RestoredBranchID == nil ||
					*pushed.RestoredBranchID != restoredID {
					t.Errorf("a push = %+v", pushed)
				}
			}},
		{name: "list a page", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/activity?limit=2"), wantStatus: 200,
			check:      wantActivity("reviewed", "delivered"),
			wantHeader: http.Header{"Link": {`<?cursor=` + strconv.FormatInt(now.Add(3*time.Minute).UnixMicro(), 10) + "." + activityID(3).String() + `&limit=2>; rel="next"`}}},
		{name: "list the next page", viewer: olivia, method: "GET", wantStatus: 200, check: wantActivity("merged", "pushed"),
			path: fixed("/v1/orgs/acme/activity?limit=2&cursor=" + strconv.FormatInt(now.Add(3*time.Minute).UnixMicro(), 10) + "." + activityID(3).String())},
		{name: "list leaves out repositories the viewer doesn't read", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/activity"), wantStatus: 200,
			check: wantActivity()},
		{name: "list from a bad cursor", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/activity?cursor=x"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "list from a cursor without an ID", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/activity?cursor=12.x"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "list too long a page", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/activity?limit=101"), wantStatus: 400},
		{name: "list as an outsider", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/activity"), wantStatus: 404, wantCode: "organization.not_found"},
	})
}

func TestOrganizationAttention(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list the branches that need the viewer", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/attention"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				var got []string
				for _, b := range decode[struct{ Branches []AttentionBranch }](t, body).Branches {
					got = append(got, string(b.Need)+" "+b.Repository+" "+b.Branch.Name)
					if b.Branch.Status == nil || b.Branch.Commit == nil {
						t.Errorf("branch %s = %+v, want its status and head commit", b.Branch.Name, b.Branch)
					}
				}
				if want := []string{"fix website feature", "watch website feature/login"}; !slices.Equal(got, want) {
					t.Errorf("attention = %q, want %q", got, want)
				}
			}},
		{name: "list as one who reads no repository", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/attention"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Branches []AttentionBranch }](t, body).Branches; len(got) != 0 {
					t.Errorf("attention = %+v, want none", got)
				}
			}},
		{name: "list as an outsider", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/attention"), wantStatus: 404, wantCode: "organization.not_found"},
	})
}

// TestActivityOfMirrors checks that a mirror's drift shows its count and how the sync that found it ended, and its
// failure its reason, each with the mirror's remote and nothing of the other.
func TestActivityOfMirrors(t *testing.T) {
	t.Parallel()
	mirror := code.Actor{ID: uuid.New(), DisplayName: "git.example.com/acme/website.git", Kind: "mirror"}
	remoteURL := "https://git.example.com/acme/website.git"
	tests := []struct {
		name string
		give code.Activity
		want string
	}{
		{name: "a drift repaired", give: code.Activity{Kind: code.ActivityMirrorDrifted, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, DriftedRefCount: 2, SyncResult: mirrors.ResultSynced}},
			want: `{"driftedRefCount":2,"syncResult":"synced","url":"` + remoteURL + `"}`},
		{name: "a drift that waits", give: code.Activity{Kind: code.ActivityMirrorDrifted, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, DriftedRefCount: 1, SyncResult: mirrors.ResultWaiting}},
			want: `{"driftedRefCount":1,"syncResult":"waiting","url":"` + remoteURL + `"}`},
		{name: "a drift whose repair failed", give: code.Activity{Kind: code.ActivityMirrorDrifted, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, DriftedRefCount: 3, SyncResult: mirrors.ResultFailed}},
			want: `{"driftedRefCount":3,"syncResult":"failed","url":"` + remoteURL + `"}`},
		{name: "a failure", give: code.Activity{Kind: code.ActivityMirrorFailed, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, Reason: "The remote hung up."}},
			want: `{"reason":"The remote hung up.","url":"` + remoteURL + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := activity(tt.give)
			encoded, err := json.Marshal(got.Mirror)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tt.want || string(got.Kind) != string(tt.give.Kind) || got.Actor.Kind != "mirror" || got.Delivery != nil || got.Refs != nil {
				t.Errorf("activity() = %s of kind %s by %+v, want %s", encoded, got.Kind, got.Actor, tt.want)
			}
		})
	}
}

// TestActivityOfBranches checks that an archived branch deleted for good shows the name and head it had, and a review
// its commit and the live branch whose head it is, if any.
func TestActivityOfBranches(t *testing.T) {
	t.Parallel()
	maxActor := code.Actor{ID: uuid.New(), DisplayName: "Max", Kind: "user"}
	tests := []struct {
		name string
		give code.Activity
		want string
	}{
		{name: "an archived branch deleted for good", give: code.Activity{Kind: code.ActivityBranchDeleted, Actor: maxActor, Repo: "website",
			Branch: "fix/one", SHA: shaOf("a")}, want: `{"branch":"fix/one","reviewState":null,"sha":"` + shaOf("a") + `"}`},
		{name: "a review of a live branch's head", give: code.Activity{Kind: code.ActivityReviewed, Actor: maxActor, Repo: "website",
			Review: code.ReviewApproved, Branch: "feature", SHA: shaOf("b")}, want: `{"branch":"feature","reviewState":"approved","sha":"` + shaOf("b") + `"}`},
		{name: "a review of a commit no live branch is at", give: code.Activity{Kind: code.ActivityReviewed, Actor: maxActor, Repo: "website",
			Review: code.ReviewApproved, SHA: shaOf("c")}, want: `{"branch":null,"reviewState":"approved","sha":"` + shaOf("c") + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := activity(tt.give)
			encoded, err := json.Marshal(map[string]any{"sha": got.Sha, "branch": got.Branch, "reviewState": got.ReviewState})
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tt.want || string(got.Kind) != string(tt.give.Kind) || got.Delivery != nil || got.Refs != nil || got.Mirror != nil {
				t.Errorf("activity() = %s of kind %s, want %s", encoded, got.Kind, tt.want)
			}
		})
	}
}

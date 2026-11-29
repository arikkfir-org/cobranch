package graphql

import (
	"encoding/json"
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

// activityCursorOf is the cursor of website's activity numbered n, a minute after now for each.
func activityCursorOf(n int) string {
	return strconv.FormatInt(now.Add(time.Duration(n)*time.Minute).UnixMicro(), 10) + "." + activityID(n).String()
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
		{ID: activityID(2), At: at(2), Kind: code.ActivityMerged, Actor: olivia, RepoID: f.website.ID, Repo: "website",
			Refs:        []git.RefUpdate{{Name: "refs/heads/main", Old: shaOf("b"), New: shaOf("c")}},
			MergedHeads: []git.Head{{Branch: "feature/login", SHA: shaOf("c")}}},
		{ID: activityID(3), At: at(3), Kind: code.ActivityDelivered, Actor: code.Actor{ID: uuid.New(), DisplayName: "production", Kind: "target"},
			RepoID: f.website.ID, Repo: "website", SHA: shaOf("c"),
			Delivery: &code.ActivityDelivery{Number: 4, Kind: code.DeliverCommit, Environment: "main", State: code.DeliverySucceeded}},
		{ID: activityID(4), At: at(4), Kind: code.ActivityReviewed, Actor: code.Actor{ID: f.max.User.ID, DisplayName: "Max", Kind: "user"},
			RepoID: f.website.ID, Repo: "website", SHA: shaOf("d"), Review: code.ReviewApproved, Branch: "feature"},
	}
}

func TestOrganizationActivity(t *testing.T) {
	fields := `activity(first: 4) { activity { kind actor { displayName kind } repository refs { name } commits mergedHeads { branch } sha reviewState branch ` +
		`delivery { number kind environmentBranch state } restoredBranchID } nextCursor }`
	runOrgCases(t, []orgCase{
		{name: "activity, newest first, with what each kind names", viewer: olivia, document: ofAcme(fields), want: []string{
			`{"kind":"REVIEWED","actor":{"displayName":"Max","kind":"user"},"repository":"website","refs":null,"commits":null,"mergedHeads":null,"sha":"` +
				shaOf("d") + `","reviewState":"APPROVED","branch":"feature","delivery":null,"restoredBranchID":null}`,
			`{"kind":"DELIVERED","actor":{"displayName":"production","kind":"target"},"repository":"website","refs":null,"commits":null,"mergedHeads":null,"sha":"` +
				shaOf("c") + `","reviewState":null,"branch":null,"delivery":{"number":4,"kind":"DELIVER","environmentBranch":"main","state":"SUCCEEDED"},"restoredBranchID":null}`,
			`{"kind":"MERGED","actor":{"displayName":"Olivia","kind":"user"},"repository":"website","refs":[{"name":"refs/heads/main"}],"commits":0,"mergedHeads":[{"branch":"feature/login"}]`,
			`{"kind":"PUSHED","actor":{"displayName":"Olivia","kind":"user"},"repository":"website","refs":[{"name":"refs/heads/feature/login"}],"commits":2,"mergedHeads":null`,
			`"branch":null,"delivery":null,"restoredBranchID":"` + restoredID.String() + `"}`, `"branch":null,"delivery":null,"restoredBranchID":null}`,
			`"nextCursor":null`}},
		{name: "a page", viewer: olivia, document: ofAcme(`activity(first: 2) { activity { kind } nextCursor }`),
			want: []string{`"activity":[{"kind":"REVIEWED"},{"kind":"DELIVERED"}],"nextCursor":"` + activityCursorOf(3) + `"`}},
		{name: "the next page", viewer: olivia, document: ofAcme(`activity(first: 2, after: "` + activityCursorOf(3) + `") { activity { kind } nextCursor }`),
			want: []string{`"activity":[{"kind":"MERGED"},{"kind":"PUSHED"}],"nextCursor":null`}},
		{name: "activity in repositories the viewer reads", viewer: maxim, document: ofAcme(`activity { activity { kind } }`), want: []string{`"activity":[]`}},
		{name: "activity from a bad cursor", viewer: olivia, document: ofAcme(`activity(after: "x") { activity { kind } }`), wantCode: "BAD_USER_INPUT", wantReason: "cursor.invalid"},
		{name: "activity past a page", viewer: olivia, document: ofAcme(`activity(first: 101) { activity { kind } }`), wantCode: "BAD_USER_INPUT", wantReason: "limit.invalid"},
	})
}

func TestOrganizationAttention(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the branches that need the viewer", viewer: olivia, document: ofAcme(`attention { repository need branch { name status commit { sha } } }`),
			want: []string{`"attention":[{"repository":"website","need":"FIX","branch":{"name":"feature","status":"BLOCKED","commit":{"sha":"` + shaOf("d") + `"}}},` +
				`{"repository":"website","need":"WATCH","branch":{"name":"feature/login","status":"PROCESSING","commit":{"sha":"` + shaOf("c") + `"}}}]`}},
		{name: "none for one who reads no repository", viewer: maxim, document: ofAcme(`attention { need }`), want: []string{`"attention":[]`}},
	})
}

// TestActivityOfMirrors checks that a mirror's drift shows its count and how the sync that found it ended, and its
// failure its reason, each with the mirror's remote and nothing of the other.
func TestActivityOfMirrors(t *testing.T) {
	t.Parallel()
	mirror := code.Actor{ID: uuid.New(), DisplayName: "git.example.com/acme/website.git", Kind: "mirror"}
	remoteURL := "https://git.example.com/acme/website.git"
	tests := []struct {
		name     string
		give     code.Activity
		wantKind ActivityKind
		want     string
	}{
		{name: "a drift repaired", give: code.Activity{Kind: code.ActivityMirrorDrifted, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, DriftedRefCount: 2, SyncResult: mirrors.ResultSynced}}, wantKind: ActivityKindMirrorDrifted,
			want: `{"url":"` + remoteURL + `","driftedRefCount":2,"syncResult":"SYNCED"}`},
		{name: "a drift that waits", give: code.Activity{Kind: code.ActivityMirrorDrifted, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, DriftedRefCount: 1, SyncResult: mirrors.ResultWaiting}}, wantKind: ActivityKindMirrorDrifted,
			want: `{"url":"` + remoteURL + `","driftedRefCount":1,"syncResult":"WAITING"}`},
		{name: "a drift whose repair failed", give: code.Activity{Kind: code.ActivityMirrorDrifted, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, DriftedRefCount: 3, SyncResult: mirrors.ResultFailed}}, wantKind: ActivityKindMirrorDrifted,
			want: `{"url":"` + remoteURL + `","driftedRefCount":3,"syncResult":"FAILED"}`},
		{name: "a failure", give: code.Activity{Kind: code.ActivityMirrorFailed, Actor: mirror, Repo: "website",
			Mirror: &code.ActivityMirror{URL: remoteURL, Reason: "The remote hung up."}}, wantKind: ActivityKindMirrorFailed,
			want: `{"url":"` + remoteURL + `","reason":"The remote hung up."}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := activity(tt.give)
			encoded, err := json.Marshal(got.Mirror)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tt.want || got.Kind != tt.wantKind || got.Actor.Kind != "mirror" || got.Delivery != nil || got.Refs != nil {
				t.Errorf("activity() = %s of kind %s by %+v, want %s of kind %s", encoded, got.Kind, got.Actor, tt.want, tt.wantKind)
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
		name     string
		give     code.Activity
		wantKind ActivityKind
		want     string
	}{
		{name: "an archived branch deleted for good", give: code.Activity{Kind: code.ActivityBranchDeleted, Actor: maxActor, Repo: "website",
			Branch: "fix/one", SHA: shaOf("a")}, wantKind: ActivityKindBranchDeleted,
			want: `{"branch":"fix/one","reviewState":null,"sha":"` + shaOf("a") + `"}`},
		{name: "a review of a live branch's head", give: code.Activity{Kind: code.ActivityReviewed, Actor: maxActor, Repo: "website",
			Review: code.ReviewApproved, Branch: "feature", SHA: shaOf("b")}, wantKind: ActivityKindReviewed,
			want: `{"branch":"feature","reviewState":"APPROVED","sha":"` + shaOf("b") + `"}`},
		{name: "a review of a commit no live branch is at", give: code.Activity{Kind: code.ActivityReviewed, Actor: maxActor, Repo: "website",
			Review: code.ReviewApproved, SHA: shaOf("c")}, wantKind: ActivityKindReviewed,
			want: `{"branch":null,"reviewState":"APPROVED","sha":"` + shaOf("c") + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := activity(tt.give)
			encoded, err := json.Marshal(map[string]any{"sha": got.Sha, "branch": got.Branch, "reviewState": got.ReviewState})
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tt.want || got.Kind != tt.wantKind || got.Delivery != nil || got.Refs != nil || got.Mirror != nil {
				t.Errorf("activity() = %s of kind %s, want %s of kind %s", encoded, got.Kind, tt.want, tt.wantKind)
			}
		})
	}
}

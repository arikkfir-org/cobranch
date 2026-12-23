package rest

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// The fixture's secret, Acme's own, and the mirror of website that uses it.
var (
	mirrorToken = uuid.MustParse("00000000-0000-7000-8000-00000000aa01")
	originID    = uuid.MustParse("00000000-0000-7000-8000-00000000aa02")
)

const originPath = "/v1/orgs/acme/repos/website/mirrors/00000000-0000-7000-8000-00000000aa02"

// withMirror adds Acme's secret mirrorToken and website's mirror origin, which may read it, at version 3, to the
// fixture, and makes Max a Reader of website.
func withMirror(f *orgFixture) {
	f.store.Secrets[mirrorToken] = [2]uuid.UUID{f.acme.ID}
	origin := mirrors.Mirror{ID: originID, OrgID: f.acme.ID, RepoID: f.website.ID, PrincipalID: uuid.New(), URL: "https://git.example.com/acme/website.git",
		Host: mirrors.HostGit, Username: "git", SecretID: mirrorToken, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair,
		State: mirrors.StateActive, Sync: mirrors.SyncFailed, SyncReason: "the remote refused the token", Protection: mirrors.ProtectionUnverified,
		Version: 3, CreatedBy: f.olivia.User.ID, CreatedAt: now, UpdatedAt: now, CheckedAt: now}
	f.mirrorStore.Add(origin)
	f.store.Grant(origin.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, mirrorToken)
	f.store.Grant(f.max.User.ID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
}

// mirrorsPath is where the fixture's repository keeps its mirrors.
const mirrorsPath = "/v1/orgs/acme/repos/website/mirrors"

// TestMirrorsAPIAdd adds mirrors to a repository.
func TestMirrorsAPIAdd(t *testing.T) {
	t.Parallel()
	newMirror := `{"url":"git@code.example.com:acme/website.git","secretID":"` + mirrorToken.String() + `","sshHostKey":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl code.example.com"}`
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath), body: newMirror, wantStatus: 201,
			wantHeader: http.Header{"Etag": []string{`"1"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[Mirror](t, body)
				if got.Url != "ssh://code.example.com/acme/website.git" || got.Username != "git" || !got.CredentialGranted || got.Host != MirrorHostGit ||
					got.RepositoryID != f.website.ID || got.OrgID != f.acme.ID || got.SecretID == nil || *got.SecretID != mirrorToken ||
					got.SshHostKey == nil || strings.Contains(*got.SshHostKey, "code.example.com") || got.State != MirrorStateActive ||
					got.Sync != MirrorSyncPending || got.Protection != Unverified || got.CreatedByID == nil || *got.CreatedByID != f.olivia.User.ID ||
					!got.PublicationCleared {
					t.Errorf("created %s", body)
				}
			}},
		{name: "add a public one, which waits for the check it starts", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath),
			body: `{"url":"https://code.example.com/w.git","secretID":"` + mirrorToken.String() + `","visibility":"public"}`, wantStatus: 201,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				if got := decode[Mirror](t, body); got.Visibility != MirrorVisibilityPublic || got.PublicationCleared || len(f.publicationStore.Checks) != 1 {
					t.Errorf("created %s, with checks %+v", body, f.publicationStore.Checks)
				}
			}},
		{name: "add one as a Reader", viewer: maxim, before: withMirror, method: "POST", path: fixed(mirrorsPath), body: newMirror, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "add one to a repository one can't read", viewer: maxim, method: "POST", path: fixed(mirrorsPath), body: newMirror, wantStatus: 404, wantCode: "repository.not_found"},
		{name: "add one from outside", viewer: nia, before: withMirror, method: "POST", path: fixed(mirrorsPath), body: newMirror, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "add one signed out", before: withMirror, method: "POST", path: fixed(mirrorsPath), body: newMirror, wantStatus: 401, wantCode: "auth.unauthenticated"},
		{name: "add one without a secret", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath), body: `{"url":"https://code.example.com/w.git"}`,
			wantStatus: 400, wantCode: "mirror.secret_required"},
		{name: "add one over cleartext HTTP", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath),
			body: `{"url":"http://code.example.com/w.git","secretID":"` + mirrorToken.String() + `"}`, wantStatus: 400, wantCode: "mirror.url_invalid"},
		{name: "add one on a remote the repository mirrors to", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath),
			body: `{"url":"https://git.example.com/acme/website.git","secretID":"` + mirrorToken.String() + `"}`, wantStatus: 409, wantCode: "mirror.url_taken"},
		{name: "add one more than a repository keeps", viewer: olivia, method: "POST", path: fixed(mirrorsPath),
			before: func(f *orgFixture) {
				withMirror(f)
				for i := 1; i < mirrors.MaxPerRepository; i++ {
					f.mirrorStore.Add(mirrors.Mirror{ID: uuid.New(), OrgID: f.acme.ID, RepoID: f.website.ID, URL: "https://git.example.com/" + uuid.NewString()})
				}
			},
			body: `{"url":"https://code.example.com/w.git","secretID":"` + mirrorToken.String() + `"}`, wantStatus: 409, wantCode: "mirror.too_many"},
		{name: "add one while the installation forbids mirrors", viewer: olivia, method: "POST", path: fixed(mirrorsPath),
			before: func(f *orgFixture) { withMirror(f); f.mirrorStore.Allowed = mirrors.Policy{Forbidden: true} }, body: newMirror,
			wantStatus: 403, wantCode: "mirror.forbidden"},
		{name: "add one on a host the installation doesn't allow", viewer: olivia, method: "POST", path: fixed(mirrorsPath),
			before: func(f *orgFixture) {
				withMirror(f)
				f.mirrorStore.Allowed = mirrors.Policy{Hosts: []string{"git.example.com"}}
			},
			body: `{"url":"https://code.example.com/w.git","secretID":"` + mirrorToken.String() + `"}`, wantStatus: 400, wantCode: "mirror.host_refused"},
	})
}

// TestMirrorsAPIRead lists a repository's mirrors and reads one.
func TestMirrorsAPIRead(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list them as a Reader", viewer: maxim, before: withMirror, method: "GET", path: fixed(mirrorsPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[MirrorList](t, body)
				if len(got.Mirrors) != 1 || got.Mirrors[0].Id != originID || !got.Mirrors[0].CredentialGranted || got.Mirrors[0].Sync != MirrorSyncFailed ||
					got.Mirrors[0].SyncReason == nil || *got.Mirrors[0].SyncReason != "the remote refused the token" || got.Mirrors[0].SyncedAt != nil ||
					got.Mirrors[0].CheckedAt == nil {
					t.Errorf("listed %s", body)
				}
			}},
		{name: "list a repository's without any", viewer: olivia, method: "GET", path: fixed(mirrorsPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := strings.TrimSpace(string(body)); got != `{"mirrors":[]}` {
					t.Errorf("listed %s", got)
				}
			}},
		{name: "list them from outside", viewer: nia, before: withMirror, method: "GET", path: fixed(mirrorsPath), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "read one", viewer: maxim, before: withMirror, method: "GET", path: fixed(originPath), wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"3"`}}},
		{name: "read one already held", viewer: maxim, before: withMirror, method: "GET", path: fixed(originPath), header: http.Header{"If-None-Match": []string{`"3"`}},
			wantStatus: 304, wantHeader: http.Header{"Etag": []string{`"3"`}}},
		{name: "read one that isn't there", viewer: olivia, before: withMirror, method: "GET", path: fixed("/v1/orgs/acme/repos/website/mirrors/" + uuid.NewString()),
			wantStatus: 404, wantCode: "mirror.not_found"},
	})
}

// TestMirrorsAPIChange changes a mirror and deletes it.
func TestMirrorsAPIChange(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "pause one", viewer: olivia, before: withMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"paused"}`, header: mergePatchAt(`"3"`),
			wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"4"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[Mirror](t, body)
				if got.State != MirrorStatePaused || got.Url != "https://git.example.com/acme/website.git" || !got.CredentialGranted ||
					got.UpdatedByID == nil || *got.UpdatedByID != f.olivia.User.ID {
					t.Errorf("changed %s", body)
				}
			}},
		{name: "aim one elsewhere", viewer: olivia, before: withMirror, method: "PATCH", path: fixed(originPath),
			body: `{"url":"https://elsewhere.example.com/w.git","username":"bot","onDrift":"pause"}`, header: mergePatchAt(`*`), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Mirror](t, body)
				if got.Url != "https://elsewhere.example.com/w.git" || got.Username != "bot" || got.OnDrift != MirrorOnDriftPause || got.Sync != MirrorSyncPending ||
					got.SyncReason != nil || !got.CredentialGranted {
					t.Errorf("changed %s", body)
				}
			}},
		{name: "change one without saying from what", viewer: olivia, before: withMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"paused"}`,
			header: mergePatch, wantStatus: 428, wantCode: "precondition.required"},
		{name: "change one from a version it no longer is", viewer: olivia, before: withMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"paused"}`,
			header: mergePatchAt(`"2"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "change one to a state that isn't one", viewer: olivia, before: withMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"deleting"}`,
			header: mergePatchAt(`"3"`), wantStatus: 400, wantCode: "mirror.state_invalid"},
		{name: "change one as a Reader", viewer: maxim, before: withMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"paused"}`,
			header: mergePatchAt(`"3"`), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "delete one", viewer: olivia, before: withMirror, method: "DELETE", path: fixed(originPath), header: ifMatchHeader(`"3"`), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if len(f.mirrorStore.Mirrors) != 0 {
					t.Errorf("after the deletion, the store keeps %+v", f.mirrorStore.Mirrors)
				}
			}},
		{name: "delete one without saying which version", viewer: olivia, before: withMirror, method: "DELETE", path: fixed(originPath), wantStatus: 428, wantCode: "precondition.required"},
		{name: "delete one as a Reader", viewer: maxim, before: withMirror, method: "DELETE", path: fixed(originPath), header: ifMatchHeader(`*`), wantStatus: 403, wantCode: "auth.forbidden"},
	})
}

// movesMain is the plan the fixture's waiting mirror waits on.
var movesMain = []mirrors.Command{{Ref: "refs/heads/main", Old: strings.Repeat("b", 40), New: strings.Repeat("a", 40)},
	{Ref: "refs/heads/next", Old: git.ZeroSHA, New: strings.Repeat("c", 40)}, {Ref: "refs/tags/v1", Old: strings.Repeat("d", 40), New: git.ZeroSHA}}

// withWaitingMirror is withMirror, with origin waiting on movesMain.
func withWaitingMirror(f *orgFixture) {
	withMirror(f)
	f.mirrorStore.Mirrors[0].State = mirrors.StateWaiting
	f.mirrorStore.Plans = map[uuid.UUID]mirrors.AwaitedPlan{originID: {ID: mirrors.PlanID(movesMain), Commands: movesMain, CheckedAt: now}}
}

// TestMirrorsAPISync reads a mirror's plan and makes mirrors due, confirming the plans waiting ones wait on.
func TestMirrorsAPISync(t *testing.T) {
	t.Parallel()
	planID := mirrors.PlanID(movesMain)
	runOrgCases(t, []orgCase{
		{name: "read the plan a waiting one waits on, as a Reader", viewer: maxim, before: withWaitingMirror, method: "GET", path: fixed(originPath + "/plan"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[MirrorPlan](t, body)
				if got.Id == nil || *got.Id != planID || got.CheckedAt == nil || len(got.Changes) != 3 || got.Changes[0].Action != Move ||
					got.Changes[1].Action != Create || got.Changes[1].FromSHA != nil || got.Changes[2].Action != Delete || got.Changes[2].ToSHA != nil {
					t.Errorf("the plan is %s", body)
				}
			}},
		{name: "read the plan of one that waits for none", viewer: maxim, before: withMirror, method: "GET", path: fixed(originPath + "/plan"), wantStatus: 200,
			wantHeader: http.Header{"Etag": []string{`"none"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := strings.TrimSpace(string(body)); got != `{"changes":[]}` {
					t.Errorf("the plan is %s", got)
				}
			}},
		{name: "read a plan already held", viewer: maxim, before: withMirror, method: "GET", path: fixed(originPath + "/plan"),
			header: http.Header{"If-None-Match": []string{`"none"`}}, wantStatus: 304},
		{name: "read the plan of one that isn't there", viewer: olivia, before: withMirror, method: "GET",
			path: fixed("/v1/orgs/acme/repos/website/mirrors/" + uuid.NewString() + "/plan"), wantStatus: 404, wantCode: "mirror.not_found"},
		{name: "confirm a waiting one's plan", viewer: olivia, before: withWaitingMirror, method: "POST", path: fixed(originPath + "/syncs"),
			body: `{"planID":"` + planID + `"}`, wantStatus: 202, wantHeader: http.Header{"Etag": []string{`"4"`}, "Location": []string{originPath}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Mirror](t, body); got.State != MirrorStateActive || got.Sync != MirrorSyncPending || got.SyncReason != nil {
					t.Errorf("synced %s", body)
				}
			}},
		{name: "confirm a plan it no longer waits on", viewer: olivia, before: withWaitingMirror, method: "POST", path: fixed(originPath + "/syncs"),
			body: `{"planID":"another"}`, wantStatus: 409, wantCode: "mirror.plan_changed"},
		{name: "sync a waiting one without its plan", viewer: olivia, before: withWaitingMirror, method: "POST", path: fixed(originPath + "/syncs"),
			wantStatus: 409, wantCode: "mirror.plan_unconfirmed"},
		{name: "resume a waiting one by its state", viewer: olivia, before: withWaitingMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"active"}`,
			header: mergePatchAt(`*`), wantStatus: 409, wantCode: "mirror.plan_unconfirmed"},
		{name: "sync one now", viewer: olivia, before: withMirror, method: "POST", path: fixed(originPath + "/syncs"), wantStatus: 202,
			wantHeader: http.Header{"Location": []string{originPath}}},
		{name: "sync a paused one", viewer: olivia, method: "POST", path: fixed(originPath + "/syncs"), wantStatus: 409, wantCode: "mirror.paused",
			before: func(f *orgFixture) {
				withMirror(f)
				f.mirrorStore.Mirrors[0].State = mirrors.StatePaused
			}},
		{name: "sync one as a Reader", viewer: maxim, before: withMirror, method: "POST", path: fixed(originPath + "/syncs"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "sync one being deleted", viewer: olivia, before: withDeletingMirror, method: "POST", path: fixed(originPath + "/syncs"), wantStatus: 409,
			wantCode: "mirror.deleting"},
		{name: "pause one being deleted", viewer: olivia, before: withDeletingMirror, method: "PATCH", path: fixed(originPath), body: `{"state":"paused"}`,
			header: mergePatchAt(`*`), wantStatus: 409, wantCode: "mirror.deleting"},
		{name: "read one being deleted", viewer: maxim, before: withDeletingMirror, method: "GET", path: fixed(originPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Mirror](t, body); got.State != MirrorStateDeleting {
					t.Errorf("the mirror is %s, want deleting", got.State)
				}
			}},
	})
}

// withDeletingMirror is withMirror, the mirror being deleted.
func withDeletingMirror(f *orgFixture) {
	withMirror(f)
	f.mirrorStore.Mirrors[0].State = mirrors.StateDeleting
}

// withHistory is withMirror, with a repair and the failure before it in the mirror's history.
func withHistory(f *orgFixture) {
	withMirror(f)
	f.mirrorStore.History = map[uuid.UUID][]mirrors.PastSync{originID: {
		{ID: uuid.MustParse("00000000-0000-7000-8000-00000000bb02"), Trigger: mirrors.TriggerReconcile, StartedAt: now, FinishedAt: now.Add(time.Second),
			Result: mirrors.ResultSynced, MovedCount: 1, DeletedCount: 1, Drift: []mirrors.Drift{
				{Ref: "refs/heads/main", Expected: strings.Repeat("a", 40), Found: strings.Repeat("f", 40)},
				{Ref: "refs/heads/stray", Expected: git.ZeroSHA, Found: strings.Repeat("e", 40)}}},
		{ID: uuid.MustParse("00000000-0000-7000-8000-00000000bb01"), Trigger: mirrors.TriggerPush, StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Hour),
			Result: mirrors.ResultFailed, Reason: "the remote refused the token"},
	}}
}

// TestMirrorsAPIHistory reads a mirror's history.
func TestMirrorsAPIHistory(t *testing.T) {
	t.Parallel()
	second := "?cursor=" + strconv.FormatInt(now.Add(time.Second).UnixMicro(), 10) + ".00000000-0000-7000-8000-00000000bb02&limit=1"
	runOrgCases(t, []orgCase{
		{name: "the first page, as a Reader", viewer: maxim, before: withHistory, method: "GET", path: fixed(originPath + "/syncs?limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": []string{`<` + second + `>; rel="next"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Syncs []MirrorPastSync }](t, body).Syncs
				if len(got) != 1 || got[0].Trigger != MirrorPastSyncTriggerReconcile || got[0].Result != MirrorPastSyncResultSynced || got[0].Reason != nil || got[0].MovedCount != 1 ||
					got[0].DeletedCount != 1 || len(got[0].Drift) != 2 || got[0].Drift[0].ExpectedSHA == nil || got[0].Drift[1].ExpectedSHA != nil ||
					got[0].Drift[1].FoundSHA == nil {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "the page its Link names", viewer: maxim, before: withHistory, method: "GET", path: fixed(originPath + "/syncs" + second), wantStatus: 200,
			wantHeader: http.Header{"Link": nil},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Syncs []MirrorPastSync }](t, body).Syncs
				if len(got) != 1 || got[0].Result != MirrorPastSyncResultFailed || got[0].Reason == nil || len(got[0].Drift) != 0 {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "a mirror with no history", viewer: maxim, before: withMirror, method: "GET", path: fixed(originPath + "/syncs"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := strings.TrimSpace(string(body)); got != `{"syncs":[]}` {
					t.Errorf("the page is %s", got)
				}
			}},
		{name: "a cursor that isn't one", viewer: maxim, before: withHistory, method: "GET", path: fixed(originPath + "/syncs?cursor=newest"), wantStatus: 400,
			wantCode: "cursor.invalid"},
		{name: "too large a page", viewer: maxim, before: withHistory, method: "GET", path: fixed(originPath + "/syncs?limit=101"), wantStatus: 400},
		{name: "a mirror that isn't there", viewer: olivia, before: withMirror, method: "GET",
			path: fixed("/v1/orgs/acme/repos/website/mirrors/" + uuid.NewString() + "/syncs"), wantStatus: 404, wantCode: "mirror.not_found"},
	})
}

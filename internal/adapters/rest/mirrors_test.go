package rest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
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
	newMirror := `{"url":"git@code.example.com:acme/website.git","secretID":"` + mirrorToken.String() + `","sshHostKey":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl code.example.com"}`
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath), body: newMirror, wantStatus: 201,
			wantHeader: http.Header{"Etag": []string{`"1"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[Mirror](t, body)
				if got.Url != "ssh://code.example.com/acme/website.git" || got.Username != "git" || !got.CredentialGranted || got.Host != Git ||
					got.RepositoryID != f.website.ID || got.OrgID != f.acme.ID || got.SecretID == nil || *got.SecretID != mirrorToken ||
					got.SshHostKey == nil || strings.Contains(*got.SshHostKey, "code.example.com") || got.State != MirrorStateActive ||
					got.Sync != MirrorSyncPending || got.Protection != Unverified || got.CreatedByID == nil || *got.CreatedByID != f.olivia.User.ID {
					t.Errorf("created %s", body)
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
	})
}

// TestMirrorsAPIRead lists a repository's mirrors and reads one.
func TestMirrorsAPIRead(t *testing.T) {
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

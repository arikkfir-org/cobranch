package graphql

import (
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

// withMirror adds Acme's secret mirrorToken and website's mirror origin, which may read it, at version 3, to the
// fixture, and makes Max a Reader of website.
func (f *orgFixture) withMirror() {
	f.store.Secrets[mirrorToken] = [2]uuid.UUID{f.acme.ID}
	origin := mirrors.Mirror{ID: originID, OrgID: f.acme.ID, RepoID: f.website.ID, PrincipalID: uuid.New(), URL: "https://git.example.com/acme/website.git",
		Host: mirrors.HostGit, Username: "git", SecretID: mirrorToken, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair,
		State: mirrors.StateActive, Sync: mirrors.SyncFailed, SyncReason: "the remote refused the token", Protection: mirrors.ProtectionUnverified,
		Version: 3, CreatedBy: f.olivia.User.ID, CreatedAt: now, UpdatedAt: now, CheckedAt: now}
	f.mirrorStore.Add(origin)
	f.store.Grant(origin.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, mirrorToken)
	f.store.Grant(f.max.User.ID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
}

// mirroring is a mutation of field on the mirrors of the fixture's repository website, with args after its IDs and selection after
// them.
func mirroring(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withMirror()
		return `mutation { ` + field + `(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() + `"` + args + `)` + selection + ` }`
	}
}

// onOrigin is mirroring, on the fixture's mirror origin.
func onOrigin(field, args, selection string) func(f *orgFixture) string {
	return mirroring(field, `, id: "`+originID.String()+`"`+args, selection)
}

// TestMirrorsAdd adds mirrors to a repository.
func TestMirrorsAdd(t *testing.T) {
	secret := `secretID: "` + mirrorToken.String() + `"`
	overSSH := `, input: {url: "git@code.example.com:acme/website.git", ` + secret +
		`, sshHostKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl code.example.com", onDrift: PAUSE}`
	overHTTPS := `, input: {url: "https://code.example.com/w.git", ` + secret + `}`
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, document: mirroring("createMirror", overSSH, ` { url username host credentialGranted secretID visibility onDrift state sync protection version syncedAt }`),
			want: []string{`"url":"ssh://code.example.com/acme/website.git","username":"git","host":"GIT","credentialGranted":true,"secretID":"` + mirrorToken.String() +
				`","visibility":"PRIVATE","onDrift":"PAUSE","state":"ACTIVE","sync":"PENDING","protection":"UNVERIFIED","version":1,"syncedAt":null`}},
		{name: "add a public one, which waits for the check it starts", viewer: olivia,
			document: mirroring("createMirror", `, input: {url: "https://code.example.com/w.git", `+secret+`, visibility: PUBLIC}`, ` { visibility publicationCleared }`),
			want:     []string{`"visibility":"PUBLIC","publicationCleared":false`}},
		{name: "add one as a Reader", viewer: maxim, document: mirroring("createMirror", overHTTPS, ` { id }`), wantCode: forbidden},
		{name: "add one from outside", viewer: nia, document: mirroring("createMirror", overHTTPS, ` { id }`), wantCode: notFound, wantReason: "repository.not_found"},
		{name: "add one signed out", document: mirroring("createMirror", overHTTPS, ` { id }`), wantCode: unauthenticated},
		{name: "add one with a secret that is no ID", viewer: olivia, document: mirroring("createMirror", `, input: {url: "https://code.example.com/w.git", secretID: "npm"}`, ` { id }`),
			wantCode: badUserInput, wantReason: "mirror.secret_invalid"},
		{name: "add one over cleartext HTTP", viewer: olivia, document: mirroring("createMirror", `, input: {url: "http://code.example.com/w.git", `+secret+`}`, ` { id }`),
			wantCode: badUserInput, wantReason: "mirror.url_invalid"},
		{name: "add one on a remote the repository mirrors to", viewer: olivia,
			document: mirroring("createMirror", `, input: {url: "https://git.example.com/acme/website.git", `+secret+`}`, ` { id }`), wantCode: conflict, wantReason: "mirror.url_taken"},
		{name: "add one more than a repository keeps", viewer: olivia, document: func(f *orgFixture) string {
			for i := 1; i < mirrors.MaxPerRepository; i++ {
				f.mirrorStore.Add(mirrors.Mirror{ID: uuid.New(), OrgID: f.acme.ID, RepoID: f.website.ID, URL: "https://git.example.com/" + uuid.NewString()})
			}
			return mirroring("createMirror", overHTTPS, ` { id }`)(f)
		}, wantCode: conflict, wantReason: "mirror.too_many"},
		{name: "add one while the installation forbids mirrors", viewer: olivia, document: func(f *orgFixture) string {
			f.mirrorStore.Allowed = mirrors.Policy{Forbidden: true}
			return mirroring("createMirror", overHTTPS, ` { id }`)(f)
		}, wantCode: forbidden, wantReason: "mirror.forbidden"},
		{name: "add one on a host the installation doesn't allow", viewer: olivia, document: func(f *orgFixture) string {
			f.mirrorStore.Allowed = mirrors.Policy{Hosts: []string{"git.example.com"}}
			return mirroring("createMirror", `, input: {url: "https://code.example.com/w.git", `+secret+`}`, ` { id }`)(f)
		}, wantCode: badUserInput, wantReason: "mirror.host_refused"},
	})
}

// TestMirrorsRead lists a repository's mirrors and reads one.
func TestMirrorsRead(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "list them as a Reader", viewer: maxim, document: func(f *orgFixture) string {
			f.withMirror()
			return `{ organization(slug: "acme") { repository(slug: "website") { mirrors { id url credentialGranted sync syncReason syncedAt createdByID } } } }`
		}, want: []string{`"mirrors":[{"id":"` + originID.String() + `","url":"https://git.example.com/acme/website.git","credentialGranted":true,"sync":"FAILED",` +
			`"syncReason":"the remote refused the token","syncedAt":null,"createdByID":"`}},
		{name: "list a repository's without any", viewer: olivia, document: func(*orgFixture) string {
			return `{ organization(slug: "acme") { repository(slug: "website") { mirrors { id } } } }`
		}, want: []string{`"mirrors":[]`}},
		{name: "read one", viewer: maxim, document: func(f *orgFixture) string {
			f.withMirror()
			return `{ organization(slug: "acme") { repository(slug: "website") { mirror(id: "` + originID.String() + `") { username version protection } } } }`
		}, want: []string{`"mirror":{"username":"git","version":3,"protection":"UNVERIFIED"}`}},
		{name: "read one that isn't there", viewer: olivia, document: func(f *orgFixture) string {
			f.withMirror()
			return `{ organization(slug: "acme") { repository(slug: "website") { none: mirror(id: "` + uuid.NewString() + `") { id } noID: mirror(id: "origin") { id } } } }`
		}, want: []string{`"none":null,"noID":null`}},
	})
}

// TestMirrorsChange changes a mirror and deletes it.
func TestMirrorsChange(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "pause one", viewer: olivia, document: onOrigin("updateMirror", `, input: {state: PAUSED}, expectedVersion: 3`, ` { state url credentialGranted version updatedByID }`),
			want: []string{`"state":"PAUSED","url":"https://git.example.com/acme/website.git","credentialGranted":true,"version":4,"updatedByID":"`}},
		{name: "aim one elsewhere", viewer: olivia,
			document: onOrigin("updateMirror", `, input: {url: "https://elsewhere.example.com/w.git", username: "bot", onDrift: PAUSE}`, ` { url username onDrift sync syncReason credentialGranted }`),
			want:     []string{`"url":"https://elsewhere.example.com/w.git","username":"bot","onDrift":"PAUSE","sync":"PENDING","syncReason":null,"credentialGranted":true`}},
		{name: "change one from a version it no longer is", viewer: olivia, document: onOrigin("updateMirror", `, input: {state: PAUSED}, expectedVersion: 2`, ` { id }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "change one with a version that isn't", viewer: olivia, document: onOrigin("updateMirror", `, input: {state: PAUSED}, expectedVersion: 0`, ` { id }`),
			wantCode: badUserInput, wantReason: "version.invalid"},
		{name: "change one to a secret that is no ID", viewer: olivia, document: onOrigin("updateMirror", `, input: {secretID: "npm"}`, ` { id }`),
			wantCode: badUserInput, wantReason: "mirror.secret_invalid"},
		{name: "change one whose secret was deleted to a secret that is no ID", viewer: olivia,
			document: func(f *orgFixture) string {
				document := onOrigin("updateMirror", `, input: {secretID: "npm", state: PAUSED}`, ` { id }`)(f)
				f.mirrorStore.Mirrors[0].SecretID = uuid.Nil
				return document
			}, wantCode: badUserInput, wantReason: "mirror.secret_invalid"},
		{name: "change one as a Reader", viewer: maxim, document: onOrigin("updateMirror", `, input: {state: PAUSED}`, ` { id }`), wantCode: forbidden},
		{name: "change one that isn't there", viewer: olivia, document: mirroring("updateMirror", `, id: "`+uuid.NewString()+`", input: {state: PAUSED}`, ` { id }`),
			wantCode: notFound, wantReason: "mirror.not_found"},
		{name: "delete one", viewer: olivia, document: onOrigin("deleteMirror", `, expectedVersion: 3`, ``), want: []string{`"deleteMirror":true`},
			check: func(t *testing.T, f *orgFixture, _ string) {
				if len(f.mirrorStore.Mirrors) != 0 {
					t.Errorf("after the deletion, the store keeps %+v", f.mirrorStore.Mirrors)
				}
			}},
		{name: "delete one as a Reader", viewer: maxim, document: onOrigin("deleteMirror", ``, ``), wantCode: forbidden},
	})
}

// movesMain is the plan the fixture's waiting mirror waits on.
var movesMain = []mirrors.Command{{Ref: "refs/heads/main", Old: strings.Repeat("b", 40), New: strings.Repeat("a", 40)},
	{Ref: "refs/tags/v1", Old: strings.Repeat("d", 40), New: git.ZeroSHA}}

// waitingOnOrigin is onOrigin, with origin waiting on movesMain.
func waitingOnOrigin(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		document := onOrigin(field, args, selection)(f)
		f.mirrorStore.Mirrors[0].State = mirrors.StateWaiting
		f.mirrorStore.Plans = map[uuid.UUID]mirrors.AwaitedPlan{originID: {ID: mirrors.PlanID(movesMain), Commands: movesMain, CheckedAt: f.mirrorStore.Now}}
		return document
	}
}

// TestMirrorsSync reads a mirror's plan and makes mirrors due, confirming the plans waiting ones wait on.
func TestMirrorsSync(t *testing.T) {
	planID := mirrors.PlanID(movesMain)
	runOrgCases(t, []orgCase{
		{name: "read the plan a waiting one waits on, as a Reader", viewer: maxim, document: func(f *orgFixture) string {
			waitingOnOrigin("updateMirror", ``, ``)(f)
			return `{ organization(slug: "acme") { repository(slug: "website") { mirror(id: "` + originID.String() + `") { state plan { id changes { ref action fromSHA toSHA } } } } } }`
		}, want: []string{`"state":"WAITING","plan":{"id":"` + planID + `","changes":[{"ref":"refs/heads/main","action":"MOVE","fromSHA":"` + strings.Repeat("b", 40) + `"`,
			`{"ref":"refs/tags/v1","action":"DELETE","fromSHA":"` + strings.Repeat("d", 40) + `","toSHA":null}`}},
		{name: "read the plan of one that waits for none", viewer: maxim, document: func(f *orgFixture) string {
			f.withMirror()
			return `{ organization(slug: "acme") { repository(slug: "website") { mirrors { plan { id checkedAt changes { ref } } } } } }`
		}, want: []string{`"plan":{"id":null,"checkedAt":null,"changes":[]}`}},
		{name: "confirm a waiting one's plan", viewer: olivia, document: waitingOnOrigin("syncMirror", `, planID: "`+planID+`"`, ` { state sync version }`),
			want: []string{`"state":"ACTIVE","sync":"PENDING","version":4`}},
		{name: "confirm a plan it no longer waits on", viewer: olivia, document: waitingOnOrigin("syncMirror", `, planID: "another"`, ` { id }`),
			wantCode: conflict, wantReason: "mirror.plan_changed"},
		{name: "sync a waiting one without its plan", viewer: olivia, document: waitingOnOrigin("syncMirror", ``, ` { id }`),
			wantCode: conflict, wantReason: "mirror.plan_unconfirmed"},
		{name: "resume a waiting one by its state", viewer: olivia, document: waitingOnOrigin("updateMirror", `, input: {state: ACTIVE}`, ` { id }`),
			wantCode: conflict, wantReason: "mirror.plan_unconfirmed"},
		{name: "sync one now", viewer: olivia, document: onOrigin("syncMirror", ``, ` { state sync }`), want: []string{`"state":"ACTIVE","sync":"PENDING"`}},
		{name: "sync one as a Reader", viewer: maxim, document: onOrigin("syncMirror", ``, ` { id }`), wantCode: forbidden},
		{name: "sync one being deleted", viewer: olivia, document: deletingOnOrigin("syncMirror", ``, ` { id }`),
			wantCode: conflict, wantReason: "mirror.deleting"},
		{name: "pause one being deleted", viewer: olivia, document: deletingOnOrigin("updateMirror", `, input: {state: PAUSED}`, ` { id }`),
			wantCode: conflict, wantReason: "mirror.deleting"},
		{name: "read one being deleted", viewer: maxim, document: deletingOnOrigin("", ``, ``),
			want: []string{`"state":"DELETING"`}},
	})
}

// deletingOnOrigin is onOrigin on the origin mirror being deleted, or, without a field, the query of its state.
func deletingOnOrigin(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		document := `{ organization(slug: "acme") { repository(slug: "website") { mirror(id: "` + originID.String() + `") { state } } } }`
		if field != "" {
			document = onOrigin(field, args, selection)(f)
		} else {
			f.withMirror()
		}
		f.mirrorStore.Mirrors[0].State = mirrors.StateDeleting
		return document
	}
}

// TestMirrorsHistory reads a mirror's history.
func TestMirrorsHistory(t *testing.T) {
	repairID, failureID := uuid.MustParse("00000000-0000-7000-8000-00000000bb02"), uuid.MustParse("00000000-0000-7000-8000-00000000bb01")
	history := func(f *orgFixture) {
		f.withMirror()
		f.mirrorStore.History = map[uuid.UUID][]mirrors.PastSync{originID: {
			{ID: repairID, Trigger: mirrors.TriggerReconcile, StartedAt: now, FinishedAt: now.Add(time.Second), Result: mirrors.ResultSynced, MovedCount: 1,
				Drift: []mirrors.Drift{{Ref: "refs/heads/main", Expected: strings.Repeat("a", 40), Found: strings.Repeat("f", 40)},
					{Ref: "refs/heads/stray", Expected: git.ZeroSHA, Found: strings.Repeat("e", 40)}}},
			{ID: failureID, Trigger: mirrors.TriggerPush, StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Hour), Result: mirrors.ResultFailed,
				Reason: "the remote refused the token"},
		}}
	}
	syncs := func(args, selection string) func(f *orgFixture) string {
		return func(f *orgFixture) string {
			history(f)
			return `{ organization(slug: "acme") { repository(slug: "website") { mirror(id: "` + originID.String() + `") { syncs` + args + selection + ` } } } }`
		}
	}
	cursor := strconv.FormatInt(now.Add(time.Second).UnixMicro(), 10) + "." + repairID.String()
	runOrgCases(t, []orgCase{
		{name: "the first page, as a Reader", viewer: maxim,
			document: syncs(`(first: 1)`, ` { nextCursor syncs { trigger result reason movedCount drift { ref expectedSHA foundSHA } } }`),
			want: []string{`"nextCursor":"` + cursor + `"`, `"trigger":"RECONCILE","result":"SYNCED","reason":null,"movedCount":1`,
				`{"ref":"refs/heads/stray","expectedSHA":null,"foundSHA":"` + strings.Repeat("e", 40) + `"}`}},
		{name: "the page its cursor names", viewer: maxim, document: syncs(`(first: 1, after: "`+cursor+`")`, ` { nextCursor syncs { id trigger result reason } }`),
			want: []string{`"nextCursor":null,"syncs":[{"id":"` + failureID.String() + `","trigger":"PUSH","result":"FAILED","reason":"the remote refused the token"}]`}},
		{name: "a cursor that isn't one", viewer: maxim, document: syncs(`(after: "newest")`, ` { nextCursor }`), wantCode: badUserInput, wantReason: "cursor.invalid"},
		{name: "too large a page", viewer: maxim, document: syncs(`(first: 101)`, ` { nextCursor }`), wantCode: badUserInput},
	})
}

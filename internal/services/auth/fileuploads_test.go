package auth_test

import (
	"cmp"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// screen is a file to upload to an issue, open to its readers.
func screen() auth.FileUpload {
	return auth.FileUpload{OrgID: uuid.New(), OrgSlug: "acme", IssueID: uuid.New(), IssueNumber: 42, FileName: "screen.png", OpenToReaders: true}
}

func TestIssueFileUpload(t *testing.T) {
	for _, tt := range []struct {
		name     string
		parent   func(t *testing.T) gitParent
		wantKind auth.CredentialKind
	}{
		{name: "through a session", parent: sessionParent, wantKind: auth.GitParentSession},
		{name: "through a personal token", parent: personalTokenParent, wantKind: auth.CredentialPersonalToken},
		{name: "through an app's access token", parent: appParent, wantKind: auth.CredentialOAuth},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, asked := tt.parent(t), screen()
			u, password, err := p.s.IssueFileUpload(p.ctx, p.a, asked)
			if err != nil {
				t.Fatalf("IssueFileUpload() = %v", err)
			}
			if u.IssueID != asked.IssueID || u.FileName != asked.FileName || !u.OpenToReaders || u.RequestedBy != p.a.User.ID || u.ParentKind != tt.wantKind ||
				!u.ExpiresAt.Equal(now.Add(auth.FileUploadLifetime)) {
				t.Errorf("upload = %+v, want %s's for %+v, through a %s, for an hour", u, p.a.User.ID, asked, tt.wantKind)
			}
			if stored := p.store.FileUploads[string(auth.Hash(password))]; stored.ID != u.ID || !auth.ValidSecret(auth.PrefixFileUpload, password) {
				t.Errorf("the store keeps %+v under the password's hash, want %+v", stored, u)
			}
		})
	}
}

func TestIssueFileUploadRefusesGitCredentials(t *testing.T) {
	p := personalTokenParent(t)
	p.a.Git = auth.GitGrant{ID: uuid.New()}
	if _, _, err := p.s.IssueFileUpload(p.ctx, p.a, screen()); !errors.Is(err, auth.ErrForbidden) || len(p.store.FileUploads) != 0 {
		t.Errorf("IssueFileUpload() = %v, keeping %d; want ErrForbidden and none", err, len(p.store.FileUploads))
	}
}

// askForScreen makes a password of p's for a screen.
func askForScreen(t *testing.T, p gitParent) (auth.FileUpload, string) {
	t.Helper()
	u, password, err := p.s.IssueFileUpload(p.ctx, p.a, screen())
	if err != nil {
		t.Fatalf("IssueFileUpload() = %v", err)
	}
	return u, password
}

func TestSpendFileUpload(t *testing.T) {
	broken := errors.New("the database broke")
	for _, tt := range []struct {
		name    string
		parent  func(t *testing.T) gitParent
		prepare func(t *testing.T, p gitParent)
		// password is what is sent in place of the password.
		password string
		later    time.Duration
		want     error
	}{
		{name: "through a session", parent: sessionParent},
		{name: "through a personal token", parent: personalTokenParent},
		{name: "through an app's access token", parent: appParent},
		{name: "one never made", parent: sessionParent, password: auth.NewSecret(auth.PrefixFileUpload), want: auth.ErrUnauthenticated},
		{name: "another kind of secret", parent: sessionParent, password: auth.NewSecret(auth.PrefixGitCredential), want: auth.ErrUnauthenticated},
		{name: "an hour on", parent: personalTokenParent, later: auth.FileUploadLifetime, want: auth.ErrUnauthenticated},
		{name: "once the session ended", parent: sessionParent, prepare: func(t *testing.T, p gitParent) { p.end(t) }, want: auth.ErrUnauthenticated},
		{name: "once the token was revoked", parent: personalTokenParent, prepare: func(t *testing.T, p gitParent) { p.end(t) }, want: auth.ErrUnauthenticated},
		{name: "once the app was disconnected", parent: appParent, prepare: func(t *testing.T, p gitParent) { p.end(t) }, want: auth.ErrUnauthenticated},
		{name: "a store that fails", parent: sessionParent, prepare: func(_ *testing.T, p gitParent) { p.store.Fail = broken }, want: broken},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.parent(t)
			u, password := askForScreen(t, p)
			if tt.prepare != nil {
				tt.prepare(t, p)
			}
			password = cmp.Or(tt.password, password)
			p.s.SetClock(func() time.Time { return now.Add(tt.later) })
			got, a, err := p.s.SpendFileUpload(context.Background(), password)
			if !errors.Is(err, tt.want) || err != nil && got.ID != uuid.Nil {
				t.Fatalf("SpendFileUpload() = %+v, %v; want %v", got, err, tt.want)
			}
			if err != nil {
				return
			}
			if got.ID != u.ID || a.User.ID != p.a.User.ID {
				t.Errorf("SpendFileUpload() = %+v as %s, want %+v as %s", got, a.User.ID, u, p.a.User.ID)
			}
			if _, _, err := p.s.SpendFileUpload(context.Background(), password); !errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("SpendFileUpload() again = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

func TestDeleteExpiredFileUploads(t *testing.T) {
	p := personalTokenParent(t)
	for _, at := range []time.Time{now, now.Add(time.Hour)} {
		p.s.SetClock(func() time.Time { return at })
		askForScreen(t, p)
	}
	p.s.SetClock(func() time.Time { return now.Add(90 * time.Minute) })
	if deletedCount, err := p.s.DeleteExpiredFileUploads(context.Background()); err != nil || deletedCount != 1 || len(p.store.FileUploads) != 1 {
		t.Errorf("DeleteExpiredFileUploads() = %d, %v, leaving %d; want 1 deleted and 1 left", deletedCount, err, len(p.store.FileUploads))
	}
}

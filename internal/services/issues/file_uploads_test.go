package issues_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

// passwords is issues.FileUploads that holds one upload at most, whose password is "password", made by maker.
type passwords struct {
	held  *auth.FileUpload
	maker auth.Authentication
}

func (p *passwords) IssueFileUpload(_ context.Context, a auth.Authentication, u auth.FileUpload) (auth.FileUpload, string, error) {
	u.ID, u.OrgSlug = uuid.New(), "acme"
	p.held, p.maker = &u, a
	return u, "password", nil
}

func (p *passwords) SpendFileUpload(_ context.Context, password string) (auth.FileUpload, auth.Authentication, error) {
	if password != "password" || p.held == nil {
		return auth.FileUpload{}, auth.Authentication{}, auth.ErrUnauthenticated
	}
	u := *p.held
	p.held = nil
	return u, p.maker, nil
}

func TestCreateFileUpload(t *testing.T) {
	open := true
	maxim := func(f attachFixture) issues.Viewer { return f.max }
	for _, tc := range []struct {
		name   string
		viewer func(f attachFixture) issues.Viewer
		number int
		open   *bool
		// anonymous says the request carries no credential, and check what the store of files refuses with.
		anonymous bool
		check     error
		want      error
	}{
		{name: "for a file", viewer: maxim, number: 1, open: &open},
		{name: "without the answer", viewer: maxim, number: 1, want: &orgs.ValidationError{Code: "artifact.open_to_readers_required"}},
		{name: "a guest, who may not write issues", viewer: func(f attachFixture) issues.Viewer { return f.gwen }, number: 1, open: &open, want: auth.ErrForbidden},
		{name: "no member", viewer: func(f attachFixture) issues.Viewer { return f.nia }, number: 1, open: &open, want: orgs.ErrNotFound},
		{name: "an issue that isn't", viewer: maxim, number: 99, open: &open, want: issues.ErrNotFound},
		{name: "a request without a credential", viewer: maxim, number: 1, open: &open, anonymous: true, want: auth.ErrForbidden},
		{name: "a file its store refuses", viewer: maxim, number: 1, open: &open, check: artifacts.ErrFilesUnavailable, want: artifacts.ErrFilesUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, uploads, ctx := newAttachFixture(t), &passwords{}, context.Background()
			f.service.WithFiles(&storing{refuses: tc.check}).WithFileUploads(uploads)
			v := tc.viewer(f)
			if !tc.anonymous {
				ctx = auth.WithViewer(ctx, auth.Authentication{User: v})
			}
			u, password, err := f.service.CreateFileUpload(ctx, v, f.acme.ID, tc.number, "crash.log", tc.open)
			if err != nil && uploads.held != nil {
				t.Errorf("CreateFileUpload made %+v and answered %v", uploads.held, err)
			}
			if failed(t, "CreateFileUpload", err, tc.want) {
				return
			}
			if password != "password" || u.OrgID != f.acme.ID || u.IssueID != f.website.ID || u.IssueNumber != 1 || u.FileName != "crash.log" || !u.OpenToReaders {
				t.Errorf("CreateFileUpload = %+v, %q", u, password)
			}
		})
	}
}

// newUploadFixture is an attachFixture where Max has the password for an open crash.log on ACME-1.
func newUploadFixture(t *testing.T) (attachFixture, *passwords, *storing) {
	t.Helper()
	f, uploads, files, open := newAttachFixture(t), &passwords{}, &storing{}, true
	f.service.WithFiles(files).WithFileUploads(uploads)
	ctx := auth.WithViewer(context.Background(), auth.Authentication{User: f.max})
	if _, _, err := f.service.CreateFileUpload(ctx, f.max, f.acme.ID, 1, "crash.log", &open); err != nil {
		t.Fatal(err)
	}
	return f, uploads, files
}

func TestUploadFile(t *testing.T) {
	for _, tc := range []struct {
		name     string
		password string
		// prepare changes the fixture once the password is made.
		prepare func(f attachFixture, p *passwords)
		want    error
	}{
		{name: "with the password", password: "password"},
		{name: "with another", password: "pass", want: auth.ErrUnauthenticated},
		{name: "once its maker may not write the issue", password: "password", prepare: func(f attachFixture, p *passwords) { p.maker.User = f.gwen }, want: auth.ErrForbidden},
		{name: "once its maker's app may only read", password: "password", prepare: func(_ attachFixture, p *passwords) {
			p.maker.Credential = auth.Credential{Kind: auth.CredentialOAuth, OAuth: auth.OAuthGrant{Access: auth.OAuthRead}}
		}, want: auth.ErrReadOnlyApp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, uploads, files := newUploadFixture(t)
			if tc.prepare != nil {
				tc.prepare(f, uploads)
			}
			// The request comes from Olivia, whom the upload doesn't act as.
			a, slug, err := f.service.UploadFile(auth.WithViewer(context.Background(), auth.Authentication{User: f.olivia}), tc.password, strings.NewReader("it broke\n"), 9)
			if err != nil && files.count != 0 {
				t.Errorf("UploadFile stored %d files and answered %v", files.count, err)
			}
			if failed(t, "UploadFile", err, tc.want) {
				return
			}
			if slug != "acme" || a.Title != "crash.log" || a.Size != 9 || !a.OpenToReaders || a.AttachedBy.ID != f.max.ID {
				t.Errorf("UploadFile = %+v on %s's issue", a, slug)
			}
			if _, _, err := f.service.UploadFile(context.Background(), tc.password, strings.NewReader("again"), 5); !errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("UploadFile again = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

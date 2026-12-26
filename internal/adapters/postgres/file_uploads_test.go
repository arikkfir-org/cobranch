package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"cobranch.dev/internal/services/auth"
)

// screenUpload is Max's upload of screen.png to website's issue, asked for through a personal token.
func (f *attachedFixture) screenUpload(at time.Time) auth.FileUpload {
	return auth.FileUpload{ID: v7(), OrgID: f.acme.ID, OrgSlug: "acme", IssueID: f.website.ID, IssueNumber: f.website.Number, RequestedBy: f.max,
		FileName: "screen.png", OpenToReaders: true, CreatedAt: at.UTC(), ExpiresAt: at.UTC().Add(time.Hour),
		ParentCredential: auth.ParentCredential{ParentKind: auth.CredentialPersonalToken, ParentHash: auth.Hash("parent")}}
}

func TestAuthStoreFileUploads(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	s, ctx := NewAuthStore(f.pool), context.Background()
	u, hash := f.screenUpload(now), auth.Hash("password")
	if err := s.CreateFileUpload(ctx, u, hash); err != nil {
		t.Fatalf("CreateFileUpload() = %v", err)
	}
	got, err := s.FileUpload(ctx, hash)
	got.CreatedAt, got.ExpiresAt = got.CreatedAt.UTC(), got.ExpiresAt.UTC()
	if err != nil || !reflect.DeepEqual(got, u) {
		t.Fatalf("FileUpload() = %+v, %v; want %+v", got, err, u)
	}
	if _, err := s.FileUpload(ctx, auth.Hash("another")); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("FileUpload() of an unknown hash = %v, want ErrNotFound", err)
	}
	// Two uploads at once spend it: one gets it.
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.SpendFileUpload(ctx, u) }()
	}
	if first, second := <-results, <-results; errors.Join(first, second) == nil || first != nil && second != nil ||
		!errors.Is(errors.Join(first, second), auth.ErrNotFound) {
		t.Errorf("SpendFileUpload() twice = %v and %v, want one ErrNotFound", first, second)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'file_uploads' AND principal_id = $1", f.max); n != 2 {
		t.Errorf("%d audit rows of upload passwords name Max, want 2", n)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM audit_log WHERE table_name = 'file_uploads' AND (coalesce(before, after) ? 'password_hash'
		OR coalesce(before, after) ? 'parent_hash')`); n != 0 {
		t.Errorf("%d audit rows keep a hash, want none", n)
	}
}

// TestAuthStoreFileUploadsEnd deletes upload passwords once they expired, with their app's grant and with their issue.
func TestAuthStoreFileUploadsEnd(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	s, ctx := NewAuthStore(f.pool), context.Background()
	grant := tradedGrant(ctx, t, s, f.max, nil, []auth.IssuedOAuthToken{{Hash: auth.Hash("access"), Kind: auth.OAuthAccessToken, ExpiresAt: now.Add(time.Hour)}})
	ofApp := f.screenUpload(now)
	ofApp.ParentCredential = auth.ParentCredential{ParentKind: auth.CredentialOAuth, OAuthGrantID: grant.ID}
	for name, u := range map[string]auth.FileUpload{"expired": f.screenUpload(now.Add(-2 * time.Hour)), "app": ofApp, "live": f.screenUpload(now)} {
		if err := s.CreateFileUpload(ctx, u, auth.Hash(name)); err != nil {
			t.Fatalf("CreateFileUpload() = %v", err)
		}
	}
	gone := func(name string) {
		t.Helper()
		if _, err := s.FileUpload(ctx, auth.Hash(name)); !errors.Is(err, auth.ErrNotFound) {
			t.Errorf("FileUpload() of the %s one = %v, want ErrNotFound", name, err)
		}
	}
	if deletedCount, err := s.DeleteExpiredFileUploads(ctx, now); err != nil || deletedCount != 1 {
		t.Errorf("DeleteExpiredFileUploads() = %d, %v; want 1", deletedCount, err)
	}
	gone("expired")
	if u, err := s.FileUpload(ctx, auth.Hash("app")); err != nil || u.OAuthGrantID != grant.ID || u.ParentHash != nil {
		t.Errorf("FileUpload() of an app's = %+v, %v; want its grant alone", u, err)
	}
	if err := s.EndOAuthGrant(ctx, f.max, grant.ID); err != nil {
		t.Fatal(err)
	}
	gone("app")
	if err := f.is.Delete(ctx, f.olivia, f.website, f.website.Version); err != nil {
		t.Fatal(err)
	}
	gone("live")
}

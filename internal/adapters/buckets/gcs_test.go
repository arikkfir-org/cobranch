package buckets_test

import (
	"context"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/buckets"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// TestGCSOpen opens a bucket signed in as its root's credentials, without reaching Google, and refuses a URL that
// names no bucket of Google's and credentials it can't sign in with.
func TestGCSOpen(t *testing.T) {
	exchange := func(context.Context, code.RegistryIDToken) (string, error) { return "access-token", nil }
	idToken := delivery.BucketLogin{IDToken: &code.RegistryIDToken{Audience: "//iam.example.com/pool"}}
	tests := []struct {
		name    string
		store   buckets.GCS
		url     string
		login   delivery.BucketLogin
		wantErr string
	}{
		{name: "an ID token", store: buckets.GCS{AccessToken: exchange}, url: "gs://example-bucket", login: idToken},
		{name: "an ID token this pod can't ask for", url: "gs://example-bucket", login: idToken, wantErr: "the bucket takes an ID token, and this pod can't ask for one"},
		{name: "another store", store: buckets.GCS{AccessToken: exchange}, url: "s3://example-bucket", login: idToken,
			wantErr: `"s3://example-bucket" is no Google Cloud Storage bucket's URL`},
		{name: "no credentials", url: "gs://example-bucket", wantErr: "the root has no credentials to sign in with"},
		{name: "a key that is none", url: "gs://example-bucket", login: delivery.BucketLogin{Key: `{"type":"external_account","audience":"x"}`},
			wantErr: "the credentials' key is no service account's key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bucket, err := tt.store.Open(context.Background(), tt.url, tt.login)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Open() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := bucket.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

package cloudaccess

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/jobs"
)

const provider = "projects/123456/locations/global/workloadIdentityPools/my-pool/providers/cobranch"

func TestGoogleConfig(t *testing.T) {
	tests := []struct {
		name  string
		cloud jobs.GoogleCloud
		want  string
	}{
		{name: "the federated identity", cloud: jobs.GoogleCloud{Provider: provider}, want: `{
  "audience": "//iam.googleapis.com/projects/123456/locations/global/workloadIdentityPools/my-pool/providers/cobranch",
  "credential_source": {
    "file": "/cobranch-cloud/google/token",
    "format": {
      "type": "text"
    }
  },
  "subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
  "token_url": "https://sts.googleapis.com/v1/token",
  "type": "external_account"
}`},
		{name: "a service account", cloud: jobs.GoogleCloud{Provider: provider, ServiceAccount: "reader@my-project.iam.gserviceaccount.com"}, want: `{
  "audience": "//iam.googleapis.com/projects/123456/locations/global/workloadIdentityPools/my-pool/providers/cobranch",
  "credential_source": {
    "file": "/cobranch-cloud/google/token",
    "format": {
      "type": "text"
    }
  },
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/reader@my-project.iam.gserviceaccount.com:generateAccessToken",
  "subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
  "token_url": "https://sts.googleapis.com/v1/token",
  "type": "external_account"
}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GoogleConfig(tt.cloud, "/cobranch-cloud/google/token")
			if err != nil || string(got) != tt.want {
				t.Errorf("GoogleConfig() = %s, %v, want %s", got, err, tt.want)
			}
		})
	}
}

// clock is a time that moves only when a Keeper waits, and the waits it was asked for.
type clock struct {
	now   time.Time
	waits []time.Duration
	// stop ends the Keeper's context once it has waited this many times.
	stop   int
	cancel context.CancelFunc
}

func (c *clock) Now() time.Time { return c.now }

func (c *clock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	if len(c.waits) > c.stop {
		c.cancel()
		return nil
	}
	c.now = c.now.Add(d)
	passed := make(chan time.Time, 1)
	passed <- c.now
	return passed
}

// issuer answers the run's ID tokens, token-1, token-2 and on, each valid for ten minutes of the clock's time, or the
// status it is told to for the request of that number.
func issuer(t *testing.T, c *clock, refusals map[int]int) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Authorization")+" "+r.URL.Query().Get("audience"))
		if status := refusals[len(asked)]; status != 0 {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"detail": "too many tokens"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "token-" + string(rune('0'+len(asked))), "expiresAt": c.now.Add(10 * time.Minute)})
	}))
	t.Cleanup(server.Close)
	return server, &asked
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestSignIn(t *testing.T) {
	c := &clock{now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
	server, asked := issuer(t, c, nil)
	dir := t.TempDir()
	var log strings.Builder
	k := Keeper{IDTokenURL: server.URL, Token: "cbr_run", Dir: dir, Client: server.Client(), Stdout: &log, Now: c.Now, After: c.After}
	expiresAt, err := k.SignIn(context.Background(), jobs.Cloud{Google: &jobs.GoogleCloud{Provider: provider}})
	if err != nil || !expiresAt.Equal(c.now.Add(10*time.Minute)) {
		t.Fatalf("SignIn() = %v, %v", expiresAt, err)
	}
	if want := []string{"Bearer cbr_run //iam.googleapis.com/" + provider}; !slices.Equal(*asked, want) {
		t.Errorf("asked %q, want %q", *asked, want)
	}
	if got := read(t, filepath.Join(dir, "google/token")); got != "token-1" {
		t.Errorf("the token file holds %q, want token-1", got)
	}
	want, _ := GoogleConfig(jobs.GoogleCloud{Provider: provider}, filepath.Join(dir, "google/token"))
	if got := read(t, filepath.Join(dir, GoogleCredentials)); got != string(want) || strings.Contains(got, "cbr_run") {
		t.Errorf("the credential file holds %s, want %s", got, want)
	}
	for _, name := range []string{"google/token", GoogleCredentials} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm()&0o444 != 0o444 {
			t.Errorf("%s is %v, %v, want every user to read it", name, info.Mode(), err)
		}
	}
	if want := "signed in to Google Cloud through " + provider + " until 2026-12-21T10:10:00Z\n"; log.String() != want {
		t.Errorf("it said %q, want %q", log.String(), want)
	}
	if _, err := k.SignIn(context.Background(), jobs.Cloud{}); err == nil {
		t.Error("SignIn() of no cloud = nil, want an error")
	}
}

func TestKeep(t *testing.T) {
	tests := []struct {
		name      string
		refusals  map[int]int
		stop      int
		wantWaits []time.Duration
		wantToken string
	}{
		{name: "at once, then at half of each token's life", stop: 3,
			wantWaits: []time.Duration{0, 5 * time.Minute, 5 * time.Minute, 5 * time.Minute}, wantToken: "token-3"},
		{name: "a refusal keeps the token and is tried again soon", refusals: map[int]int{2: http.StatusTooManyRequests}, stop: 3,
			wantWaits: []time.Duration{0, 5 * time.Minute, retryInterval, 5 * time.Minute}, wantToken: "token-3"},
		{name: "a failure at the start too", refusals: map[int]int{1: http.StatusBadGateway, 2: http.StatusBadGateway}, stop: 2,
			wantWaits: []time.Duration{0, retryInterval, retryInterval}, wantToken: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			c := &clock{now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), stop: tt.stop, cancel: cancel}
			server, _ := issuer(t, c, tt.refusals)
			dir := t.TempDir()
			k := Keeper{IDTokenURL: server.URL, Token: "cbr_run", Dir: dir, Client: server.Client(), Stdout: io.Discard, Now: c.Now, After: c.After}
			k.Keep(ctx, jobs.Cloud{Google: &jobs.GoogleCloud{Provider: provider}})
			if !slices.Equal(c.waits, tt.wantWaits) {
				t.Errorf("it waited %v, want %v", c.waits, tt.wantWaits)
			}
			token, _ := os.ReadFile(filepath.Join(dir, "google/token")) // none yet reads as empty
			if string(token) != tt.wantToken {
				t.Errorf("the token file holds %q, want %q", token, tt.wantToken)
			}
		})
	}
}

func TestKeepNeverAsksInALoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &clock{now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), stop: 2, cancel: cancel}
	server, _ := issuer(t, c, nil)
	// A pod whose clock is an hour ahead of Cobranch's: every token it gets has expired already.
	ahead := func() time.Time { return c.now.Add(time.Hour) }
	k := Keeper{IDTokenURL: server.URL, Token: "cbr_run", Dir: t.TempDir(), Client: server.Client(), Stdout: io.Discard, Now: ahead, After: c.After}
	k.Keep(ctx, jobs.Cloud{Google: &jobs.GoogleCloud{Provider: provider}})
	if want := []time.Duration{0, retryInterval, retryInterval}; !slices.Equal(c.waits, want) {
		t.Errorf("it waited %v, want %v", c.waits, want)
	}
}

func TestStart(t *testing.T) {
	tests := []struct {
		name     string
		refusals map[int]int
		wantErr  string
	}{
		{name: "at once"},
		{name: "once the run's token is there", refusals: map[int]int{1: http.StatusNotFound, 2: http.StatusNotFound}},
		{name: "never", refusals: map[int]int{1: 404, 2: 404, 3: 404, 4: 404, 5: 404, 6: 404, 7: 404, 8: 404, 9: 404, 10: 404, 11: 404, 12: 404, 13: 404,
			14: 404, 15: 404, 16: 404}, wantErr: "this run can't sign in to its cloud: asking Cobranch for an ID token for //iam.googleapis.com/" + provider +
			": it answered 404: too many tokens"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &clock{now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), stop: 100}
			server, _ := issuer(t, c, tt.refusals)
			k := Keeper{IDTokenURL: server.URL, Token: "cbr_run", Dir: t.TempDir(), Client: server.Client(), Stdout: io.Discard, Now: c.Now, After: c.After}
			err := k.Start(context.Background(), jobs.Cloud{Google: &jobs.GoogleCloud{Provider: provider}}, 30*time.Second)
			if (err == nil) != (tt.wantErr == "") || err != nil && err.Error() != tt.wantErr {
				t.Errorf("Start() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

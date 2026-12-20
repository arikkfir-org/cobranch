package deliverer_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	plans "cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/secrets"
)

// registryPasswordID is the secret root api's destination credentials name.
var registryPasswordID = uuid.MustParse("0195d3c4-0000-7000-8000-0000000000f1")

// images is what a delivery copies: root api, whose destination signs in with a secret and whose source signs in
// with literals, and root worker, which signs in nowhere.
func images() *deliverer.Images {
	return &deliverer.Images{Commit: strings.Repeat("a", 40), Roots: []plans.ImageRoot{
		{Name: "api", Source: "ci.example.com/acme/api:aaaaaaa", Destinations: []string{"prod.example.com/acme/api:aaaaaaa", "prod.example.com/acme/api:latest"},
			SourceCredentials:      &code.RegistryCredentials{Username: code.EnvValue{Value: "ci"}, Password: code.EnvValue{Value: "ci-pass"}},
			DestinationCredentials: &code.RegistryCredentials{Username: code.EnvValue{Value: "robot"}, Password: code.EnvValue{SecretID: &registryPasswordID}}},
		{Name: "worker", Source: "ci.example.com/acme/worker:aaaaaaa", Destinations: []string{"prod.example.com/acme/worker:aaaaaaa"}}}}
}

// TestRootImage starts an image root in a pod of its own, which copies its image for a delivery of a commit and only
// looks for a dry delivery, signed in with its credentials, their secrets read and masked,
// reporting to the delivery's own URL; the root after it waits.
func TestRootImage(t *testing.T) {
	tests := []struct {
		name       string
		dry        bool
		wantAction plans.ImageAction
	}{
		{name: "a delivery of a commit copies", wantAction: plans.ImagePublish},
		{name: "a dry delivery of a commit only looks", dry: true, wantAction: plans.ImageLook},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Images, d.DryRun = images(), tt.dry
			w.kubeconfigs[registryPasswordID] = []byte("s3cret")
			api := deliverer.Root{ID: uuid.New(), Name: "api", Image: true}
			hold(w, d, api, deliverer.Root{ID: uuid.New(), Name: "worker", Image: true, DependsOn: []string{"api"}})
			// Image roots need no cluster of the installation's own.
			if err := service(w, settings, true).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(w.started) != 1 {
				t.Fatalf("started %+v, want root api's pod alone; events %q", w.started, w.events)
			}
			checkImagePod(t, w.started[0], api.ID, tt.wantAction)
			if expires := w.tokens[d.ID]; !expires.Equal(now.Add(45 * time.Minute)) {
				t.Errorf("token expires %s, want it to outlive the pod's 30m", expires)
			}
		})
	}
}

// checkImagePod checks that pod r does wantAction with root api alone under key rootID: signed in to each side, its
// passwords and its token masked, without a checkout, reporting to the delivery, within the images' timeout.
func checkImagePod(t *testing.T, r deliverer.Render, rootID uuid.UUID, wantAction plans.ImageAction) {
	t.Helper()
	var run plans.ImageRun
	if err := json.Unmarshal([]byte(r.Env["COBRANCH_IMAGE"]), &run); err != nil {
		t.Fatalf("its run %q: %v", r.Env["COBRANCH_IMAGE"], err)
	}
	want := plans.ImageRun{Action: wantAction, Name: "api", Source: "ci.example.com/acme/api:aaaaaaa",
		Destinations:           []string{"prod.example.com/acme/api:aaaaaaa", "prod.example.com/acme/api:latest"},
		SourceCredentials:      &plans.RegistryLogin{Username: "ci", Password: "ci-pass"},
		DestinationCredentials: &plans.RegistryLogin{Username: "robot", Password: "s3cret"}}
	if !reflect.DeepEqual(run, want) {
		t.Errorf("run = %+v, want %+v", run, want)
	}
	if r.ID != rootID || !slices.Equal(r.Args, []string{"image"}) || r.Checkout || r.Terraform != nil || r.Timeout != 30*time.Minute ||
		r.Env["COBRANCH_IMAGE_REPORT_URL"] != deliveryURL+"/image-roots" || r.Env["COBRANCH_UPLOAD_URL"] != "" {
		t.Errorf("pod = key %s, args %q, checkout %t, env %v, timeout %s, want root api's copy, without a checkout, reporting to the delivery, within 30m",
			r.ID, r.Args, r.Checkout, r.Env, r.Timeout)
	}
	for _, secret := range []string{"s3cret", "ci-pass", r.Env["COBRANCH_TOKEN"]} {
		if !slices.Contains(r.MaskedValues, secret) {
			t.Errorf("masked %q, want both passwords and the token", r.MaskedValues)
		}
	}
}

// TestRootImageSecrets fails an image root whose credentials name a secret its target can't have, or that the
// delivery never planned, and its delivery with it, the root after it skipped.
func TestRootImageSecrets(t *testing.T) {
	label := secrets.Label{ID: registryPasswordID, Name: "registry-password", Repo: "site"}
	tests := []struct {
		name   string
		err    error
		images *deliverer.Images
		want   string
	}{
		{name: "gone", err: &secrets.RefusedError{Label: label, Missing: true}, images: images(),
			want: ", which image root api's credentials name for target preview, isn't there"},
		{name: "not the target's to read", err: &secrets.RefusedError{Label: label}, images: images(), want: "failed: root api: target preview may not read "},
		{name: "no secrets key", err: secrets.ErrNoSecretsKey, images: images(),
			want: "failed: root api: this installation has no secrets key to open its secrets with"},
		{name: "a root the delivery didn't plan", want: "failed: root api: the delivery planned no image root of that name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Images, w.secretErr = tt.images, tt.err
			hold(w, d, deliverer.Root{ID: uuid.New(), Name: "api", Image: true},
				deliverer.Root{ID: uuid.New(), Name: "worker", Image: true, DependsOn: []string{"api"}})
			if err := service(w, settings, false).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			failed := w.events[len(w.events)-2]
			if len(w.started) != 0 || !strings.HasPrefix(failed, "failed: ") || !strings.Contains(failed, tt.want) || !strings.HasSuffix(failed, "; didn't run: worker") {
				t.Errorf("events = %q, want it failed with %q, worker skipped, and no pod", w.events, tt.want)
			}
		})
	}
}

// TestRootImageIDToken starts the pod of an image root whose destination takes an ID token with no password to
// read or mask for it, and the delivery's own route to ask for the token; a root that signs in with passwords gets
// no such route.
func TestRootImageIDToken(t *testing.T) {
	idToken := &code.RegistryIDToken{Audience: "https://pool.example.com/providers/cobranch",
		Exchange: code.TokenExchange{URL: "https://sts.example.com/v1/token", Audience: "//pool.example.com/providers/cobranch"}}
	tests := []struct {
		name        string
		destination *code.RegistryCredentials
		wantLogin   *plans.RegistryLogin
		wantURL     string
	}{
		{name: "an ID token", destination: &code.RegistryCredentials{Username: code.EnvValue{Value: "oauth2accesstoken"}, IDToken: idToken},
			wantLogin: &plans.RegistryLogin{Username: "oauth2accesstoken", IDToken: idToken}, wantURL: deliveryURL + "/id-token"},
		{name: "a password", destination: &code.RegistryCredentials{Username: code.EnvValue{Value: "robot"}, Password: code.EnvValue{Value: "pass"}},
			wantLogin: &plans.RegistryLogin{Username: "robot", Password: "pass"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Images = &deliverer.Images{Commit: strings.Repeat("a", 40), Roots: []plans.ImageRoot{{Name: "api", Source: "ci.example.com/acme/api:aaaaaaa",
				Destinations: []string{"prod.example.com/acme/api:latest"}, DestinationCredentials: tt.destination}}}
			hold(w, d, deliverer.Root{ID: uuid.New(), Name: "api", Image: true})
			if err := service(w, settings, true).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(w.started) != 1 {
				t.Fatalf("started %+v, want root api's pod; events %q", w.started, w.events)
			}
			r := w.started[0]
			var run plans.ImageRun
			if err := json.Unmarshal([]byte(r.Env["COBRANCH_IMAGE"]), &run); err != nil {
				t.Fatalf("its run %q: %v", r.Env["COBRANCH_IMAGE"], err)
			}
			if !reflect.DeepEqual(run.DestinationCredentials, tt.wantLogin) || r.Env["COBRANCH_ID_TOKEN_URL"] != tt.wantURL {
				t.Errorf("signs in with %+v, asking %q for tokens, want %+v and %q", run.DestinationCredentials, r.Env["COBRANCH_ID_TOKEN_URL"], tt.wantLogin, tt.wantURL)
			}
			if slices.Contains(r.MaskedValues, "") {
				t.Errorf("masked %q, want no empty value, which would mask everything", r.MaskedValues)
			}
		})
	}
}

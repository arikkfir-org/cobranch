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

// recordedDigest is the digest a delivery recorded for root api's source.
var recordedDigest = "sha256:" + strings.Repeat("c", 64)

// TestRootImage starts an image root in a pod of its own, which copies its image for a delivery of a commit and only
// looks for a dry delivery, signed in with its credentials, their secrets read and masked,
// reporting to the delivery's own URL; the root after it waits. A look at what a delivery published does the same
// with the digest that delivery recorded, where a resync without image roots would apply a render.
func TestRootImage(t *testing.T) {
	tests := []struct {
		name       string
		kind       code.DeliveryKind
		dry        bool
		wantAction plans.ImageAction
		wantDigest string
	}{
		{name: "a delivery of a commit copies", kind: code.DeliverCommit, wantAction: plans.ImagePublish},
		{name: "a dry delivery of a commit only looks", kind: code.DeliverCommit, dry: true, wantAction: plans.ImageLook},
		{name: "a look copies where a tag lacks the recorded digest", kind: code.Resync, wantAction: plans.ImagePublish, wantDigest: recordedDigest},
		{name: "a dry look only looks", kind: code.Resync, dry: true, wantAction: plans.ImageLook, wantDigest: recordedDigest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Images, d.DryRun, d.Kind = images(), tt.dry, tt.kind
			if tt.wantDigest != "" {
				d.Images.Roots[0] = plans.Recorded(d.Images.Roots[0], tt.wantDigest)
			}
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
			checkImagePod(t, w.started[0], api.ID, tt.wantAction, tt.wantDigest)
			if expires := w.tokens[d.ID]; !expires.Equal(now.Add(45 * time.Minute)) {
				t.Errorf("token expires %s, want it to outlive the pod's 30m", expires)
			}
		})
	}
}

// checkImagePod checks that pod r does wantAction with root api alone under key rootID: signed in to each side, its
// passwords and its token masked, without a checkout, reporting to the delivery, within the images' timeout. With
// wantDigest, a recorded digest, its run names it and its source by it.
func checkImagePod(t *testing.T, r deliverer.Render, rootID uuid.UUID, wantAction plans.ImageAction, wantDigest string) {
	t.Helper()
	var run plans.ImageRun
	if err := json.Unmarshal([]byte(r.Env["COBRANCH_IMAGE"]), &run); err != nil {
		t.Fatalf("its run %q: %v", r.Env["COBRANCH_IMAGE"], err)
	}
	want := plans.ImageRun{Action: wantAction, Name: "api", Source: "ci.example.com/acme/api:aaaaaaa",
		Destinations:           []string{"prod.example.com/acme/api:aaaaaaa", "prod.example.com/acme/api:latest"},
		SourceCredentials:      &plans.RegistryLogin{Username: "ci", Password: "ci-pass"},
		DestinationCredentials: &plans.RegistryLogin{Username: "robot", Password: "s3cret"}}
	if wantDigest != "" {
		want.Source, want.Digest = "ci.example.com/acme/api@"+wantDigest, wantDigest
	}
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

// TestDispatchLook starts a claimed look at what an environment published as it starts a delivery of a commit, for
// Follow to run its image roots, where a resync without them applies a render at once.
func TestDispatchLook(t *testing.T) {
	w, d := newWorld(), delivery()
	d.Kind, d.Images, d.Namespace = code.Resync, images(), ""
	w.queued = []deliverer.Delivery{d}
	started, err := service(w, settings, true).Dispatch(context.Background())
	if err != nil || !started {
		t.Fatalf("Dispatch() = %t, %v", started, err)
	}
	if got, want := trimmed(w.events), []string{"claimed #7 until 09:02:00", "prepared job namespace", "rendering"}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// TestImageDrift lists each tag that lacks its image, with what it holds, and each a look copied to again, with what
// it held; tags in place, and those of a first copy that found the image there, say nothing.
func TestImageDrift(t *testing.T) {
	const tag = "prod.example.com/acme/api:"
	other := "sha256:" + strings.Repeat("d", 64)
	destination := func(name string, state code.ImageDestinationState, digest, replaced string) code.ImageDestination {
		return code.ImageDestination{Reference: tag + name, Digest: digest, State: state, ReplacedDigest: replaced}
	}
	tests := []struct {
		name       string
		reports    []code.ImageRootReport
		want       []string
		wantReason string
	}{
		{name: "nothing reported"},
		{name: "every tag in place", reports: []code.ImageRootReport{{Name: "api", State: code.ImageUnchanged,
			Destinations: []code.ImageDestination{destination("1", code.ImagePresent, recordedDigest, ""), destination("latest", code.ImagePresent, recordedDigest, "")}}}},
		{name: "a dry look's tags, one gone and one moved", reports: []code.ImageRootReport{{Name: "api", State: code.ImagePending,
			Destinations: []code.ImageDestination{destination("1", code.ImageMissing, "", ""), destination("latest", code.ImageDiffers, other, "")}}},
			want:       []string{"image " + tag + "1 is missing", "image " + tag + "latest holds " + other},
			wantReason: "drift: image " + tag + "1 is missing; image " + tag + "latest holds " + other},
		{name: "tags a look copied to again, across roots", reports: []code.ImageRootReport{
			{Name: "api", State: code.ImagePublished, Destinations: []code.ImageDestination{
				destination("1", code.ImageCopied, recordedDigest, ""), destination("latest", code.ImagePresent, recordedDigest, "")}},
			{Name: "worker", State: code.ImagePublished, Destinations: []code.ImageDestination{destination("worker", code.ImageCopied, recordedDigest, other)}}},
			want:       []string{"image " + tag + "1 was missing, and is copied again", "image " + tag + "worker held " + other + ", and is copied again"},
			wantReason: "drift: image " + tag + "1 was missing, and is copied again; image " + tag + "worker held " + other + ", and is copied again"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := deliverer.ImageDrift(tt.reports)
			if !slices.Equal(got, tt.want) {
				t.Errorf("ImageDrift() = %q, want %q", got, tt.want)
			}
			if reason := deliverer.DriftReason(got); reason != tt.wantReason {
				t.Errorf("DriftReason() = %q, want %q", reason, tt.wantReason)
			}
		})
	}
}

// TestDryRunImages has a dry delivery's outcome say which tags its image roots would copy to, and that its images
// drifted.
func TestDryRunImages(t *testing.T) {
	w, d := newWorld(), delivery()
	w.applies[d.ID] = deliverer.Apply{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: d.EnvironmentID, Number: 7,
		Kind: code.DeliverCommit, Target: "preview", SHA: d.SHA, Rendered: true, DryRun: true,
		ImageChanges: []string{"image prod.example.com/acme/api:latest is missing"}}
	w.working = []deliverer.Working{{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: 7, Kind: code.DeliverCommit,
		State: code.DeliveryRendering, Rendered: true, Images: true, StartedAt: now}}
	if err := service(w, settings, true).Follow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.recorded) != 1 || w.recorded[0].Reason != "dry run: image prod.example.com/acme/api:latest is missing" || !w.recorded[0].ImagesDrifted ||
		w.recorded[0].TerraformDrifted || w.recorded[0].KubernetesDrifted {
		t.Errorf("recorded %+v, want the dry run's outcome to name the tag, its images drifted and nothing else; events %q", w.recorded, w.events)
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

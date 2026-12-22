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
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/secrets"
)

// bucketKeyID is the secret root site's credentials name.
var bucketKeyID = uuid.MustParse("0195d3c4-0000-7000-8000-0000000000f2")

// bucketHeaders are the headers root site's objects carry.
var bucketHeaders = []code.HeaderRule{{Pattern: "bundles/**", Headers: code.ObjectHeaders{CacheControl: "immutable"}},
	{Pattern: "setup.sh", Headers: code.ObjectHeaders{CacheControl: "no-cache"}}}

// buckets is what a delivery publishes: root site, the artifact dist that job ci/site keeps, signed in with
// credentials.
func buckets(credentials *code.BucketCredentials) *deliverer.Buckets {
	return &deliverer.Buckets{Commit: strings.Repeat("a", 40), Roots: []plans.BucketRoot{{Name: "site", URL: "gs://example-bucket", Prefix: "site/",
		DeleteAbsent: true, Headers: bucketHeaders, Credentials: credentials,
		Artifact: &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Target: plans.BucketFilesDir + "/dist", Required: true}}}}
}

// TestRootBucket starts a bucket root in a pod of its own once the run that keeps its artifact kept it: the pod
// publishes for a delivery and for a look at what one published, and only looks for a dry one, with the artifact's volume, signed in with the key its
// secret holds, masked, or told where to ask for an ID token, and reports to the delivery's own URL. The delivery
// keeps the run the root took.
func TestRootBucket(t *testing.T) {
	idToken := &code.RegistryIDToken{Audience: "//iam.example.com/pool", Exchange: code.TokenExchange{URL: "https://sts.example.com/v1/token"}}
	tests := []struct {
		name        string
		credentials *code.BucketCredentials
		dry         bool
		look        bool
		wantLogin   plans.BucketLogin
	}{
		{name: "a stored key", credentials: &code.BucketCredentials{KeySecretID: &bucketKeyID}, wantLogin: plans.BucketLogin{Key: `{"type":"service_account"}`}},
		{name: "an ID token", credentials: &code.BucketCredentials{IDToken: idToken}, wantLogin: plans.BucketLogin{IDToken: idToken}},
		{name: "a dry delivery only looks", credentials: &code.BucketCredentials{IDToken: idToken}, dry: true, wantLogin: plans.BucketLogin{IDToken: idToken}},
		{name: "a look publishes again what is missing or changed", credentials: &code.BucketCredentials{IDToken: idToken}, look: true,
			wantLogin: plans.BucketLogin{IDToken: idToken}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Buckets, d.DryRun, w.keeper = buckets(tt.credentials), tt.dry, runner.Keeper{Number: 4, State: jobs.StateSucceeded, Size: 1 << 20}
			w.kubeconfigs[bucketKeyID] = []byte(`{"type":"service_account"}`)
			if tt.look {
				d.Kind = code.Resync
			}
			site := deliverer.Root{ID: uuid.New(), Name: "site", Bucket: true}
			hold(w, d, site)
			// Bucket roots need no cluster of the installation's own.
			if err := service(w, settings, true).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(w.started) != 1 {
				t.Fatalf("started %+v, want root site's pod; events %q", w.started, w.events)
			}
			checkBucketPod(t, w, d, site.ID, tt.dry, tt.wantLogin)
		})
	}
}

// checkBucketPod checks that d's one pod publishes root site under key rootID, or only looks when dry: with artifact
// dist of run #4, which d's buckets record, signed in with wantLogin, its key and its token masked, without a
// checkout, reporting to the delivery.
func checkBucketPod(t *testing.T, w *world, d deliverer.Delivery, rootID uuid.UUID, dry bool, wantLogin plans.BucketLogin) {
	t.Helper()
	r := w.started[0]
	if r.Subject.DeliveryID != d.ID || r.Subject.RootName != "site" || r.Subject.RootKind != "bucket" || r.Subject.RepoSlug != d.RepoSlug {
		t.Errorf("the pod runs for %+v, want delivery %s's bucket root site", r.Subject, d.ID)
	}
	taken := jobs.TakenArtifact{Name: "dist", Job: "ci/site", Target: "/cobranch-bucket/dist", Required: true, RunNumber: 4, Size: 1 << 20}
	want := plans.BucketRun{Action: plans.BucketPublish, Name: "site", Source: "artifact dist of run #4", Artifact: taken,
		RunsURL: "http://rest/v1/orgs/acme/repos/site/runs", URL: "gs://example-bucket", Prefix: "site/", DeleteAbsent: true, Headers: bucketHeaders,
		Credentials: wantLogin}
	if dry {
		want.Action = plans.BucketLook
	}
	var run plans.BucketRun
	if err := json.Unmarshal([]byte(r.Env["COBRANCH_BUCKET"]), &run); err != nil {
		t.Fatalf("its run %q: %v", r.Env["COBRANCH_BUCKET"], err)
	}
	if !reflect.DeepEqual(run, want) || !reflect.DeepEqual(r.Artifact, &taken) {
		t.Errorf("run = %+v, its pod's artifact %+v, want %+v with artifact %+v", run, r.Artifact, want, taken)
	}
	wantIDTokenURL := map[bool]string{true: deliveryURL + "/id-token"}[wantLogin.IDToken != nil]
	if r.ID != rootID || !slices.Equal(r.Args, []string{"bucket"}) || r.Checkout || r.Timeout != 30*time.Minute ||
		r.Env["COBRANCH_BUCKET_REPORT_URL"] != deliveryURL+"/bucket-roots" || r.Env["COBRANCH_ID_TOKEN_URL"] != wantIDTokenURL {
		t.Errorf("pod = key %s, args %q, checkout %t, env %v, timeout %s, want root site's upload, without a checkout, reporting to the delivery",
			r.ID, r.Args, r.Checkout, r.Env, r.Timeout)
	}
	if !slices.Contains(r.MaskedValues, r.Env["COBRANCH_TOKEN"]) || slices.Contains(r.MaskedValues, wantLogin.Key) != (wantLogin.Key != "") {
		t.Errorf("masked %q, want the token, and the key when it has one", r.MaskedValues)
	}
	if kept := w.keptBuckets[d.ID]; len(kept.Roots) != 1 || !reflect.DeepEqual(kept.Roots[0].Artifact, &taken) || kept.Roots[0].Source != want.Source {
		t.Errorf("kept buckets %+v, want root site with run #4", kept)
	}
}

// TestRootBucketWaits has a bucket root wait while the run that keeps its artifact runs, saying for which, and fail
// when that run kept none, when its key's secret can't be read, or when the delivery planned no such root.
func TestRootBucketWaits(t *testing.T) {
	kept := runner.Keeper{Number: 4, State: jobs.StateSucceeded, Size: 1}
	key := &code.BucketCredentials{KeySecretID: &bucketKeyID}
	tests := []struct {
		name       string
		buckets    *deliverer.Buckets
		keeper     runner.Keeper
		secretErr  error
		wantState  deliverer.RootState
		wantReason string
	}{
		{name: "its run still runs", buckets: buckets(key), keeper: runner.Keeper{Number: 4, State: jobs.StateRunning}, wantState: deliverer.RootWaiting,
			wantReason: "it waits for run #4 of job ci/site, which keeps artifact dist"},
		{name: "its run failed", buckets: buckets(key), keeper: runner.Keeper{Number: 4, State: jobs.StateFailed}, wantState: deliverer.RootFailed,
			wantReason: "it takes artifact dist, and run #4 of job ci/site failed"},
		{name: "a key that is gone", buckets: buckets(key), keeper: kept, wantState: deliverer.RootFailed,
			secretErr:  &secrets.RefusedError{Label: secrets.Label{ID: bucketKeyID, Name: "bucket-key", Repo: "site"}, Missing: true},
			wantReason: ", which bucket root site's credentials name for target preview, isn't there"},
		{name: "a root the delivery didn't plan", keeper: kept, wantState: deliverer.RootFailed, wantReason: "the delivery planned no bucket root of that name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Buckets, w.keeper, w.secretErr = tt.buckets, tt.keeper, tt.secretErr
			hold(w, d, deliverer.Root{ID: uuid.New(), Name: "site", Bucket: true})
			if err := service(w, settings, true).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			root := w.held[d.ID].Roots[0]
			if len(w.started) != 0 || root.State != tt.wantState || !strings.Contains(root.Reason, tt.wantReason) {
				t.Errorf("root = %s, %q, with %d pods, want %s, %q and none; events %q", root.State, root.Reason, len(w.started), tt.wantState, tt.wantReason, w.events)
			}
		})
	}
}

// TestBucketDrift lists the objects a look found missing, other than their files or without a file, and those it
// wrote again or deleted, and none of those it found as they are.
func TestBucketDrift(t *testing.T) {
	reports := []code.BucketRootReport{{Name: "site", Destination: "gs://example-bucket/site/", Objects: []code.BucketObject{
		{Key: "site/a", State: code.ObjectMissing}, {Key: "site/b", State: code.ObjectDiffers}, {Key: "site/c", State: code.ObjectUnchanged},
		{Key: "site/d", State: code.ObjectExtra}, {Key: "site/e", State: code.ObjectWritten}, {Key: "site/f", State: code.ObjectDeleted}}}}
	want := []string{"object site/a of gs://example-bucket/site/ is missing", "object site/b of gs://example-bucket/site/ differs",
		"object site/d of gs://example-bucket/site/ has no file", "object site/e of gs://example-bucket/site/ was missing or changed, and is written again",
		"object site/f of gs://example-bucket/site/ had no file, and is deleted"}
	if got := deliverer.BucketDrift(reports); !slices.Equal(got, want) {
		t.Errorf("BucketDrift() = %q, want %q", got, want)
	}
}

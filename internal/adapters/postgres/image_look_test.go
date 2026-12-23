package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/git"
)

// The digests prod's delivery records for its image roots' sources, and one a tag that moved holds.
var (
	apiDigest    = "sha256:" + strings.Repeat("a", 64)
	workerDigest = "sha256:" + strings.Repeat("b", 64)
	otherDigest  = "sha256:" + strings.Repeat("c", 64)
)

// dryImageFile is imageFile with its environment in dry mode.
var dryImageFile = strings.Replace(imageFile, "branches: [main]", "branches: [main]\n      dryRun: true", 1)

// imageReports are what the pods of prod's image roots report at commit a: each destination of api and of worker in
// state, holding its source's digest when the pod copied it there or found it.
func imageReports(state code.ImageDestinationState) []code.ImageRootReport {
	root := code.ImagePublished
	switch state {
	case code.ImagePresent:
		root = code.ImageUnchanged
	case code.ImageMissing:
		root = code.ImagePending
	}
	destination := func(reference, digest string) code.ImageDestination {
		if state == code.ImageMissing {
			digest = ""
		}
		return code.ImageDestination{Reference: reference, Digest: digest, State: state}
	}
	short := shaA[:7]
	return []code.ImageRootReport{
		{Name: "api", State: root, Source: "ci.example.com/acme/api:" + short, SourceDigest: apiDigest, Destinations: []code.ImageDestination{
			destination("prod.example.com/acme/website/api:"+short, apiDigest), destination("prod.example.com/acme/website/api:prod", apiDigest)}},
		{Name: "worker", State: root, Source: "ci.example.com/acme/worker:" + short, SourceDigest: workerDigest,
			Destinations: []code.ImageDestination{destination("prod.example.com/acme/worker:latest", workerDigest)}},
	}
}

// runImages claims the queued delivery that waited longest, which must have image roots, marks it rendering and
// keeps reports as its pods'.
func (f *deliveryFixture) runImages(t *testing.T, reports []code.ImageRootReport) (deliverer.Delivery, map[string]deliverer.Root) {
	t.Helper()
	ctx := context.Background()
	d := f.claim(t)
	if d.Images == nil || len(d.Images.Roots) != 2 || d.Terraform != nil {
		t.Fatalf("Claim() = %+v with %+v, want a delivery with prod's two image roots", d, d.Images)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	roots := f.hold(t, d.ID)
	for _, report := range reports {
		if err := f.c.ReportImageRoot(ctx, d.ID, report); err != nil {
			t.Fatalf("ReportImageRoot(%s, %s) = %v", report.Name, report.State, err)
		}
	}
	return d, roots
}

// publishImages pushes commit a with file to main and delivers it to prod: its pods copy both image roots.
func (f *deliveryFixture) publishImages(t *testing.T, file string) deliverer.Delivery {
	t.Helper()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", file))
	d, roots := f.runImages(t, imageReports(code.ImageCopied))
	f.endImages(t, d, roots)
	return d
}

// queueLook makes prod's images due a look and has the schedule queue it.
func (f *deliveryFixture) queueLook(t *testing.T, environmentID uuid.UUID) {
	t.Helper()
	exec(context.Background(), t, f.pool, "UPDATE environments SET images_observed_at = now() - interval '2 hours' WHERE id = $1", environmentID)
	if n, observations := f.schedule(t, 24*time.Hour); n != 1 || len(observations) != 0 {
		t.Fatalf("Schedule() = %d, %+v, want a look at prod's images, an hour after the last as its file says", n, observations)
	}
}

// checkLook checks that look is a look at what delivery d published: a resync at d's commit whose image roots are
// d's, api before worker, each held to the digest d's pods recorded and its source named by it.
func (f *deliveryFixture) checkLook(t *testing.T, look, d deliverer.Delivery) {
	t.Helper()
	if look.Kind != code.Resync || look.SHA != shaA || look.Terraform != nil || look.Images == nil || look.Images.Commit != shaA || len(look.Images.Roots) != 2 {
		t.Fatalf("Claim() = %+v with %+v, want a look at a's two image roots", look, look.Images)
	}
	want := map[string]delivery.ImageRoot{}
	for _, root := range d.Images.Roots {
		want[root.Name] = root
	}
	for _, root := range look.Images.Roots {
		digest := map[string]string{"api": apiDigest, "worker": workerDigest}[root.Name]
		source := "ci.example.com/acme/" + root.Name + "@" + digest
		if root.Digest != digest || root.Source != source || !slices.Equal(root.Destinations, want[root.Name].Destinations) ||
			root.DestinationCredentials == nil || root.DestinationCredentials.Username.Value != "robot" {
			t.Errorf("the look's root %+v, want %s held to %s at %s, signed in to prod's registry", root, root.Name, digest, source)
		}
	}
	if planned := f.plannedRoots(t, look.ID); !slices.Equal(planned, []string{"api", "worker after api"}) {
		t.Errorf("Claim() planned roots %v, want api, then worker after it", planned)
	}
}

// checkLookSaysDoing has a rendering look say what its roots are doing, as its reason, and nothing once they are
// done, so that it ends with no reason of its own; its commit's annotation stays annotation, as its delivery left
// it before the look started.
func (f *deliveryFixture) checkLookSaysDoing(t *testing.T, look deliverer.Delivery, annotation string) {
	t.Helper()
	ctx := context.Background()
	for _, doing := range []string{"copying images", ""} {
		if err := f.d.SayDoing(ctx, look.ID, doing); err != nil {
			t.Fatalf("SayDoing(%q) of a look = %v", doing, err)
		}
		const reasons = "SELECT count(*) FROM deliveries WHERE id = $1 AND reason = $2"
		if count(t, f.pool, reasons, look.ID, doing) != 1 {
			t.Errorf("the look's reason isn't %q, which its roots are doing", doing)
		}
		if got := f.note(t, look.RepoID, shaA, "delivery/prod"); got != annotation {
			t.Errorf("the annotation while the look says %q = %q, want it as its delivery left it, %q", doing, got, annotation)
		}
	}
}

// TestDeliveryStoreLooksAtImages has the schedule queue a look at the images an environment published once their
// drift interval passed: a resync whose image roots are the delivery's, each held to the digest it recorded. A look
// whose pods copied again to a tag that had moved ends with the environment in sync and says what had drifted, and
// one that found every tag in place says nothing.
func TestDeliveryStoreLooksAtImages(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	d := f.publishImages(t, imageFile)
	f.wantState(t, d.EnvironmentID, code.InSync, "after its images are copied")
	f.scheduleNothing(t, 24*time.Hour, "its images were copied just now")
	delivered := f.note(t, d.RepoID, shaA, "delivery/prod")
	if !strings.HasPrefix(delivered, "successful: ") {
		t.Fatalf("annotation after the delivery = %q, want it successful", delivered)
	}
	f.queueLook(t, d.EnvironmentID)
	f.scheduleNothing(t, time.Nanosecond, "the look is queued")
	repaired := imageReports(code.ImagePresent)
	repaired[0].State = code.ImagePublished
	repaired[0].Destinations[1].State, repaired[0].Destinations[1].ReplacedDigest = code.ImageCopied, otherDigest
	look, _ := f.runImages(t, repaired)
	f.checkLook(t, look, d)
	f.checkLookSaysDoing(t, look, delivered)
	f.wantState(t, d.EnvironmentID, code.InSync, "while a look at its images runs")
	working, err := f.d.Working(ctx)
	if err != nil || len(working) != 1 || !working[0].Images || working[0].Terraform || working[0].Kind != code.Resync {
		t.Fatalf("Working() = %+v, %v, want the look, which copies images", working, err)
	}
	if _, ok, err := f.d.TakeApply(ctx, look.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("TakeApply() of a look = %t, %v, want false: it applies nothing", ok, err)
	}
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	if got := f.note(t, d.RepoID, shaA, "delivery/prod"); got != delivered {
		t.Errorf("annotation after the look = %q, want it as its delivery left it, %q", got, delivered)
	}
	f.wantState(t, d.EnvironmentID, code.InSync, "after a look that copied again")
	wantReason := "drift: image prod.example.com/acme/website/api:prod held " + otherDigest + ", and is copied again"
	if ended, err := f.c.Delivery(ctx, f.website.ID, look.Number); err != nil || ended.State != code.DeliverySucceeded ||
		ended.Trigger != code.TriggeredBySchedule || ended.Reason != wantReason {
		t.Errorf("Delivery(#%d) = %+v, %v, want the schedule's look, succeeded, saying %q", look.Number, ended, err, wantReason)
	}
	f.scheduleNothing(t, 24*time.Hour, "its images were looked at just now")

	// The next look is of the delivery's images still, not the look's, and finds them in place.
	f.queueLook(t, d.EnvironmentID)
	again, _ := f.runImages(t, imageReports(code.ImagePresent))
	f.checkLook(t, again, d)
	if finished, err := f.d.Finish(ctx, again.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.wantState(t, d.EnvironmentID, code.InSync, "after a look that found every tag in place")
	if ended, err := f.c.Delivery(ctx, f.website.ID, again.Number); err != nil || ended.Reason != "" {
		t.Errorf("Delivery(#%d) = %+v, %v, want a look with nothing to say", again.Number, ended, err)
	}
}

// TestDeliveryStoreImageLooksThatDont has the schedule queue no look at the images of an environment that is paused,
// and retry, with a delivery of its branch's head, one whose look failed.
func TestDeliveryStoreImageLooksThatDont(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	d := f.publishImages(t, imageFile)
	exec(ctx, t, f.pool, "UPDATE environments SET paused = true, images_observed_at = now() - interval '2 hours' WHERE id = $1", d.EnvironmentID)
	f.scheduleNothing(t, 24*time.Hour, "a paused environment's images aren't looked at")
	exec(ctx, t, f.pool, "UPDATE environments SET paused = false WHERE id = $1", d.EnvironmentID)
	f.queueLook(t, d.EnvironmentID)
	look, _ := f.runImages(t, nil)
	const reason = "root api: Copying failed: source ci.example.com/acme/api isn't there"
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliveryFailed, reason); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	if e := f.wantState(t, d.EnvironmentID, code.Drift, "after a look whose copy failed"); e.FailureReason != reason {
		t.Errorf("prod after a look whose copy failed = %+v, want it to say %q", e, reason)
	}
	f.scheduleNothing(t, 24*time.Hour, "its next try isn't due yet")
	f.retryDue(t, d.EnvironmentID)
	if n, _ := f.schedule(t, 24*time.Hour); n != 1 {
		t.Fatalf("Schedule() queued %d deliveries, want the next try", n)
	}
	retry, roots := f.runImages(t, imageReports(code.ImageCopied))
	if queued, err := f.c.Delivery(ctx, f.website.ID, retry.Number); err != nil || queued.Kind != code.DeliverCommit || queued.Trigger != code.TriggeredByRetry {
		t.Fatalf("Delivery(#%d) = %+v, %v, want a retry that delivers the branch's head", retry.Number, queued, err)
	}
	f.endImages(t, retry, roots)
	f.wantState(t, d.EnvironmentID, code.InSync, "after the retry copied its images")
}

// TestDeliveryStoreLooksAtDryImages has an environment in dry mode say which tags lack their image and copy nothing:
// its delivery, whose pods only looked, leaves it in drift, a look that finds the tags still missing leaves it
// there, and one that finds them in place brings it back in sync.
func TestDeliveryStoreLooksAtDryImages(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", dryImageFile))
	d, roots := f.runImages(t, imageReports(code.ImageMissing))
	for _, name := range []string{"api", "worker"} {
		if started, err := f.d.StartRoot(ctx, roots[name].ID); !started || err != nil {
			t.Fatalf("StartRoot(%s) = %t, %v", name, started, err)
		}
		if err := f.d.EndRoot(ctx, roots[name].ID, deliverer.RootSucceeded, ""); err != nil {
			t.Fatalf("EndRoot(%s) = %v", name, err)
		}
	}
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	wantChanges := []string{"image prod.example.com/acme/website/api:" + shaA[:7] + " is missing", "image prod.example.com/acme/website/api:prod is missing",
		"image prod.example.com/acme/worker:latest is missing"}
	if err != nil || !ok || !a.DryRun || !slices.Equal(a.ImageChanges, wantChanges) {
		t.Fatalf("TakeApply() = %+v, %t, %v, want a dry apply whose image roots would copy to %q", a, ok, err, wantChanges)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded, ImagesDrifted: true,
		Reason: "dry run: image prod.example.com/acme/worker:latest is missing",
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Dry run"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	f.wantState(t, d.EnvironmentID, code.Drift, "after a dry delivery that found tags without their image")
	for _, tt := range []struct {
		found code.ImageDestinationState
		want  code.State
		when  string
	}{
		{found: code.ImageMissing, want: code.Drift, when: "after a dry look that found the tags still missing"},
		{found: code.ImagePresent, want: code.InSync, when: "after a dry look that found every tag in place"},
		{found: code.ImageMissing, want: code.Drift, when: "after a dry look that found the tags gone again"},
	} {
		f.queueLook(t, d.EnvironmentID)
		look, _ := f.runImages(t, imageReports(tt.found))
		if !look.DryRun {
			t.Fatalf("Claim() = %+v, want a dry look", look)
		}
		f.checkLook(t, look, d)
		if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
			t.Fatalf("Finish() = %t, %v", finished, err)
		}
		f.wantState(t, d.EnvironmentID, tt.want, tt.when)
	}
	if n, _ := f.schedule(t, 24*time.Hour); n != 1 {
		t.Fatalf("Schedule() queued %d deliveries, want the dry delivery that lists what the look found as it left sync", n)
	}
}

// TestLookRoots plans a look's roots, Terraform's, images' and buckets', each after those of the look it names and no other.
func TestLookRoots(t *testing.T) {
	terraform := &deliverer.Terraform{Roots: []delivery.TerraformRoot{{Name: "network"}, {Name: "dns", DependsOn: []string{"network", "app"}}}}
	images := &deliverer.Images{Roots: []delivery.ImageRoot{{Name: "worker", DependsOn: []string{"api", "app"}}, {Name: "api", DependsOn: []string{"network"}}}}
	tests := []struct {
		name      string
		terraform *deliverer.Terraform
		images    *deliverer.Images
		buckets   *deliverer.Buckets
		want      []string
	}{
		{name: "neither"},
		{name: "Terraform roots alone", terraform: terraform, want: []string{"terraform network", "terraform dns after network"}},
		{name: "image roots alone, in the order they depend", images: images, want: []string{"image api", "image worker after api"}},
		{name: "both, an image root after a Terraform root", terraform: terraform, images: images,
			want: []string{"terraform network", "terraform dns after network", "image api after network", "image worker after api"}},
		{name: "a bucket root after an image root", images: images,
			buckets: &deliverer.Buckets{Roots: []delivery.BucketRoot{{Name: "site", DependsOn: []string{"api", "app"}}}},
			want:    []string{"image api", "bucket site after api", "image worker after api"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, r := range lookRoots(tt.terraform, tt.images, tt.buckets) {
				described := "image " + r.name
				switch {
				case r.terraform:
					described = "terraform " + r.name
				case r.bucket:
					described = "bucket " + r.name
				}
				if len(r.dependsOn) > 0 {
					described += " after " + strings.Join(r.dependsOn, ", ")
				}
				got = append(got, described)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("lookRoots() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestImagesDue has an environment's images due a look once it holds some at a revision, stands in sync, or in
// drift in dry mode, and they were last looked at its interval ago, the installation's where its target sets none.
func TestImagesDue(t *testing.T) {
	deliveryID, revision := uuid.New(), shaA
	ago := func(d time.Duration) *time.Time {
		at := time.Now().Add(-d)
		return &at
	}
	seconds := func(n int32) *int32 { return &n }
	synced := queries.Environment{ImagesDeliveryID: &deliveryID, Revision: &revision, SyncStatus: string(code.Synced), CreatedAt: time.Now().Add(-48 * time.Hour)}
	with := func(change func(*queries.Environment)) queries.Environment {
		env := synced
		change(&env)
		return env
	}
	tests := []struct {
		name string
		env  queries.Environment
		want bool
	}{
		{name: "never looked at, made long ago", env: synced, want: true},
		{name: "looked at within the installation's interval", env: with(func(e *queries.Environment) { e.ImagesObservedAt = ago(30 * time.Minute) })},
		{name: "looked at the installation's interval ago", env: with(func(e *queries.Environment) { e.ImagesObservedAt = ago(2 * time.Hour) }), want: true},
		{name: "its target's shorter interval", env: with(func(e *queries.Environment) {
			e.ImagesObservedAt, e.ImagesDriftIntervalSeconds = ago(30*time.Minute), seconds(600)
		}), want: true},
		{name: "its target's longer interval", env: with(func(e *queries.Environment) {
			e.ImagesObservedAt, e.ImagesDriftIntervalSeconds = ago(2*time.Hour), seconds(6*3600)
		})},
		{name: "no images", env: with(func(e *queries.Environment) { e.ImagesDeliveryID = nil })},
		{name: "no revision", env: with(func(e *queries.Environment) { e.Revision = nil })},
		{name: "out of sync", env: with(func(e *queries.Environment) { e.SyncStatus = string(code.OutOfSync) })},
		{name: "in drift in dry mode", env: with(func(e *queries.Environment) { e.SyncStatus, e.DryRun = string(code.OutOfSync), true }), want: true},
		{name: "in dry mode and due a delivery", env: with(func(e *queries.Environment) {
			e.SyncStatus, e.DryRun, e.RetryAt = string(code.OutOfSync), true, ago(0)
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := imagesDue(tt.env, time.Hour); got != tt.want {
				t.Errorf("imagesDue() = %t, want %t", got, tt.want)
			}
		})
	}
}

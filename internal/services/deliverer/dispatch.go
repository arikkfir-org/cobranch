package deliverer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

// tokenSlack is how long a delivery's token outlives its render's timeout: the pod's deadline counts from when its
// node takes it, and scheduling and pulling come first.
const tokenSlack = 15 * time.Minute

// Why a claimed delivery can't render, each a reason it fails with.
const (
	// noCluster says only what the target lacks: whether the installation lets other repositories into its own
	// cluster is the operator's to tell.
	noCluster = "this installation requires a clusterSecretID on every target"
	noPods    = "this installation runs no pods, and a delivery renders in one"
	noGit     = "this installation serves no Git over HTTPS to check the commit out from"
)

// Dispatch claims the queued delivery that waited longest and starts it, and reports whether one waited: a commit's
// roots, a resync's apply, or the roots of one that looks at Terraform roots or published images, or a teardown's deleting. A delivery that can't render fails, naming why; one that
// fails on the way says so and is tried again.
func (s *Service) Dispatch(ctx context.Context) (_ bool, err error) {
	ctx, span := tracer.Start(ctx, "deliverer.Service.Dispatch")
	defer span.End()
	defer func() { record(span, err) }()
	d, ok, err := s.store.Claim(ctx, s.now().Add(s.settings.Lease))
	if err != nil {
		return false, fmt.Errorf("claiming a queued delivery: %w", err)
	}
	if !ok {
		return false, nil
	}
	span.SetAttributes(deliveryAttrs(d.ID, d.OrgID, d.RepoID, d.Number)...)
	span.SetAttributes(attribute.String("cobranch.delivery.target", d.Target), attribute.String("cobranch.delivery.kind", string(d.Kind)),
		attribute.String("cobranch.environment.id", d.EnvironmentID.String()))
	return true, s.failedStart(ctx, d, s.dispatch(ctx, d))
}

// dispatch starts claimed delivery d, as Dispatch says.
func (s *Service) dispatch(ctx context.Context, d Delivery) error {
	if err := s.leaveCluster(ctx, &d); err != nil {
		return err
	}
	switch {
	case d.Problem != "":
		return s.fail(ctx, d.ID, d.Problem)
	case d.Awaits != "":
		return nil
	case d.Kind == code.Resync && d.Terraform == nil && d.Images == nil && d.Buckets == nil:
		_, err := s.apply(ctx, Working{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: d.Number, Kind: d.Kind, State: code.DeliveryQueued})
		return err
	case d.Kind == code.Teardown:
		return s.startTeardown(ctx, d)
	}
	return s.start(ctx, d)
}

// failedStart keeps err, why a claimed delivery's start failed, on the delivery while it is still queued, which is
// tried again later each time and says so once it is stalled (jobs.NextStart); nil without one. A controller that is
// stopping failed nothing.
func (s *Service) failedStart(ctx context.Context, d Delivery, err error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	failed := jobs.NextStart(err, s.now(), d.StartFailedAt, d.StartAttemptCount)
	return errors.Join(err, wrapIf(s.store.FailStart(ctx, d.ID, failed), "keeping delivery "+d.ID.String()+"'s failed start"))
}

// leaveCluster moves claimed delivery d's environment from the cluster a secret's kubeconfig reaches to this
// installation's own, when the default branch's file stopped naming that secret for its target and the operator listed
// its repository: the author says the kubeconfig reached this cluster, so nothing of the environment moves, and it
// delivers as the account Cobranch makes in its namespace from now on. A repository the operator didn't list keeps
// its kubeconfig. It sets d's Problem when the environment's namespace is another's here.
func (s *Service) leaveCluster(ctx context.Context, d *Delivery) error {
	if !d.TargetNamesNoCluster || d.Problem != "" || d.Awaits != "" || s.own == nil {
		return nil
	}
	if !s.own.Lists(d.RepoID) {
		return nil
	}
	refusal, err := s.store.MoveToOwnCluster(ctx, d.EnvironmentID)
	switch {
	case err != nil:
		return fmt.Errorf("moving environment %s to this installation's cluster: %w", d.EnvironmentID, err)
	case refusal != "":
		d.Problem = refusal
	default:
		d.Cluster = nil
	}
	return nil
}

// start starts a claimed delivery of a commit, or a look at an environment's Terraform roots or images: it makes the
// organization's job namespace ready and marks the delivery rendering. Follow then starts each of its roots' pods, as
// the roots it depends on succeed.
func (s *Service) start(ctx context.Context, d Delivery) error {
	switch {
	case !s.settings.RunsPods:
		return s.fail(ctx, d.ID, noPods)
	case s.settings.GitURL == "":
		return s.fail(ctx, d.ID, noGit)
	}
	if err := s.pods.Prepare(ctx, d.OrgID); err != nil {
		return &jobs.StartError{Reason: jobs.CouldNotPrepareNamespace, Err: fmt.Errorf("preparing delivery %s's job namespace: %w", d.ID, err)}
	}
	if _, err := s.store.MarkRendering(ctx, d.ID); err != nil {
		return fmt.Errorf("marking delivery %s rendering: %w", d.ID, err)
	}
	return nil
}

// rootPod makes the pod of one of d's roots, with a token of its own: a Terraform root's, which plans and applies
// it, or only plans it for a look; an image root's, which copies its image where a tag lacks it, or only looks for a dry delivery; a bucket root's, which publishes its artifact's files; a Helm
// root's, which installs, upgrades or uninstalls its release through the
// cluster route; or a Kubernetes root's, which renders it for what the environment's cluster serves by now and
// uploads the render as that root's. It answers why it can't when the root should fail for it.
func (s *Service) rootPod(ctx context.Context, d Delivery, root Root) (Render, string, error) {
	r := Render{ID: root.ID, OrgID: d.OrgID, Timeout: s.rootTimeout(root), Checkout: true, Subject: d.subject(root)}
	var copyEnv map[string]string
	sha := d.SHA
	deliveryURL := s.deliveryURL(d.OrgSlug, d.RepoSlug, d.Number)
	switch {
	case root.Helm:
		args, checkout, why, err := s.helmArgs(ctx, d, root)
		if err != nil || why != "" {
			return Render{}, why, err
		}
		r.Args, r.Checkout = args, checkout
	case root.Terraform:
		planned, ok := terraformRoot(d.Terraform, root.Name)
		if !ok {
			return Render{}, "the delivery planned no Terraform root of that name", nil
		}
		action := delivery.TerraformDeliver
		switch {
		case d.Kind == code.Resync:
			action, sha = delivery.TerraformLook, d.Terraform.Commit
		case d.DryRun:
			action = delivery.TerraformLook
		}
		pod, masked, why, err := s.terraformPod(ctx, d.environment(), planned, action, deliveryURL)
		if err != nil || why != "" {
			return Render{}, why, err
		}
		r.Terraform, r.MaskedValues = pod, masked
	case root.Image, root.Bucket:
		env, why, err := s.publishPod(ctx, d, root, deliveryURL, &r)
		if err != nil || why != "" {
			return Render{}, why, err
		}
		copyEnv = env
	default:
		args, why, err := s.renderArgs(ctx, d, root)
		if err != nil || why != "" {
			return Render{}, why, err
		}
		r.Args = args
	}
	token, err := s.token(ctx, d.ID, root.ID, r.Timeout)
	if err != nil {
		return Render{}, "", err
	}
	// The commit the pod checks out: for a look at Terraform roots, the one they were delivered at.
	r.Subject.SHA = sha
	r.Env = map[string]string{"COBRANCH_TOKEN": token, "COBRANCH_SHA": sha, "COBRANCH_GIT_URL": s.gitURL(d.OrgSlug, d.RepoSlug)}
	switch {
	case root.Helm:
		maps.Copy(r.Env, s.helmEnv(deliveryURL))
	case root.Image, root.Bucket:
		maps.Copy(r.Env, copyEnv)
	case !root.Terraform:
		r.Env["COBRANCH_UPLOAD_URL"] = deliveryURL + "/manifests?root=" + url.QueryEscape(root.Name)
	}
	r.MaskedValues = append(r.MaskedValues, token)
	return r, "", nil
}

// publishPod makes r the pod of d's image root or bucket root, and answers what its container gets beside the
// token. It copies between registries, or publishes an artifact's files, and reads nothing of the commit.
func (s *Service) publishPod(ctx context.Context, d Delivery, root Root, deliveryURL string, r *Render) (map[string]string, string, error) {
	podOf, args := s.imagePod, []string{"image"}
	if root.Bucket {
		podOf, args = s.bucketPod, []string{"bucket"}
	}
	env, masked, why, err := podOf(ctx, d, root, deliveryURL)
	if err != nil || why != "" {
		return nil, why, err
	}
	r.Args, r.Checkout, r.MaskedValues, r.Artifact = args, false, masked, takenArtifact(d, root)
	return env, "", nil
}

// terraformRoot is t with the one of its roots named name alone; false without it.
func terraformRoot(t *Terraform, name string) (Terraform, bool) {
	if t == nil {
		return Terraform{}, false
	}
	for _, root := range t.Roots {
		if root.Name == name {
			one := *t
			one.Roots = []delivery.TerraformRoot{root}
			return one, true
		}
	}
	return Terraform{}, false
}

// token makes one of a delivery's tokens, which the pod of its root rootID holds for as long as it may run, and
// records it.
func (s *Service) token(ctx context.Context, deliveryID, rootID uuid.UUID, timeout time.Duration) (string, error) {
	token := auth.NewSecret(auth.PrefixDeliveryToken)
	if err := s.store.Token(ctx, deliveryID, rootID, auth.Hash(token), auth.Hint(token), s.now().Add(timeout+tokenSlack)); err != nil {
		return "", fmt.Errorf("recording delivery %s's token: %w", deliveryID, err)
	}
	return token, nil
}

// rootTimeout is how long a root's pod may run: TerraformTimeout for a Terraform root, ImageTimeout for an image
// root or a bucket root, Timeout for one that renders, and Timeout and as long again as Helm waits for its release for a Helm root.
func (s *Service) rootTimeout(root Root) time.Duration {
	switch {
	case root.Terraform:
		return s.settings.TerraformTimeout
	case root.Image, root.Bucket:
		return s.settings.ImageTimeout
	case root.Helm:
		return s.settings.Timeout + root.Release.Timeout
	}
	return s.settings.Timeout
}

// timeout is how long the one pod of a delivery an older version's controller claimed may run: its Terraform roots,
// if it has any, and its render, if it renders.
func (s *Service) timeout(terraform, renders bool) time.Duration {
	var timeout time.Duration
	if terraform {
		timeout += s.settings.TerraformTimeout
	}
	if renders {
		timeout += s.settings.Timeout
	}
	return timeout
}

// renderArgs are `cobranch render`'s flags for one of d's Kubernetes roots, which main's /cobranch.yaml grants its
// target, at its commit. The cluster must answer first, since the controller applies the render there. It answers why
// it can't when the root should fail for it: a cluster it can't open, or another's that doesn't answer, which is the
// target's to fix, not the controller's to wait for.
func (s *Service) renderArgs(ctx context.Context, d Delivery, root Root) ([]string, string, error) {
	target, why, err := s.open(ctx, d.environment())
	if err != nil || why != "" {
		return nil, why, err
	}
	_, _, err = target.Capabilities(ctx)
	switch {
	case err != nil && d.Cluster != nil:
		return nil, "reaching the cluster failed: " + err.Error(), nil
	case err != nil:
		return nil, "", &jobs.StartError{Reason: jobs.CouldNotReachCluster, Err: fmt.Errorf("reading what the cluster serves for delivery %s: %w", d.ID, err)}
	}
	args := slices.Concat([]string{"render", "--target", d.Target, "--namespace", d.Namespace}, d.refFlag(), []string{"--commit", d.SHA,
		"--repository", d.RepoSlug, "--organization", d.OrgSlug})
	if root.Name != EveryRoot {
		args = append(args, "--root", root.Name)
	}
	return args, "", nil
}

// fail ends a claimed delivery Failed, naming why it couldn't render.
func (s *Service) fail(ctx context.Context, deliveryID uuid.UUID, reason string) error {
	if _, err := s.store.Finish(ctx, deliveryID, code.DeliveryFailed, reason); err != nil {
		return fmt.Errorf("failing delivery %s: %w", deliveryID, err)
	}
	return nil
}

// deliveryAttrs are the attributes of a span about a delivery.
func deliveryAttrs(deliveryID, orgID, repoID uuid.UUID, number int64) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("cobranch.delivery.id", deliveryID.String()), attribute.Int64("cobranch.delivery.number", number),
		attribute.String("cobranch.org.id", orgID.String()), attribute.String("cobranch.repo.id", repoID.String())}
}

// record marks span failed with err, if any.
func record(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
}

// wrapIf wraps err with what was being done, or answers nil without one.
func wrapIf(err error, what string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}

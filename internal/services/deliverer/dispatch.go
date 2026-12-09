package deliverer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/runner"
)

// tokenSlack is how long a delivery's token outlives its render's timeout: the pod's deadline counts from when its
// node takes it, and scheduling and pulling come first.
const tokenSlack = 15 * time.Minute

// Why a claimed delivery can't render, each a reason it fails with.
const (
	noCluster = "this installation delivers to no cluster of its own"
	noPods    = "this installation runs no pods, and a delivery renders in one"
	noGit     = "this installation serves no Git over HTTPS to check the commit out from"
)

// Dispatch claims the queued delivery that waited longest and starts it, and reports whether one waited: a commit's
// pod, a resync's apply, or the pod of one that looks at Terraform roots, or a teardown's deleting. A delivery that can't render fails, naming why; one the quota
// refuses waits for room; one that fails on the way is taken again once its claim lapses.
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
	switch {
	case d.Problem != "":
		return true, s.fail(ctx, d.ID, d.Problem)
	case d.Kind == code.Resync && d.Terraform == nil:
		_, err := s.apply(ctx, Working{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: d.Number, Kind: d.Kind, State: code.DeliveryQueued})
		return true, err
	case d.Kind == code.Teardown:
		return true, s.startTeardown(ctx, d)
	}
	return true, s.start(ctx, d)
}

// start starts the pod of a claimed delivery of a commit, or of a look at an environment's Terraform roots: it reads
// what the environment's cluster serves, if the pod renders for it, prepares the organization's job namespace, and
// starts the pod.
func (s *Service) start(ctx context.Context, d Delivery) error {
	switch {
	case !s.settings.RunsPods:
		return s.fail(ctx, d.ID, noPods)
	case s.settings.GitURL == "":
		return s.fail(ctx, d.ID, noGit)
	}
	render, why, err := s.render(ctx, d)
	switch {
	case err != nil:
		return err
	case why != "":
		return s.fail(ctx, d.ID, why)
	}
	if err := s.pods.Prepare(ctx, d.OrgID); err != nil {
		return fmt.Errorf("preparing delivery %s's job namespace: %w", d.ID, err)
	}
	switch err := s.pods.StartRender(ctx, render); {
	case errors.Is(err, runner.ErrNoRoom):
		return s.putOff(ctx, d.ID, "waits for room in the organization's quota")
	case errors.Is(err, runner.ErrRefused):
		return s.fail(ctx, d.ID, "the cluster refused its pod: "+strings.TrimPrefix(err.Error(), runner.ErrRefused.Error()+": "))
	case err != nil:
		return fmt.Errorf("starting delivery %s's pod: %w", d.ID, err)
	}
	marked, err := s.store.MarkRendering(ctx, d.ID)
	switch {
	case err != nil:
		return fmt.Errorf("marking delivery %s rendering: %w", d.ID, err)
	case !marked:
		// A newer delivery superseded it, or a member paused its environment, while its pod was being made.
		return wrapIf(s.pods.RemoveRender(ctx, d.OrgID, d.ID), "removing ended delivery "+d.ID.String()+"'s pod")
	}
	return nil
}

// render makes the delivery's token and its pod: its Terraform roots, if it has any, and, where it renders,
// `cobranch render` for its target and namespace, which main's /cobranch.yaml grants, at its commit, for what the
// cluster serves, uploading what it renders with the token. It answers why it can't when the delivery should fail
// for it.
func (s *Service) render(ctx context.Context, d Delivery) (Render, string, error) {
	r := Render{Delivery: d, Timeout: s.timeout(d.Terraform != nil, d.renders())}
	sha := d.SHA
	deliveryURL := s.deliveryURL(d.OrgSlug, d.RepoSlug, d.Number)
	if d.renders() {
		args, why, err := s.renderArgs(ctx, d)
		if err != nil || why != "" {
			return Render{}, why, err
		}
		r.Args = args
	}
	if d.Terraform != nil {
		action := delivery.TerraformDeliver
		if d.Kind == code.Resync {
			action, sha = delivery.TerraformLook, d.Terraform.Commit
		}
		pod, masked, why, err := s.terraformPod(ctx, d.environment(), *d.Terraform, action, deliveryURL)
		if err != nil || why != "" {
			return Render{}, why, err
		}
		pod.Alone = !d.renders()
		if pod.Alone && d.Kind == code.DeliverCommit {
			pod.Env[envTerraformUploadURL] = deliveryURL + "/manifests"
		}
		r.Terraform, r.MaskedValues = pod, masked
	}
	token, err := s.token(ctx, d.ID, r.Timeout)
	if err != nil {
		return Render{}, "", err
	}
	r.Env = map[string]string{"COBRANCH_TOKEN": token, "COBRANCH_SHA": sha, "COBRANCH_GIT_URL": s.gitURL(d.OrgSlug, d.RepoSlug)}
	if d.renders() {
		r.Env["COBRANCH_UPLOAD_URL"] = deliveryURL + "/manifests"
	}
	r.MaskedValues = append(r.MaskedValues, token)
	return r, "", nil
}

// token makes a delivery's token, which its pod holds for as long as it may run, and records it.
func (s *Service) token(ctx context.Context, deliveryID uuid.UUID, timeout time.Duration) (string, error) {
	token := auth.NewSecret(auth.PrefixDeliveryToken)
	if err := s.store.Token(ctx, deliveryID, auth.Hash(token), auth.Hint(token), s.now().Add(timeout+tokenSlack)); err != nil {
		return "", fmt.Errorf("recording delivery %s's token: %w", deliveryID, err)
	}
	return token, nil
}

// timeout is how long a delivery's pod may run: its Terraform roots, if it has any, and its render, if it renders.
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

// renderArgs are `cobranch render`'s flags for a delivery that renders, with what its environment's cluster serves.
// It answers why it can't when the delivery should fail for it: a cluster it can't open, or another's that doesn't
// answer, which is the target's to fix, not the controller's to wait for.
func (s *Service) renderArgs(ctx context.Context, d Delivery) ([]string, string, error) {
	target, why, err := s.open(ctx, d.environment())
	if err != nil || why != "" {
		return nil, why, err
	}
	version, apis, err := target.Capabilities(ctx)
	switch {
	case err != nil && d.Cluster != nil:
		return nil, "reaching the cluster failed: " + err.Error(), nil
	case err != nil:
		return nil, "", fmt.Errorf("reading what the cluster serves for delivery %s: %w", d.ID, err)
	}
	args := []string{"--target", d.Target, "--namespace", d.Namespace, "--branch", d.Branch, "--commit", d.SHA,
		"--repository", d.RepoSlug, "--organization", d.OrgSlug, "--kube-version", version}
	if len(apis) > 0 {
		args = append(args, "--api-versions", strings.Join(apis, ","))
	}
	if len(d.Roots) > 0 {
		args = append(args, "--roots", strings.Join(d.Roots, ","))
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

// putOff puts a claimed delivery off for RoomRetry, saying why.
func (s *Service) putOff(ctx context.Context, deliveryID uuid.UUID, reason string) error {
	if err := s.store.Defer(ctx, deliveryID, s.now().Add(s.settings.RoomRetry), reason); err != nil {
		return fmt.Errorf("putting delivery %s off: %w", deliveryID, err)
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

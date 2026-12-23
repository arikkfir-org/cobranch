package deliverer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/secrets"
)

// Images are the image roots a delivery's pods copy, as its claim planned them: the commit whose roots these are,
// and the roots, in order. A look at what an environment published has the same, each root with the digest the
// delivery that published it recorded
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx).
type Images struct {
	Commit string               `json:"commit"`
	Roots  []delivery.ImageRoot `json:"roots"`
}

// The variables of an image root's pod, which config.Image reads. envIDTokenURL is among them when a registry takes
// an ID token.
const (
	envImageRun       = "COBRANCH_IMAGE"
	envImageReportURL = "COBRANCH_IMAGE_REPORT_URL"
)

// imageRoot is the root named name of images; false without it.
func imageRoot(images *Images, name string) (delivery.ImageRoot, bool) {
	if images == nil {
		return delivery.ImageRoot{}, false
	}
	i := slices.IndexFunc(images.Roots, func(r delivery.ImageRoot) bool { return r.Name == name })
	if i < 0 {
		return delivery.ImageRoot{}, false
	}
	return images.Roots[i], true
}

// takenArtifact is the artifact d's root takes, an image root's or a bucket root's; nil without one.
func takenArtifact(d Delivery, root Root) *jobs.TakenArtifact {
	if root.Bucket {
		planned, _ := bucketRoot(d.Buckets, root.Name)
		return planned.Artifact
	}
	planned, _ := imageRoot(d.Images, root.Name)
	return planned.Artifact
}

// taking is the artifact a waiting root takes, as its delivery planned it: the artifact, the commit it was kept
// for, where the root says which run it comes from, for people, and how the delivery keeps what the run sets.
type taking struct {
	artifact *jobs.TakenArtifact
	commit   string
	source   *string
	keep     func(ctx context.Context) error
}

// takingOf is what d's root takes, an image root's or a bucket root's artifact; false for a root that takes none.
func (s *Service) takingOf(d Delivery, root *Root) (taking, bool) {
	switch {
	case root.Image && d.Images != nil:
		if i := slices.IndexFunc(d.Images.Roots, func(r delivery.ImageRoot) bool { return r.Name == root.Name }); i >= 0 {
			planned := &d.Images.Roots[i]
			return taking{artifact: planned.Artifact, commit: d.Images.Commit, source: &planned.Source,
				keep: func(ctx context.Context) error { return s.store.KeepImages(ctx, d.ID, *d.Images) }}, planned.Artifact != nil
		}
	case root.Bucket && d.Buckets != nil:
		if i := slices.IndexFunc(d.Buckets.Roots, func(r delivery.BucketRoot) bool { return r.Name == root.Name }); i >= 0 {
			planned := &d.Buckets.Roots[i]
			return taking{artifact: planned.Artifact, commit: d.Buckets.Commit, source: &planned.Source,
				keep: func(ctx context.Context) error { return s.store.KeepBuckets(ctx, d.ID, *d.Buckets) }}, planned.Artifact != nil
		}
	}
	return taking{}, false
}

// takeArtifact finds the run a waiting image root or bucket root takes its artifact from, the latest of the keeping
// job at the delivery's commit, and keeps it on the delivery, so the root's pod, its report and every later look
// name that run. It answers whether the root may start: not while that run runs, which the root's reason then says,
// and not when that run kept none, which fails the root. A root that takes no artifact, or has its run, may.
func (s *Service) takeArtifact(ctx context.Context, d Delivery, root *Root) (bool, error) {
	t, ok := s.takingOf(d, root)
	if !ok || t.artifact.RunNumber != 0 {
		return true, nil
	}
	a := t.artifact
	k, err := s.artifacts.Keeper(ctx, d.RepoID, t.commit, a.Job, a.Name)
	if err != nil {
		return false, fmt.Errorf("finding the run that keeps artifact %s for delivery %s: %w", a.Name, d.ID, err)
	}
	switch wait, refusal := k.Standing(a.Job, a.Name); {
	case wait != "" && root.Reason == "it "+wait:
		return false, nil
	case wait != "":
		root.Reason = "it " + wait
		return false, wrapIf(s.store.WaitRoot(ctx, root.ID, root.Reason), "saying why delivery "+d.ID.String()+"'s root "+root.Name+" waits")
	case refusal != "":
		// A delivery of main delivers the merge commit, which the job must have run for.
		why := refusal + " (" + t.commit + "): a delivery takes the artifact kept for the commit it delivers, on main the merge commit"
		return false, s.endRoot(ctx, d, root, RootFailed, because(why), false)
	}
	a.RunNumber, a.Size = k.Number, k.Size
	*t.source = fmt.Sprintf("artifact %s of run #%d", a.Name, k.Number)
	return true, wrapIf(t.keep(ctx), "keeping the run delivery "+d.ID.String()+"'s root "+root.Name+" takes its artifact from")
}

// imagePod is what the pod of d's image root gets, as imageEnv answers it: it copies for a delivery, and for a look
// at what one published, where a tag lacks its image, and only looks for a dry one.
func (s *Service) imagePod(ctx context.Context, d Delivery, root Root, deliveryURL string) (map[string]string, []string, string, error) {
	planned, ok := imageRoot(d.Images, root.Name)
	if !ok {
		return nil, nil, "the delivery planned no image root of that name", nil
	}
	action := delivery.ImagePublish
	if d.DryRun {
		action = delivery.ImageLook
	}
	return s.imageEnv(ctx, d.environment(), planned, action, deliveryURL)
}

// imageEnv is what the pod that does action with root gets for env's target, reporting to deliveryURL, one of the
// REST API's deliveries, with the values its logs must mask: the passwords it signs in with, whose secrets the target
// reads as a run's job reads its own. A registry that takes an ID token has no password here: the pod asks
// deliveryURL for the token. It answers why it can't when the root should fail for it: a secret that is gone, or
// that the target may not read.
func (s *Service) imageEnv(ctx context.Context, env Environment, root delivery.ImageRoot, action delivery.ImageAction, deliveryURL string) (map[string]string, []string, string, error) {
	values, why, err := s.imageSecrets(ctx, env, root)
	if err != nil || why != "" {
		return nil, nil, why, err
	}
	run := delivery.ImageRun{Action: action, Name: root.Name, Source: root.Source, Digest: root.Digest, Destinations: root.Destinations,
		SourceCredentials: registryLogin(root.SourceCredentials, values), DestinationCredentials: registryLogin(root.DestinationCredentials, values)}
	if run.Artifact = root.Artifact; run.Artifact != nil {
		// The repository's runs are beside its deliveries.
		run.RunsURL = deliveryURL[:strings.LastIndex(deliveryURL, "/deliveries/")] + "/runs"
	}
	encoded, err := json.Marshal(run)
	if err != nil {
		return nil, nil, "", fmt.Errorf("encoding environment %s's image root %s: %w", env.ID, root.Name, err)
	}
	podEnv := map[string]string{envImageRun: string(encoded), envImageReportURL: deliveryURL + "/image-roots"}
	var masked []string
	for _, login := range []*delivery.RegistryLogin{run.SourceCredentials, run.DestinationCredentials} {
		switch {
		case login == nil:
		case login.IDToken != nil:
			podEnv[envIDTokenURL] = deliveryURL + "/id-token"
		default:
			masked = append(masked, login.Password)
		}
	}
	return podEnv, masked, "", nil
}

// registryLogin is credentials as a pod sends them, each secret's value from values; nil without credentials.
func registryLogin(credentials *code.RegistryCredentials, values map[uuid.UUID]secrets.Received) *delivery.RegistryLogin {
	if credentials == nil {
		return nil
	}
	read := func(v code.EnvValue) string {
		if v.SecretID != nil {
			return string(values[*v.SecretID].Value)
		}
		return v.Value
	}
	if credentials.IDToken != nil {
		return &delivery.RegistryLogin{Username: read(credentials.Username), IDToken: credentials.IDToken}
	}
	return &delivery.RegistryLogin{Username: read(credentials.Username), Password: read(credentials.Password)}
}

// imageSecrets reads the secrets root's credentials name, as env's target: none without any. It answers why it can't
// when the root should fail for it.
func (s *Service) imageSecrets(ctx context.Context, env Environment, root delivery.ImageRoot) (map[uuid.UUID]secrets.Received, string, error) {
	var ids []uuid.UUID
	for _, credentials := range []*code.RegistryCredentials{root.SourceCredentials, root.DestinationCredentials} {
		if credentials == nil {
			continue
		}
		for _, value := range []code.EnvValue{credentials.Username, credentials.Password} {
			if value.SecretID != nil && !slices.Contains(ids, *value.SecretID) {
				ids = append(ids, *value.SecretID)
			}
		}
	}
	return s.rootSecrets(ctx, env, ids, "image root "+root.Name)
}

// rootSecrets reads the secrets with ids, which what's credentials name, as env's target: none without any. It
// answers why it can't when the root should fail for it.
func (s *Service) rootSecrets(ctx context.Context, env Environment, ids []uuid.UUID, what string) (map[uuid.UUID]secrets.Received, string, error) {
	if len(ids) == 0 {
		return nil, "", nil
	}
	if s.secrets == nil {
		return nil, noKey, nil
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	values, err := s.secrets.Receive(ctx, env.TargetID, ids)
	var refused *secrets.RefusedError
	switch {
	case errors.As(err, &refused) && refused.Missing:
		return nil, fmt.Sprintf("%s, which %s's credentials name for target %s, isn't there", refused.Label, what, env.Target), nil
	case errors.As(err, &refused):
		return nil, fmt.Sprintf("target %s may not read %s, which %s's credentials name: grant it Secret reader on the secret",
			env.Target, refused.Label, what), nil
	case errors.Is(err, secrets.ErrNoSecretsKey):
		return nil, noKey, nil
	case err != nil:
		return nil, "", fmt.Errorf("reading target %s's %s's secrets: %w", env.Target, what, err)
	}
	return values, "", nil
}

// ImageDrift lists how the tags of image roots differ from what their delivery published, as their pods reported
// them: each tag a look found without its image, and each a look copied to again, with what it held. Nothing when
// every tag held its image.
func ImageDrift(reports []code.ImageRootReport) []string {
	var differences []string
	for _, r := range reports {
		for _, d := range r.Destinations {
			switch {
			case d.State == code.ImageMissing:
				differences = append(differences, "image "+d.Reference+" is missing")
			case d.State == code.ImageDiffers:
				differences = append(differences, "image "+d.Reference+" holds "+d.Digest)
			case d.State == code.ImageCopied && d.ReplacedDigest == "":
				differences = append(differences, "image "+d.Reference+" was missing, and is copied again")
			case d.State == code.ImageCopied:
				differences = append(differences, "image "+d.Reference+" held "+d.ReplacedDigest+", and is copied again")
			}
		}
	}
	return differences
}

// DriftReason says how an environment drifted: its first differences, and how many more there are; empty without
// any.
func DriftReason(differences []string) string {
	if len(differences) == 0 {
		return ""
	}
	return driftReason(differences)
}

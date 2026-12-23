// Package images copies container images between registries for a delivery's image roots: `cobranch image` runs it in
// the root's pod, where it reads the source, copies it to each destination that lacks it and reports where the root
// stands. It builds nothing, and runs no code of the image's
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx).
package images

import (
	"context"
	"errors"
	"fmt"
	"io"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/errdef"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/images")

// Opener opens the repository an image's reference names, signed in with login, nil for nobody: the repository, and
// the tag or digest the reference names within it.
type Opener func(reference string, login *delivery.RegistryLogin) (oras.Target, string, error)

// SourceOpener opens what a source names as an Opener does a reference's repository, to read alone.
type SourceOpener func(ctx context.Context, reference string, login *delivery.RegistryLogin) (oras.ReadOnlyTarget, string, error)

// Copier does what a delivery's pod does with one image root.
type Copier struct {
	// Open opens a reference's repository: Remote for registries.
	Open Opener
	// Source opens the source in Open's place when it is no registry's: Layout, for an artifact.
	Source SourceOpener
	// SignIn answers a login as a registry takes it, when it names an ID token in a password's place:
	// Exchanger.SignIn. Without it such a root fails.
	SignIn func(ctx context.Context, login *delivery.RegistryLogin) (*delivery.RegistryLogin, error)
	// Report tells Cobranch where the root stands.
	Report func(ctx context.Context, report code.ImageRootReport) error
	// Stdout takes what the root's log says.
	Stdout io.Writer
}

// Do does run: it reads the source's digest, or takes the one a delivery recorded, then for each destination finds
// what it holds and, unless run only looks, copies the source there when it holds another digest or none. A run
// with a recorded digest reaches the source only to copy, so a look at tags that still hold their image needs no
// source. It reports the root as it starts copying and as it ends, failed with what it had done when it fails.
func (c Copier) Do(ctx context.Context, run delivery.ImageRun) (err error) {
	ctx, span := tracer.Start(ctx, "images.Copier.Do")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.image.root", run.Name), attribute.String("cobranch.image.action", string(run.Action)),
		attribute.String("cobranch.image.source", run.Source))
	report := code.ImageRootReport{Name: run.Name, State: code.ImageCopying, Source: run.Source, SourceDigest: run.Digest}
	defer func() {
		if err == nil {
			return
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		report.State = code.ImageFailed
		// The pod's failure says why; a report that fails too adds only that the delivery's page lacks it.
		err = errors.Join(err, wrapIf(c.Report(context.WithoutCancel(ctx), report), "reporting that root "+run.Name+" failed"))
	}()
	if run, err = c.signedIn(ctx, run); err != nil {
		return err
	}
	from := &source{open: c.Source, run: run}
	if from.open == nil {
		from.open = func(_ context.Context, reference string, login *delivery.RegistryLogin) (oras.ReadOnlyTarget, string, error) {
			return c.Open(reference, login)
		}
	}
	if run.Digest == "" {
		_, found, err := from.read(ctx)
		if err != nil {
			return err
		}
		report.SourceDigest = found.Digest.String()
	}
	if err := c.say("Source %s is %s.\n", run.Source, report.SourceDigest); err != nil {
		return err
	}
	if run.Action == delivery.ImagePublish {
		if err := c.Report(ctx, report); err != nil {
			return fmt.Errorf("reporting root %s: %w", run.Name, err)
		}
	}
	for _, reference := range run.Destinations {
		destination, err := c.deliver(ctx, run, from, reference, report.SourceDigest)
		if err != nil {
			return err
		}
		report.Destinations = append(report.Destinations, destination)
	}
	report.State = stateOf(report.Destinations)
	return wrapIf(c.Report(ctx, report), "reporting root "+run.Name)
}

// signedIn is run with the passwords of the registries that take an ID token in one's place: SignIn gets them, once
// for each side, before anything is read.
func (c Copier) signedIn(ctx context.Context, run delivery.ImageRun) (delivery.ImageRun, error) {
	for _, side := range []struct {
		name  string
		login **delivery.RegistryLogin
	}{{"the source's registry", &run.SourceCredentials}, {"the destinations' registry", &run.DestinationCredentials}} {
		if *side.login == nil || (*side.login).IDToken == nil {
			continue
		}
		if c.SignIn == nil {
			return run, fmt.Errorf("signing in to %s: it takes an ID token, and this pod can't ask for one", side.name)
		}
		if err := c.say("Signing in to %s with an ID token for %s.\n", side.name, (*side.login).IDToken.Audience); err != nil {
			return run, err
		}
		login, err := c.SignIn(ctx, *side.login)
		if err != nil {
			return run, fmt.Errorf("signing in to %s: %w", side.name, err)
		}
		*side.login = login
	}
	return run, nil
}

// source is a run's source, read from its registry once, when something first needs it.
type source struct {
	open   SourceOpener
	run    delivery.ImageRun
	target oras.ReadOnlyTarget
	found  ocispec.Descriptor
}

// read opens the source's repository and resolves the source there, the first time, and answers both. A source a
// delivery recorded a digest for is named by that digest, so its registry answers that image or none.
func (s *source) read(ctx context.Context) (oras.ReadOnlyTarget, ocispec.Descriptor, error) {
	if s.target != nil {
		return s.target, s.found, nil
	}
	target, reference, err := s.open(ctx, s.run.Source, s.run.SourceCredentials)
	if err != nil {
		return nil, ocispec.Descriptor{}, fmt.Errorf("opening source %s: %w", s.run.Source, err)
	}
	found, err := target.Resolve(ctx, reference)
	switch {
	case errors.Is(err, errdef.ErrNotFound):
		return nil, ocispec.Descriptor{}, fmt.Errorf("source %s isn't there: its registry holds no such image", s.run.Source)
	case err != nil:
		return nil, ocispec.Descriptor{}, fmt.Errorf("reading source %s: %w", s.run.Source, err)
	case s.run.Digest != "" && found.Digest.String() != s.run.Digest:
		// An artifact is named by its run, not by its digest.
		return nil, ocispec.Descriptor{}, fmt.Errorf("source %s is %s, and the delivery recorded %s", s.run.Source, found.Digest, s.run.Digest)
	}
	s.target, s.found = target, found
	return target, found, nil
}

// deliver brings one destination of run, reference, to hold the image sourceDigest names, and answers what it did
// there: nothing where the destination holds that digest, and nothing but a look when run only looks. It copies what
// the source's registry resolved once and then tags it, never resolving the source's tag again: a tag that moved
// since would give destinations different images.
func (c Copier) deliver(ctx context.Context, run delivery.ImageRun, from *source, reference, sourceDigest string) (code.ImageDestination, error) {
	d := code.ImageDestination{Reference: reference}
	target, tag, err := c.Open(reference, run.DestinationCredentials)
	if err != nil {
		return d, fmt.Errorf("opening destination %s: %w", reference, err)
	}
	held, err := target.Resolve(ctx, tag)
	switch {
	case errors.Is(err, errdef.ErrNotFound):
		d.State = code.ImageMissing
	case err != nil:
		return d, fmt.Errorf("reading destination %s: %w", reference, err)
	case held.Digest.String() == sourceDigest:
		d.Digest, d.State = sourceDigest, code.ImagePresent
		return d, c.say("%s holds it already.\n", reference)
	default:
		d.Digest, d.State = held.Digest.String(), code.ImageDiffers
	}
	if run.Action != delivery.ImagePublish {
		if d.State == code.ImageMissing {
			return d, c.say("%s holds no image: a delivery would copy the source there.\n", reference)
		}
		return d, c.say("%s holds %s: a delivery would copy the source over it.\n", reference, d.Digest)
	}
	source, found, err := from.read(ctx)
	if err != nil {
		return d, err
	}
	if err := oras.CopyGraph(ctx, source, target, found, oras.DefaultCopyGraphOptions); err != nil {
		return d, fmt.Errorf("copying %s to %s: %w", run.Source, reference, err)
	}
	if err := target.Tag(ctx, found, tag); err != nil {
		return d, fmt.Errorf("tagging %s: %w", reference, err)
	}
	d.ReplacedDigest, d.Digest, d.State = d.Digest, sourceDigest, code.ImageCopied
	return d, c.say("Copied %s to %s.\n", run.Source, reference)
}

// stateOf is where a root whose pod ended with destinations stands: pending when a look found one that lacks the
// source, published when a copy reached one, and unchanged when every one held the source already.
func stateOf(destinations []code.ImageDestination) code.ImageRootState {
	state := code.ImageUnchanged
	for _, d := range destinations {
		switch d.State {
		case code.ImageMissing, code.ImageDiffers:
			return code.ImagePending
		case code.ImageCopied:
			state = code.ImagePublished
		case code.ImagePresent:
		}
	}
	return state
}

// say writes a line of the root's log.
func (c Copier) say(format string, args ...any) error {
	_, err := fmt.Fprintf(c.Stdout, format, args...)
	return wrapIf(err, "writing the root's log")
}

// wrapIf wraps err with what was being done, if it failed.
func wrapIf(err error, what string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}

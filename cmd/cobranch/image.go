package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"cobranch.dev/internal/adapters/images"
	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/adapters/runartifacts"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/system/config"
)

// How a report of an image root that the REST server didn't take is sent again.
const (
	imageReportTries = 5
	imageReportWait  = 2 * time.Second
	imageReportLimit = time.Minute
	// imageSignInLimit is how long asking for an ID token, or exchanging one, may take.
	imageSignInLimit = 30 * time.Second
)

// runImage does what a delivery's pod does with its image root, as the controller's run says: it copies the source
// to each destination that lacks it, or only looks for a dry delivery, reporting the root to the REST API with the
// delivery's token. A registry that takes an ID token gets one of the delivery's, exchanged for its password. A
// source that is an artifact is downloaded with that token and unpacked, as a run's taken artifact is.
func runImage(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
	cfg, err := config.LoadImage(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	var run delivery.ImageRun
	if err := json.Unmarshal([]byte(cfg.Run), &run); err != nil {
		return fmt.Errorf("configuring: reading COBRANCH_IMAGE, the run: %w", err)
	}
	reporter := images.Reporter{Poster: podreport.Poster{URL: cfg.ReportURL, Token: cfg.Token, Client: &http.Client{Timeout: imageReportLimit},
		Tries: imageReportTries, Wait: imageReportWait}}
	exchanger := images.Exchanger{IDTokenURL: cfg.IDTokenURL, Token: cfg.Token,
		Client: &http.Client{Timeout: imageSignInLimit, CheckRedirect: images.NoRedirects}}
	copier := images.Copier{Open: images.Remote, SignIn: exchanger.SignIn, Report: reporter.Report, Stdout: stdout}
	if a := run.Artifact; a != nil {
		restorer := runartifacts.Restorer{RunsURL: run.RunsURL, Token: cfg.Token, Dir: delivery.ImageLayoutsDir, Client: &http.Client{}, Stdout: stdout,
			Patience: artifactsCheckPatience}
		// Downloaded only when the pod reads the source: a look at tags that hold their image doesn't.
		copier.Source = images.Layout(a.Target, func(ctx context.Context) error {
			if err := restorer.Restore(ctx, []jobs.TakenArtifact{*a}); err != nil {
				return fmt.Errorf("taking the image's artifact: %w", err)
			}
			return nil
		})
	}
	if err := copier.Do(ctx, run); err != nil {
		return fmt.Errorf("copying: %w", err)
	}
	return nil
}

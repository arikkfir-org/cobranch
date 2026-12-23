package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"cobranch.dev/internal/adapters/buckets"
	"cobranch.dev/internal/adapters/images"
	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/adapters/runartifacts"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/system/config"
)

// runBucket does what a delivery's pod does with its bucket root, as the controller's run says: it downloads the
// root's artifact with the delivery's token and unpacks it, as a run's taken artifact is, then writes each file
// whose object is missing or differs, or only looks for a dry delivery, reporting the root to the REST API. A
// bucket that takes an ID token gets one of the delivery's, exchanged for an access token.
func runBucket(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
	cfg, err := config.LoadBucket(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	var run delivery.BucketRun
	if err := json.Unmarshal([]byte(cfg.Run), &run); err != nil {
		return fmt.Errorf("configuring: reading COBRANCH_BUCKET, the run: %w", err)
	}
	reporter := buckets.Reporter{Poster: podreport.Poster{URL: cfg.ReportURL, Token: cfg.Token, Client: &http.Client{Timeout: imageReportLimit},
		Tries: imageReportTries, Wait: imageReportWait}}
	exchanger := images.Exchanger{IDTokenURL: cfg.IDTokenURL, Token: cfg.Token,
		Client: &http.Client{Timeout: imageSignInLimit, CheckRedirect: images.NoRedirects}}
	store := buckets.GCS{AccessToken: func(ctx context.Context, settings code.RegistryIDToken) (string, error) {
		// The exchange a registry's password comes from: its access token is what the bucket takes.
		login, err := exchanger.SignIn(ctx, &delivery.RegistryLogin{IDToken: &settings})
		if err != nil {
			return "", fmt.Errorf("exchanging the delivery's ID token: %w", err)
		}
		return login.Password, nil
	}}
	restorer := runartifacts.Restorer{RunsURL: run.RunsURL, Token: cfg.Token, Dir: delivery.BucketFilesDir, Client: &http.Client{}, Stdout: stdout,
		Patience: artifactsCheckPatience}
	publisher := buckets.Publisher{Open: store.Open, Report: reporter.Report, Stdout: stdout, Restore: func(ctx context.Context) error {
		return restorer.Restore(ctx, []jobs.TakenArtifact{run.Artifact})
	}}
	if err := publisher.Do(ctx, run); err != nil {
		return fmt.Errorf("publishing: %w", err)
	}
	return nil
}

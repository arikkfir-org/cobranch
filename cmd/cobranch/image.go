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
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/system/config"
)

// How a report of an image root that the REST server didn't take is sent again.
const (
	imageReportTries = 5
	imageReportWait  = 2 * time.Second
	imageReportLimit = time.Minute
)

// runImage does what a delivery's pod does with its image root, as the controller's run says: it copies the source
// to each destination that lacks it, or only looks for a dry delivery, reporting the root to the REST API with the
// delivery's token.
func runImage(ctx context.Context, stdout io.Writer) error {
	cfg, err := config.LoadImage()
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	var run delivery.ImageRun
	if err := json.Unmarshal([]byte(cfg.Run), &run); err != nil {
		return fmt.Errorf("configuring: reading COBRANCH_IMAGE, the run: %w", err)
	}
	reporter := images.Reporter{Poster: podreport.Poster{URL: cfg.ReportURL, Token: cfg.Token, Client: &http.Client{Timeout: imageReportLimit},
		Tries: imageReportTries, Wait: imageReportWait}}
	copier := images.Copier{Open: images.Remote, Report: reporter.Report, Stdout: stdout}
	if err := copier.Do(ctx, run); err != nil {
		return fmt.Errorf("copying: %w", err)
	}
	return nil
}

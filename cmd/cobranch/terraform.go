package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"cobranch.dev/internal/adapters/terraform"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/system/config"
)

// How a report of a Terraform root that the REST server didn't take is sent again.
const (
	terraformReportTries = 5
	terraformReportWait  = 2 * time.Second
	terraformReportLimit = time.Minute
)

// runTerraform runs a delivery's Terraform roots in its pod's checkout, as the controller's run says: it plans each
// and applies what changed, or destroys them for a teardown, reporting each root to the REST API with the delivery's
// token. The Terraform command gets the token, to fetch ID tokens with, and never the other roots' environment. A delivery that renders
// nothing then uploads an empty render, which hands it on to the controller as a render does.
func runTerraform(ctx context.Context, stdout, stderr io.Writer) error {
	cfg, err := config.LoadTerraform()
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	var run delivery.TerraformRun
	if err := json.Unmarshal([]byte(cfg.Run), &run); err != nil {
		return fmt.Errorf("configuring: reading COBRANCH_TERRAFORM, the run: %w", err)
	}
	scratch, remove, err := terraform.Scratch()
	if err != nil {
		return fmt.Errorf("preparing: %w", err)
	}
	defer remove()
	reporter := terraform.Reporter{URL: cfg.ReportURL, Token: cfg.Token, Client: &http.Client{Timeout: terraformReportLimit},
		Tries: terraformReportTries, Wait: terraformReportWait}
	driver := terraform.Driver{Dir: cfg.Workspace, Scratch: scratch, Environ: terraform.Environ(os.Environ(), config.TerraformVariables...),
		Report: reporter.Report, Stdout: stdout, Stderr: stderr}
	if err := driver.Do(ctx, run); err != nil {
		return fmt.Errorf("running: %w", err)
	}
	if cfg.UploadURL == "" {
		return nil
	}
	return upload(ctx, config.Render{URL: cfg.UploadURL, Token: cfg.Token}, nil, stdout)
}

// runInstall copies this binary into the tools directory, where the container that runs the repository's image finds
// it: `cobranch terraform` runs there, beside the Terraform command only that image holds.
func runInstall(stdout io.Writer) (err error) {
	cfg, err := config.LoadInstall()
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding this binary: %w", err)
	}
	source, err := os.Open(self) //nolint:gosec // this process's own binary
	if err != nil {
		return fmt.Errorf("opening this binary: %w", err)
	}
	defer func() { _ = source.Close() }() // only read; nothing to tell
	path := filepath.Join(cfg.ToolsDir, "cobranch")
	target, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755) //nolint:gosec // every user of the pod's image must run it
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, wrapClose(target.Close(), path)) }()
	if _, err := io.Copy(target, source); err != nil {
		return fmt.Errorf("copying this binary to %s: %w", path, err)
	}
	if _, err := fmt.Fprintf(stdout, "Installed %s.\n", path); err != nil {
		return fmt.Errorf("writing what it installed: %w", err)
	}
	return nil
}

// wrapClose is the failure to finish writing path, if closing it failed.
func wrapClose(err error, path string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("writing %s: %w", path, err)
}

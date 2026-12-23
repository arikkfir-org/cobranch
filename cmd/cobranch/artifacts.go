package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"cobranch.dev/internal/adapters/jobcluster"
	"cobranch.dev/internal/adapters/runartifacts"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/system/config"
)

// artifactsCheckPatience is how long a run's pod waits for its token and its network before it gives up on keeping
// artifacts.
const artifactsCheckPatience = 30 * time.Second

// terminationLog is where a container leaves the message Kubernetes reports with its exit: the run's reason reads it.
const terminationLog = "/dev/termination-log"

// runPodCommands are the subcommands that Cobranch's containers of a run's pod run for its artifacts and its clouds.
var runPodCommands = map[string]func(context.Context, config.Lookup, io.Writer) error{
	"artifacts": runArtifacts, "artifacts-check": runArtifactsCheck, "artifacts-restore": runArtifactsRestore,
	"cloud": func(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
		return runCloud(ctx, lookup, stdout, true)
	},
	"cloud-sign-in": func(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
		return runCloud(ctx, lookup, stdout, false)
	}}

// runArtifacts keeps a run's artifacts from its pod. It is a sidecar there: Kubernetes ends it, and so ctx, once the
// job's own containers have ended, and that is when it archives and uploads each artifact, with the run's token.
func runArtifacts(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
	keeper, artifacts, err := artifactsKeeper(lookup, stdout)
	if err != nil {
		return err
	}
	<-ctx.Done()
	// The pod's deadline bounds the upload: ctx has ended already.
	if err := keeper.Keep(context.WithoutCancel(ctx), artifacts); err != nil {
		_ = os.WriteFile(terminationLog, []byte(err.Error()), 0o600) // the run's reason only; the log says it too
		return fmt.Errorf("keeping the run's artifacts: %w", err)
	}
	return nil
}

// runArtifactsCheck fails a run's pod before the job's containers start when the run can't keep its artifacts: it
// can't reach the REST API or the object store, or its organization has no room for one.
func runArtifactsCheck(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
	keeper, artifacts, err := artifactsKeeper(lookup, stdout)
	if err != nil {
		return err
	}
	if err := keeper.Check(ctx, artifacts); err != nil {
		_ = os.WriteFile(terminationLog, []byte(err.Error()), 0o600) // the run's reason only; the log says it too
		return fmt.Errorf("checking the run's artifacts: %w", err)
	}
	return nil
}

// artifactsKeeper is what keeps the run's artifacts, and the artifacts, from the run's variables.
func artifactsKeeper(lookup config.Lookup, stdout io.Writer) (runartifacts.Keeper, []jobs.Artifact, error) {
	cfg, err := config.LoadArtifacts(lookup)
	if err != nil {
		return runartifacts.Keeper{}, nil, fmt.Errorf("configuring: %w", err)
	}
	var artifacts []jobs.Artifact
	if err := json.Unmarshal([]byte(cfg.Artifacts), &artifacts); err != nil {
		return runartifacts.Keeper{}, nil, fmt.Errorf("configuring: reading COBRANCH_ARTIFACTS, the artifacts: %w", err)
	}
	return runartifacts.Keeper{Token: cfg.Token, Dir: jobcluster.ArtifactsDir, Workspace: jobcluster.WorkspaceDir, Client: &http.Client{}, Stdout: stdout,
		Patience: artifactsCheckPatience,
		URL:      strings.TrimSuffix(cfg.URL, "/") + "/v1/orgs/" + url.PathEscape(cfg.Org) + "/repos/" + url.PathEscape(cfg.Repo) + "/runs/" + cfg.Run + "/artifacts"}, artifacts, nil
}

// runArtifactsRestore puts the artifacts a run takes into their directories, before the job's containers start.
func runArtifactsRestore(ctx context.Context, lookup config.Lookup, stdout io.Writer) error {
	cfg, err := config.LoadArtifacts(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	var takes []jobs.TakenArtifact
	if err := json.Unmarshal([]byte(cfg.Takes), &takes); err != nil {
		return fmt.Errorf("configuring: reading COBRANCH_TAKES, the artifacts to take: %w", err)
	}
	restorer := runartifacts.Restorer{Token: cfg.Token, Dir: jobcluster.TakesDir, Client: &http.Client{}, Stdout: stdout, Patience: artifactsCheckPatience,
		RunsURL: strings.TrimSuffix(cfg.URL, "/") + "/v1/orgs/" + url.PathEscape(cfg.Org) + "/repos/" + url.PathEscape(cfg.Repo) + "/runs"}
	if err := restorer.Restore(ctx, takes); err != nil {
		return fmt.Errorf("restoring the run's artifacts: %w", err)
	}
	return nil
}

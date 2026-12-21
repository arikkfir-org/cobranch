package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// runArtifacts keeps a run's artifacts from its pod. It is a sidecar there: Kubernetes ends it, and so ctx, once the
// job's own containers have ended, and that is when it archives and uploads each artifact, with the run's token.
func runArtifacts(ctx context.Context, stdout io.Writer) error {
	keeper, artifacts, err := artifactsKeeper(stdout)
	if err != nil {
		return err
	}
	<-ctx.Done()
	// The pod's deadline bounds the upload: ctx has ended already.
	if err := keeper.Keep(context.WithoutCancel(ctx), artifacts); err != nil {
		return fmt.Errorf("keeping the run's artifacts: %w", err)
	}
	return nil
}

// runArtifactsCheck fails a run's pod before the job's containers start when the run can't keep its artifacts: it
// can't reach the REST API or the object store.
func runArtifactsCheck(ctx context.Context, stdout io.Writer) error {
	keeper, artifacts, err := artifactsKeeper(stdout)
	if err != nil {
		return err
	}
	if err := keeper.Check(ctx, artifacts); err != nil {
		return fmt.Errorf("checking the run's artifacts: %w", err)
	}
	return nil
}

// artifactsKeeper is what keeps the run's artifacts, and the artifacts, from the run's variables.
func artifactsKeeper(stdout io.Writer) (runartifacts.Keeper, []jobs.Artifact, error) {
	cfg, err := config.LoadArtifacts()
	if err != nil {
		return runartifacts.Keeper{}, nil, fmt.Errorf("configuring: %w", err)
	}
	var artifacts []jobs.Artifact
	if err := json.Unmarshal([]byte(cfg.Artifacts), &artifacts); err != nil {
		return runartifacts.Keeper{}, nil, fmt.Errorf("configuring: reading COBRANCH_ARTIFACTS, the artifacts: %w", err)
	}
	return runartifacts.Keeper{Token: cfg.Token, Dir: jobcluster.ArtifactsDir, Client: &http.Client{}, Stdout: stdout, Patience: artifactsCheckPatience,
		URL: strings.TrimSuffix(cfg.URL, "/") + "/v1/orgs/" + url.PathEscape(cfg.Org) + "/repos/" + url.PathEscape(cfg.Repo) + "/runs/" + cfg.Run + "/artifacts"}, artifacts, nil
}

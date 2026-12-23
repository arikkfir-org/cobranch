package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"cobranch.dev/internal/adapters/cloudaccess"
	"cobranch.dev/internal/adapters/jobcluster"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/system/config"
)

// cloudSignInPatience is how long a run's pod waits for its token and its network before it gives up on signing in.
const cloudSignInPatience = 30 * time.Second

// runCloud signs a run's pod in to its job's clouds: once, before the job's containers start, or as a sidecar that
// stays, and signs in again before each token expires until Kubernetes ends it, and so ctx, once they have ended.
func runCloud(ctx context.Context, lookup config.Lookup, stdout io.Writer, stays bool) error {
	cfg, err := config.LoadCloud(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	var cloud jobs.Cloud
	if err := json.Unmarshal([]byte(cfg.Cloud), &cloud); err != nil {
		return fmt.Errorf("configuring: reading COBRANCH_CLOUD, the job's clouds: %w", err)
	}
	// No redirect: one would carry the run's token to another host.
	client := &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	keeper := cloudaccess.Keeper{IDTokenURL: cfg.IDTokenURL, Token: cfg.Token, Dir: jobcluster.CloudDir, Client: client, Stdout: stdout,
		Now: time.Now, After: time.After}
	if stays {
		keeper.Keep(ctx, cloud)
		return nil
	}
	if err := keeper.Start(ctx, cloud, cloudSignInPatience); err != nil {
		return fmt.Errorf("signing in to the job's clouds: %w", err)
	}
	return nil
}

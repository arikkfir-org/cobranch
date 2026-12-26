package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	gocloudblob "gocloud.dev/blob"

	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/litellm"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/modelcatalog"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// runMaintenance deletes what expired, sign-in flows, sessions, Git credentials, invitations and join requests, purges the deleted
// organizations and repositories whose environments are torn down, archives the branches the repositories' policies name, records
// the merges that main's environments hold but no delivery recorded, starts the
// publication checks public mirrors wait for that nothing started, syncs the model catalog from its URL, given one, deletes the
// files no artifact names any more, and, given a
// number of packs to compact at, deletes the packs nobody lists any more and compacts the repositories that have too
// many, and, while objects move between stores, copies the old store over, and, given a retention, deletes the runs'
// logs kept past it and those of repositories that are gone, and, given a store objects moved from, deletes from it,
// once, and exits. The chart runs it as an hourly CronJob.
// A failure of one part leaves the others to run, and fails the run.
func runMaintenance(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	flush, err := telemetry.Setup(ctx, lookup, logs, "maintenance", buildinfo.Version())
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadMaintenance(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	pool, err := postgres.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to the database: %w", err)
	}
	defer pool.Close()
	return errors.Join(deleteExpired(ctx, pool), purgeOrganizations(ctx, pool), purgeRepositories(ctx, pool), archiveBranches(ctx, pool),
		deliverMerges(ctx, pool), checkPublicMirrors(ctx, pool), syncModelCatalog(ctx, cfg.ModelCatalogURL, pool), maintainStore(ctx, cfg, pool))
}

// purgeOrganizations deletes the rows of the deleted organizations whose environments are torn down, or that waited for
// them long enough: before the store's upkeep, which then deletes their packs and logs.
func purgeOrganizations(ctx context.Context, pool *pgxpool.Pool) error {
	store := postgres.NewOrgStore(pool)
	purged, err := orgs.NewService(store, auth.NewAuthorizer(store)).Purge(ctx)
	slog.InfoContext(ctx, "Purged the deleted organizations", "organizations", purged)
	if err != nil {
		return fmt.Errorf("purging deleted organizations: %w", err)
	}
	return nil
}

// purgeRepositories deletes the rows of the deleted repositories whose environments are torn down and GitHub mirrors
// let go, or that waited for them long enough: before the store's upkeep, which then deletes their packs and logs.
func purgeRepositories(ctx context.Context, pool *pgxpool.Pool) error {
	orgStore := postgres.NewOrgStore(pool)
	purged, err := repos.NewService(postgres.NewRepoStore(pool), auth.NewAuthorizer(orgStore)).Purge(ctx)
	slog.InfoContext(ctx, "Purged the deleted repositories", "repositories", purged)
	if err != nil {
		return fmt.Errorf("purging deleted repositories: %w", err)
	}
	return nil
}

// archiveBranches archives the branches the repositories' policies name, a few of each repository a run
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "The policy").
func archiveBranches(ctx context.Context, pool *pgxpool.Pool) error {
	store := postgres.NewGitStore(pool)
	archiveResult, err := git.NewService(store).WithArchiving(store).Archive(ctx)
	slog.InfoContext(ctx, "Archived the branches the repositories' policies name", "archived", archiveResult.ArchivedCount,
		"moved", archiveResult.MovedCount, "perRepository", git.ArchivePerRun)
	if err != nil {
		return fmt.Errorf("archiving branches: %w", err)
	}
	return nil
}

// deliverMerges records the merges that every environment of main holds, where no delivery recorded them, and moves
// their issues. A delivery's transaction can fail after the delivery itself succeeded, and this step sets that right
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Security and failure
// modes").
func deliverMerges(ctx context.Context, pool *pgxpool.Pool) error {
	store := postgres.NewIssueStore(pool)
	deliveredCount, err := issues.NewService(store, nil, auth.NewAuthorizer(postgres.NewOrgStore(pool))).DeliverMerges(ctx)
	slog.InfoContext(ctx, "Recorded the merges main's environments hold", "branches", deliveredCount)
	if err != nil {
		return fmt.Errorf("recording the merges main's environments hold: %w", err)
	}
	return nil
}

// checkPublicMirrors starts a publication check of each repository whose public mirror waits for one that nothing
// started: one a server from before the checks added while they rolled out.
func checkPublicMirrors(ctx context.Context, pool *pgxpool.Pool) error {
	orgStore := postgres.NewOrgStore(pool)
	startedCount, err := mirrors.NewService(postgres.NewMirrorStore(pool), auth.NewAuthorizer(orgStore)).StartPublicationChecks(ctx)
	slog.InfoContext(ctx, "Started the publication checks public mirrors wait for", "checks", startedCount)
	if err != nil {
		return fmt.Errorf("checking what public mirrors publish: %w", err)
	}
	return nil
}

// syncModelCatalog replaces the model catalog with LiteLLM's file at catalogURL, given one, unless the file is what the
// catalog holds already. A file that doesn't arrive, or isn't a catalog, leaves the catalog as it was: its state records
// why, for the Back-office to show, and the run goes on.
func syncModelCatalog(ctx context.Context, catalogURL config.URL, pool *pgxpool.Pool) error {
	if catalogURL.URL == nil {
		return nil
	}
	state, err := modelCatalogService(catalogURL, pool).Sync(ctx)
	var failed *modelcatalog.SyncError
	if errors.As(err, &failed) {
		slog.WarnContext(ctx, "Couldn't sync the model catalog; it stays as it was", "url", catalogURL.String(), "failure", failed.Failure)
		return nil
	}
	if err != nil {
		return fmt.Errorf("syncing the model catalog: %w", err)
	}
	listedCount, unlistedCount := 0, 0
	for _, p := range state.Providers {
		listedCount, unlistedCount = listedCount+p.ListedCount, unlistedCount+p.UnlistedCount
	}
	slog.InfoContext(ctx, "Synced the model catalog", "url", catalogURL.String(), "etag", state.ETag, "listedCount", listedCount, "unlistedCount", unlistedCount)
	return nil
}

// modelCatalogService is the model catalog's service over pool, syncing from LiteLLM's file at catalogURL, if any.
func modelCatalogService(catalogURL config.URL, pool *pgxpool.Pool) *modelcatalog.Service {
	service := modelcatalog.NewService(postgres.NewModelCatalogStore(pool))
	if catalogURL.URL != nil {
		client := &http.Client{Timeout: modelCatalogTimeout, Transport: otelhttp.NewTransport(http.DefaultTransport)}
		service.WithSource(litellm.NewSource(catalogURL.String(), client))
	}
	return service
}

// modelCatalogTimeout bounds how long fetching LiteLLM's file may take.
const modelCatalogTimeout = 2 * time.Minute

// deleteExpired deletes the sign-in flows, sessions, task tokens, apps' requests and tokens, Git credentials,
// upload passwords, invitations and join requests that expired.
func deleteExpired(ctx context.Context, pool *pgxpool.Pool) error {
	signIn := auth.NewService(postgres.NewAuthStore(pool), nil, auth.Settings{})
	flows, sessions, err := signIn.DeleteExpired(ctx)
	if err != nil {
		return fmt.Errorf("maintaining the database: %w", err)
	}
	taskTokens, err := signIn.DeleteExpiredTaskTokens(ctx)
	if err != nil {
		return fmt.Errorf("maintaining the database: %w", err)
	}
	oauthRows, err := signIn.DeleteExpiredOAuth(ctx)
	if err != nil {
		return fmt.Errorf("maintaining the database: %w", err)
	}
	gitCredentials, err := signIn.DeleteExpiredGitCredentials(ctx)
	if err != nil {
		return fmt.Errorf("maintaining the database: %w", err)
	}
	fileUploads, err := signIn.DeleteExpiredFileUploads(ctx)
	if err != nil {
		return fmt.Errorf("maintaining the database: %w", err)
	}
	orgStore := postgres.NewOrgStore(pool)
	invitations, requests, err := orgs.NewService(orgStore, auth.NewAuthorizer(orgStore)).DeleteExpired(ctx)
	if err != nil {
		return fmt.Errorf("maintaining the database: %w", err)
	}
	slog.InfoContext(ctx, "Deleted what expired", "signInFlows", flows, "sessions", sessions, "taskTokens", taskTokens, "oauthRows", oauthRows, "gitCredentials", gitCredentials,
		"fileUploads", fileUploads, "invitations", invitations, "joinRequests", requests)
	return nil
}

// maintainStore deletes the packs nobody lists any more and compacts the repositories with cfg.CompactAt active packs or
// more, given cfg.CompactAt, then copies the store objects move from over, deletes the runs' logs kept past
// cfg.LogsRetention and their artifacts kept past their retention, given one, and the files no artifact names, and
// deletes from the store objects moved from what cfg.BlobRetiredDeletes names, each past the others' failures.
func maintainStore(ctx context.Context, cfg config.Maintenance, pool *pgxpool.Pool) error {
	stores, err := blob.OpenStores(ctx, cfg.BlobURL, cfg.BlobMoveFromURL, pool)
	if err != nil {
		return fmt.Errorf("opening the object store: %w", err)
	}
	defer func() { _ = stores.Close() }() // every upload closed already
	var compactErr error
	if cfg.CompactMinPacks != 0 {
		compactErr = compactPacks(ctx, cfg, pool, stores.Bucket)
	}
	return errors.Join(compactErr, moveObjects(ctx, cfg, stores), expireLogs(ctx, cfg, pool, stores.Bucket),
		expireArtifacts(ctx, cfg, pool, stores.Bucket), sweepFiles(ctx, pool, stores.Bucket), retireStore(ctx, cfg, pool, stores.Bucket))
}

// unlistedFileAge is how long a file waits for its artifact before maintenance deletes it: far longer than an upload.
const unlistedFileAge = 24 * time.Hour

// sweepFiles deletes the files that no artifact names: a deleted artifact's, and those of uploads that failed after
// writing them.
func sweepFiles(ctx context.Context, pool *pgxpool.Pool, bucket *gocloudblob.Bucket) error {
	deletedCount, err := blob.Files{Bucket: bucket}.Sweep(ctx, time.Now().Add(-unlistedFileAge), postgres.NewObjectRows(pool).ListedFiles)
	slog.InfoContext(ctx, "Deleted the files no artifact names", "files", deletedCount)
	if err != nil {
		return fmt.Errorf("deleting the files no artifact names: %w", err)
	}
	return nil
}

// retireStore deletes from the store objects moved from, cfg.BlobRetiredURL, what cfg.BlobRetiredDeletes names, and
// logs how many objects it deleted and, once it listed them all, how many are left, by why; from the database, it then
// gives their disk back, past the objects it failed to delete.
func retireStore(ctx context.Context, cfg config.Maintenance, pool *pgxpool.Pool, current *gocloudblob.Bucket) error {
	if cfg.BlobRetiredURL == "" {
		return nil
	}
	from, deletes := blob.Name(cfg.BlobRetiredURL), blob.Deletes(cfg.BlobRetiredDeletes)
	retired, err := blob.OpenRetired(ctx, current, cfg.BlobRetiredURL, pool)
	if err != nil {
		return fmt.Errorf("opening %s, which objects moved from: %w", from, err)
	}
	defer func() { _ = retired.Close() }() // only deleted from
	references := blob.References{Rows: postgres.NewObjectRows(pool), LogsRetention: cfg.LogsRetention, Now: time.Now()}
	counts, retireErr := blob.Retire(ctx, current, retired, references.Need, deletes)
	attrs := []any{"from", from, "deletes", deletes, "deletedCount", counts.DeletedCount}
	msg := "Deleted from the store objects moved from, but stopped before listing it all"
	if counts.Listed {
		msg, attrs = "Deleted from the store objects moved from", append(attrs, "leftCount", counts.LeftCount())
	}
	slog.InfoContext(ctx, msg, append(attrs, "identicalCount", counts.IdenticalCount, "unreferencedCount", counts.UnreferencedCount,
		"differentCount", counts.DifferentCount, "neededCount", counts.NeededCount, "unknownCount", counts.UnknownCount, "failedCount", counts.FailedCount)...)
	if retireErr != nil {
		retireErr = fmt.Errorf("deleting from %s: %w", from, retireErr)
	}
	if from != blob.Name(blob.InDatabase) || deletes == blob.DeletesNone {
		return retireErr
	}
	return errors.Join(retireErr, reclaimLargeObjects(ctx, pool, counts.DeletedCount > 0))
}

// reclaimLargeObjects gives back the disk the database's deleted large objects held, given deleted ones or while they
// still hold it, and logs what came back, or why it didn't.
func reclaimLargeObjects(ctx context.Context, pool *pgxpool.Pool, deleted bool) error {
	space, err := postgres.ReclaimLargeObjects(ctx, pool, deleted)
	switch {
	case err != nil:
		return fmt.Errorf("giving back the disk deleted large objects held: %w", err)
	case space.Denied:
		slog.WarnContext(ctx, "PostgreSQL didn't let Cobranch's role give back the disk deleted large objects held: run VACUUM FULL pg_largeobject, pg_largeobject_metadata as the database's owner",
			"largeObjectsBytes", space.BeforeBytes)
	case space.Vacuumed && space.AfterBytes < space.BeforeBytes:
		slog.InfoContext(ctx, "Gave back the disk deleted large objects held", "largeObjectsBeforeBytes", space.BeforeBytes, "largeObjectsAfterBytes", space.AfterBytes,
			"databaseBeforeBytes", space.DatabaseBeforeBytes, "databaseAfterBytes", space.DatabaseAfterBytes)
	case space.Vacuumed:
		slog.InfoContext(ctx, "PostgreSQL kept the disk deleted large objects held, for a transaction open since before they were deleted: a later run vacuums again",
			"largeObjectsBytes", space.AfterBytes)
	}
	return nil
}

// expireLogs deletes the runs' logs the store kept longer than cfg.LogsRetention, given one, and those of repositories
// that are gone.
func expireLogs(ctx context.Context, cfg config.Maintenance, pool *pgxpool.Pool, bucket *gocloudblob.Bucket) error {
	if cfg.LogsRetention == 0 {
		return nil
	}
	logs := blob.Logs{Bucket: bucket}
	deletedCount, expireErr := logs.Expire(ctx, time.Now().Add(-cfg.LogsRetention))
	slog.InfoContext(ctx, "Deleted the runs' logs kept past their retention", "logs", deletedCount, "retention", cfg.LogsRetention.String())
	gone, goneErr := logs.DropGone(ctx, postgres.NewRunStore(pool).Repositories)
	slog.InfoContext(ctx, "Deleted the runs' logs of repositories that are gone", "logs", gone)
	if err := errors.Join(expireErr, goneErr); err != nil {
		return fmt.Errorf("deleting runs' logs: %w", err)
	}
	return nil
}

// expireArtifacts deletes the runs' artifacts kept longer than their jobs named, or than cfg.JobsArtifactsRetention,
// given one, and those of repositories that are gone, where runs execute pods.
func expireArtifacts(ctx context.Context, cfg config.Maintenance, pool *pgxpool.Pool, bucket *gocloudblob.Bucket) error {
	if cfg.JobsArtifactsRetention == 0 && !cfg.JobsPodsEnabled {
		return nil
	}
	archives, store := blob.Artifacts{Bucket: bucket}, postgres.NewRunStore(pool)
	expired, err := store.ExpiredArtifacts(ctx, time.Now(), cfg.JobsArtifactsRetention)
	errs := []error{err}
	for _, a := range expired {
		// The archive first: a row whose archive stays is tried again.
		if err := archives.Delete(ctx, a.RepoID, a.RunID, a.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, store.SettleArtifact(ctx, a.RunID, a.Name, false))
	}
	goneCount, err := archives.DropGone(ctx, store.Repositories)
	slog.InfoContext(ctx, "Deleted the runs' artifacts kept past their retention", "expired", len(expired), "ofGoneRepositories", goneCount,
		"retention", cfg.JobsArtifactsRetention.String())
	if err := errors.Join(append(errs, err)...); err != nil {
		return fmt.Errorf("deleting runs' artifacts: %w", err)
	}
	return nil
}

// compactPacks deletes the packs nobody lists any more, then compacts the repositories with cfg.CompactAt active packs
// or more, each past the other's failures.
func compactPacks(ctx context.Context, cfg config.Maintenance, pool *pgxpool.Pool, bucket *gocloudblob.Bucket) error {
	packs, err := gitserver.NewPacks(cfg.GitDataDir, "", bucket)
	if err != nil {
		return fmt.Errorf("preparing to repack: %w", err)
	}
	store := postgres.NewGitStore(pool)
	service := git.NewService(store).WithPacks(store, packs)
	sweepResult, sweepErr := service.Sweep(ctx)
	slog.InfoContext(ctx, "Deleted the packs nobody lists", "superseded", sweepResult.SupersededCount, "unlisted", sweepResult.UnlistedCount)
	compacted, compactErr := service.Compact(ctx, cfg.CompactMinPacks)
	slog.InfoContext(ctx, "Compacted the repositories' packs", "repositories", compacted, "compactAt", cfg.CompactMinPacks)
	return errors.Join(sweepErr, compactErr)
}

// moveObjects copies the store objects move from into the new one, when they move, and logs how many are left: none
// tells the operator that the old store may go.
func moveObjects(ctx context.Context, cfg config.Maintenance, stores *blob.Stores) error {
	if !stores.Moving() {
		return nil
	}
	moveResult, err := stores.Move(ctx)
	if moveResult.Left == 0 && err == nil {
		slog.InfoContext(ctx, "Moved every object: stop naming the old store", "from", blob.Name(cfg.BlobMoveFromURL), "to", blob.Name(cfg.BlobURL), "copied", moveResult.Copied)
		return nil
	}
	slog.InfoContext(ctx, "Moved objects, some left", "from", blob.Name(cfg.BlobMoveFromURL), "to", blob.Name(cfg.BlobURL), "copied", moveResult.Copied, "left", moveResult.Left)
	if err != nil {
		return fmt.Errorf("moving objects from %s: %w", blob.Name(cfg.BlobMoveFromURL), err)
	}
	return nil
}

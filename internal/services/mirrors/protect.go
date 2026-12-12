package mirrors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

// inspects reports whether a sync of c that ends with its remote in sync inspects the remote's protection too: every
// sync of a mirror whose host's adapter protects it, but one a push made due while the protection holds, which leaves
// it to the reconciler's checks rather than call GitHub on every push.
func inspects(c Claimed) bool {
	return c.Host.Protects() && (c.Trigger != TriggerPush || c.Protection != ProtectionEnforced)
}

// protect has GitHub set c's repository as the mirror says, now that it holds wanted, and answers the mirror's
// protection with its reason: Enforced once all of it holds; Broken when the inspection found some of it removed or
// loosened since the last found it whole, which it set back, or when GitHub can't apply it, saying why; and none when
// GitHub couldn't be reached, which keeps the mirror's as it was. A Broken protection alerts its operator until a later
// inspection finds it whole.
func (s *Syncer) protect(ctx context.Context, c Claimed, wanted map[string]string) (Protection, string) {
	app, err := s.github.app(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "Reading the GitHub App to protect a mirror's remote failed", "error", err, "mirror", c.ID)
		return "", ""
	}
	want := GitHubProtection{Private: c.Visibility == VisibilityPrivate}
	if _, ok := wanted["refs/heads/main"]; ok {
		want.DefaultBranch = "main"
	}
	want.Description, want.Homepage = s.about(c)
	loosened, err := s.github.github.Protect(ctx, app, c.GitHubInstallationID, c.GitHubRepositoryID, want)
	var refused *GitHubError
	switch {
	case errors.Is(err, ErrGitHubNotInstalled):
		return ProtectionBroken, reasonNotOnApp
	case errors.As(err, &refused):
		return ProtectionBroken, refused.Message
	case err != nil:
		slog.ErrorContext(ctx, "Protecting a mirror's remote failed", "error", err, "mirror", c.ID)
		return "", ""
	case len(loosened) > 0 && (c.Protection == ProtectionEnforced || c.Protection == ProtectionBroken):
		return ProtectionBroken, "On GitHub, someone removed or loosened " + listed(loosened) +
			". Cobranch set it back; the next check clears this once it finds the protection whole."
	}
	return ProtectionEnforced, ""
}

// about is what a GitHub mirror's repository says of where c's repository lives: its origin as its description, and
// the Console's page of it as its homepage, none while the worker doesn't know the Console's URL.
func (s *Syncer) about(c Claimed) (description, homepage string) {
	return "Mirror of " + s.origin(c) + "; changes go there.", s.page(c)
}

// origin names where c's repository lives: the Console's page of it, or its path on Cobranch while the worker doesn't
// know the Console's URL.
func (s *Syncer) origin(c Claimed) string {
	if page := s.page(c); page != "" {
		return page
	}
	return c.OrgSlug + "/" + c.RepoSlug + " on Cobranch"
}

// page is the Console's page of c's repository, or empty while the worker doesn't know the Console's URL.
func (s *Syncer) page(c Claimed) string {
	if s.settings.ConsoleURL == "" {
		return ""
	}
	return strings.TrimSuffix(s.settings.ConsoleURL, "/") + "/" + url.PathEscape(c.OrgSlug) + "/" + url.PathEscape(c.RepoSlug)
}

// listed is items in a sentence: "a", "a and b", "a, b and c".
func listed(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// stillPrivate reads, before a private GitHub mirror's sync pushes, whether GitHub still has c's repository private: a
// push to a public one would publish the mirror's repository, which no publication check vouched for. It reports
// whether the sync may push, and otherwise how the sync ends: failed, when GitHub can't say, or with the mirror paused
// before pushing, when someone made the repository public, which it has GitHub set back to private (protect) and
// reads again to say whether that took, or that GitHub couldn't say.
func (s *Syncer) stillPrivate(ctx context.Context, c Claimed, wanted map[string]string) (Outcome, bool) {
	app, err := s.github.app(ctx)
	if err != nil {
		return s.failed(ctx, c, true, err), false
	}
	private, err := s.github.github.Private(ctx, app, c.GitHubInstallationID, c.GitHubRepositoryID)
	var refused *GitHubError
	switch {
	case errors.Is(err, ErrGitHubNotInstalled):
		return Outcome{Checked: true, Reason: reasonNotOnApp, DueAt: s.now().Add(s.settings.RetryMax)}, false
	case errors.As(err, &refused):
		return s.failed(ctx, c, true, &RemoteError{Message: refused.Message}), false
	case err != nil:
		return s.failed(ctx, c, true, fmt.Errorf("reading whether GitHub has the repository private: %w", err)), false
	case private:
		return Outcome{}, true
	}
	o := Outcome{Checked: true, Paused: true, Reason: reasonMadePublic}
	o.Protection, o.ProtectionReason = s.protect(ctx, c, wanted)
	private, err = s.github.github.Private(ctx, app, c.GitHubInstallationID, c.GitHubRepositoryID)
	switch {
	case err != nil:
		// The mirror stays paused either way: its reason then asks a person to make sure.
		slog.ErrorContext(ctx, "Reading whether GitHub made a mirror's repository private again failed", "error", err, "mirror", c.ID)
		o.Reason = reasonMaybePublic
	case !private:
		o.Reason = reasonStillPublic
	}
	return o, false
}

// RemoveAttempts is how often the mirror worker tries to let a deleted mirror's remote go before it gives up and
// deletes the mirror all the same: with the default waits between attempts, an hour and a half.
const RemoveAttempts = 10

// The reasons a deleted mirror's remote keeps its protection, which its owner then removes.
const (
	reasonKeptNoApp    = "The installation has no GitHub App to reach the repository with, so it keeps the mirror's rulesets: its owner deletes them on GitHub."
	reasonKeptNotOnApp = "The GitHub App is no longer installed on the repository, so it keeps the mirror's rulesets: its owner deletes them on GitHub."
	reasonKeptGivenUp  = "Cobranch gave up on the GitHub repository after %d attempts, so it keeps the mirror's rulesets: its owner deletes them on GitHub. The last attempt: %s"
)

// remove has GitHub let c's repository go now that c is being deleted, archiving it when c's organization is being
// deleted, and says that c may go: once it has, once nothing can reach the repository any more, or after
// RemoveAttempts that failed, saying why the repository keeps what c applied. A failure before then tries again later,
// as a failed sync does.
func (s *Syncer) remove(ctx context.Context, c Claimed) Outcome {
	err := s.release(ctx, c)
	var refused *GitHubError
	switch {
	case err == nil:
		return Outcome{Removed: true}
	case errors.Is(err, ErrNoGitHubApp):
		return Outcome{Removed: true, Reason: reasonKeptNoApp}
	case errors.Is(err, ErrGitHubNotInstalled):
		return Outcome{Removed: true, Reason: reasonKeptNotOnApp}
	case errors.As(err, &refused):
		err = &RemoteError{Message: refused.Message}
	}
	o := s.failed(ctx, c, false, err)
	if c.Attempts+1 >= RemoveAttempts {
		return Outcome{Removed: true, Reason: fmt.Sprintf(reasonKeptGivenUp, RemoveAttempts, o.Reason)}
	}
	return o
}

// release has GitHub drop c's rulesets and where c's description said the repository lives, and archive the
// repository, saying where it came from, when the repository c mirrors is being deleted, by itself or with its
// organization.
func (s *Syncer) release(ctx context.Context, c Claimed) error {
	app, err := s.github.app(ctx)
	if err != nil {
		return err
	}
	r := GitHubRelease{}
	r.Description, r.Homepage = s.about(c)
	if c.RepoDeleting {
		r.Archived, r.ArchivedDescription = true, "Archived mirror of "+s.origin(c)+", which was deleted."
	}
	if err := s.github.github.Release(ctx, app, c.GitHubInstallationID, c.GitHubRepositoryID, r); err != nil {
		return fmt.Errorf("letting the GitHub repository go: %w", err)
	}
	return nil
}

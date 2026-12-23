package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/agents"
)

// IconsPerPass is the most repositories one RefreshIcons looks at. The rest wait for the next pass.
const IconsPerPass = 100

// MaxIconREADME is the most of a README's text, in bytes, that the model reads to pick its repository's icon. A
// README's opening says what the repository is; the rest would cost more and say little more.
const MaxIconREADME = 16 << 10

// IconStore keeps the repositories' icons, which their organizations' default models pick from their READMEs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/repository-icons.mdx).
type IconStore interface {
	// IconsDue lists at most limit repositories whose icon is due to be picked again: main moved past the commit it was
	// last picked at, or it never was, or its README was read but its organization's default model is no longer the
	// one that picked it. A repository whose last pick failed waits an hour. It reads across organizations.
	IconsDue(ctx context.Context, limit int) ([]IconDue, error)
	// SetIcon records what was found at the commit of main that found names, of the organization's repository.
	SetIcon(ctx context.Context, orgID, repoID uuid.UUID, found IconFound) error
	// MarkIconFailed records that picking the organization's repository's icon failed now, so it waits an hour.
	MarkIconFailed(ctx context.Context, orgID, repoID uuid.UUID) error
	// IconModel finds the organization's default model, with the secret that holds its provider's key and its prices;
	// false when the organization has no default model that counts: one of a provider it has, which the catalog lists.
	IconModel(ctx context.Context, orgID uuid.UUID) (IconModel, bool, error)
	// RecordIconSpend records what a call of the organization's model that picked its repository's icon read, wrote
	// and cost.
	RecordIconSpend(ctx context.Context, orgID, repoID uuid.UUID, m IconModel, u agents.Usage, cost agents.USD) error
}

// IconDue is a repository whose icon is due to be picked again, with its organization, main's head, what was last found
// for it, and its organization's default model now, as provider/model, "" for none.
type IconDue struct {
	OrgID        uuid.UUID
	RepoID       uuid.UUID
	Head         string
	Found        IconFound
	DefaultModel string
}

// IconFound is what was found for a repository at a commit of its main: the README there, by its blob's ID, "" for
// none; the icon picked, by its name in RepositoryIcons, "" for the folder; and the model that picked it, as
// provider/model, "" when no model was asked.
type IconFound struct {
	Commit   string
	README   string
	Icon     string
	PickedBy string
}

// IconModel is an organization's default model, which picks its repositories' icons: its provider and name, the
// secret that holds its provider's key, uuid.Nil once that secret is deleted, and its prices in the catalog, nil when
// the catalog lacks them.
type IconModel struct {
	Provider string
	Model    string
	SecretID uuid.UUID
	Prices   []byte
}

// String is the model as IconFound.PickedBy names it: provider/model.
func (m IconModel) String() string { return m.Provider + "/" + m.Model }

// ObjectReaders opens a repository's objects for work that acts for nobody, such as picking its icon: the Git server,
// in its own process. It checks no permission.
type ObjectReaders interface {
	// OpenObjects opens the repository's objects as they are now. The caller closes the reader.
	OpenObjects(ctx context.Context, repoID uuid.UUID) (ObjectReader, error)
}

// ObjectReader reads one repository's objects as they were when it opened, until it is closed. Its errors are
// Objects': ErrPathNotFound, ErrNotTree, ErrNotBlob or ErrSubmodule for what it doesn't find at a path.
type ObjectReader interface {
	// Tree reads the directory at path in commit.
	Tree(ctx context.Context, commit, path string) (Tree, error)
	// Blob reads the file or symlink at path in commit, its content up to limit bytes.
	Blob(ctx context.Context, commit, path string, limit int64) (Blob, error)
	// Close lets the reader's objects go.
	Close()
}

// SecretOpener opens an organization's secret for Cobranch's own use, such as its provider's key: secrets.Service.
type SecretOpener interface {
	// Open opens the value of the secret id. It checks no permission.
	Open(ctx context.Context, id uuid.UUID) ([]byte, error)
}

// ModelAsker asks an organization's model for one answer, for Cobranch's own use: the models adapter.
type ModelAsker interface {
	// Ask asks the model of provider, with its provider's key, for its answer to prompt under system: its text, and
	// what the call read and wrote.
	Ask(ctx context.Context, provider, model string, key []byte, system, prompt string) (string, agents.Usage, error)
}

// WithIcons has s pick the repositories' icons, reading their objects through readers, opening their organizations'
// providers' keys through keys and asking their models through models, and returns s.
func (s *Service) WithIcons(readers ObjectReaders, keys SecretOpener, models ModelAsker) *Service {
	s.objectReaders, s.iconKeys, s.iconModels = readers, keys, models
	return s
}

// RefreshIcons picks again the icon of each repository whose icon is due, at most IconsPerPass of them: the Git
// servers call it after pushes and every few minutes. It acts for nobody and checks no permission. It goes on past a
// repository that fails, which waits an hour, and returns the failures joined.
func (s *Service) RefreshIcons(ctx context.Context) error {
	if s.objectReaders == nil || s.iconKeys == nil || s.iconModels == nil {
		return nil
	}
	ctx, span := tracer.Start(ctx, "code.Service.RefreshIcons")
	defer span.End()
	due, err := s.store.IconsDue(ctx, IconsPerPass)
	if err != nil {
		return recordFailure(span, "finding the repositories whose icons are due", err)
	}
	span.SetAttributes(attribute.Int("cobranch.icons.due", len(due)))
	var errs []error
	for _, d := range due {
		err := s.refreshIcon(ctx, d)
		if err != nil {
			if markErr := s.store.MarkIconFailed(ctx, d.OrgID, d.RepoID); markErr != nil {
				err = errors.Join(err, markErr)
			}
			errs = append(errs, fmt.Errorf("picking the icon of repository %s at %s: %w", d.RepoID, d.Head, err))
		}
	}
	return recordFailure(span, "picking the icons", errors.Join(errs...))
}

// refreshIcon picks the icon of the repository d names at main's head and records it. It asks the organization's
// default model only when the README changed, or that model didn't pick the icon it has.
func (s *Service) refreshIcon(ctx context.Context, d IconDue) error {
	readmeID, text, err := s.headREADME(ctx, d.RepoID, d.Head)
	if err != nil {
		return err
	}
	found := IconFound{Commit: d.Head, README: readmeID}
	switch {
	case readmeID == "", d.DefaultModel == "":
		// No README says what the repository is, or no model may read it: the folder, until either comes.
	case readmeID == d.Found.README && d.Found.PickedBy == d.DefaultModel:
		found.Icon, found.PickedBy = d.Found.Icon, d.Found.PickedBy
	default:
		if found.Icon, found.PickedBy, err = s.pickIcon(ctx, d, text); err != nil {
			return err
		}
	}
	if err := s.store.SetIcon(ctx, d.OrgID, d.RepoID, found); err != nil {
		return fmt.Errorf("storing the icon %q: %w", found.Icon, err)
	}
	return nil
}

// headREADME reads the README at the root of the repository at commit: its blob's ID and its text, at most
// MaxIconREADME bytes of it. Both are "" when there is no README, or it isn't text.
func (s *Service) headREADME(ctx context.Context, repoID uuid.UUID, commit string) (string, string, error) {
	objects, err := s.objectReaders.OpenObjects(ctx, repoID)
	if err != nil {
		return "", "", fmt.Errorf("opening the repository's objects: %w", err)
	}
	defer objects.Close()
	tree, err := objects.Tree(ctx, commit, "")
	if err != nil {
		return "", "", fmt.Errorf("reading the root directory: %w", err)
	}
	e := readme(tree.Entries)
	if e == nil {
		return "", "", nil
	}
	blob, err := objects.Blob(ctx, commit, e.Path, MaxIconREADME)
	if err != nil {
		return "", "", fmt.Errorf("reading the README %s: %w", e.Path, err)
	}
	if blob.Kind != KindBlob || Binary(blob.Content, blob.Truncated) {
		return "", "", nil
	}
	// A README cut at MaxIconREADME may end inside a character, which goes.
	text := strings.TrimSpace(strings.ToValidUTF8(string(blob.Content), ""))
	if text == "" {
		return "", "", nil
	}
	return e.SHA, text, nil
}

// pickIcon asks the organization's default model to pick one of RepositoryIcons for the README's text, and records
// what the call cost: the icon's name, "" for the folder when the model answers none of them, and the model, as
// provider/model.
func (s *Service) pickIcon(ctx context.Context, d IconDue, text string) (string, string, error) {
	m, ok, err := s.store.IconModel(ctx, d.OrgID)
	switch {
	case err != nil:
		return "", "", fmt.Errorf("finding the organization's default model: %w", err)
	case !ok:
		return "", "", errors.New("the organization has no default model with its provider")
	case m.SecretID == uuid.Nil:
		return "", "", fmt.Errorf("the organization's %s provider has no secret with its key", m.Provider)
	}
	key, err := s.iconKeys.Open(ctx, m.SecretID)
	if err != nil {
		return "", "", fmt.Errorf("opening the key of the organization's %s provider: %w", m.Provider, err)
	}
	answer, usage, err := s.iconModels.Ask(ctx, m.Provider, m.Model, key, iconSystem, iconPrompt(text))
	if err != nil {
		return "", "", fmt.Errorf("asking %s: %w", m, err)
	}
	if err := s.recordIconSpend(ctx, d, m, usage); err != nil {
		return "", "", err
	}
	return iconAnswered(answer), m.String(), nil
}

// recordIconSpend records what the call of m that picked the icon of the repository d names cost, at the catalog's
// prices; nothing but its tokens when the catalog lacks them.
func (s *Service) recordIconSpend(ctx context.Context, d IconDue, m IconModel, u agents.Usage) error {
	var cost agents.USD
	if m.Prices != nil {
		prices, err := agents.ParsePrices(m.Prices)
		if err != nil {
			return fmt.Errorf("reading the prices of %s: %w", m, err)
		}
		cost = max(prices.Cost(m.Provider, u, time.Now()), 0)
	}
	if err := s.store.RecordIconSpend(ctx, d.OrgID, d.RepoID, m, u, cost); err != nil {
		return fmt.Errorf("recording what picking the icon cost: %w", err)
	}
	return nil
}

// iconSystem tells the model what to answer.
const iconSystem = "You pick the icon of a software repository from its README. " +
	"Answer with exactly one icon name from the list you are given, and nothing else: no punctuation, no explanation. " +
	"Pick the icon that best shows what the repository is or does."

// iconPrompt is what the model reads: the icons it may pick, and the README's text.
func iconPrompt(text string) string {
	return "Icons: " + strings.Join(RepositoryIcons, ", ") + "\n\nREADME:\n" + text
}

// iconAnswered is the icon the model's answer names, or "" when it names none of RepositoryIcons. A model may wrap the
// name in quotes or code, or end it with a full stop.
func iconAnswered(answer string) string {
	name := strings.ToLower(strings.Trim(strings.TrimSpace(answer), "`'\".* \n"))
	if _, ok := slices.BinarySearch(RepositoryIcons, name); ok {
		return name
	}
	return ""
}

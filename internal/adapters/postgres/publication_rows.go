package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/publication"
)

var _ publication.Records = (*PublicationStore)(nil)

// rowPage is how many rows a check reads of one kind at a time: a page of the largest, issues' descriptions and
// messages, holds a few MiB.
const rowPage = 200

// rowReader reads one kind of a repository's rows, or of an organization's own, a page at a time, in the
// organization's scope: checkedID is the repository's ID, or the organization's.
type rowReader func(ctx context.Context, q Scope, checkedID uuid.UUID, visit func(publication.Row) error) error

// rowReaders are the readers of each source's rows: the history is the Git server's, and the logs kept of the runs the
// object store's.
var rowReaders = map[publication.Source][]rowReader{
	publication.SourceOrganization: {organizationRows},
	publication.SourceRepository:   {repositoryRows, archivedBranchRows},
	publication.SourceAnnotations:  {annotationRows},
	publication.SourceJobs:         {runRows},
	publication.SourceIssues:       {issueRows, labelRows, issueCommentRows},
	publication.SourceReviews:      {reviewRows, branchCommentRows, branchDescriptionRows},
	publication.SourceDeliveries:   {deliveryRows, environmentRows},
	publication.SourceArtifacts:    {artifactRows, artifactVersionRows},
}

// Walk calls visit with each of the repository's rows that sources name, or the organization's own with the zero
// repoID, a page at a time (publication.Records).
func (s *PublicationStore) Walk(ctx context.Context, orgID, repoID uuid.UUID, sources []publication.Source, visit func(publication.Row) error) error {
	q := s.db.In(orgID)
	checkedID := repoID
	if repoID == uuid.Nil {
		checkedID = orgID
	}
	for _, source := range sources {
		for _, read := range rowReaders[source] {
			if err := read(ctx, q, checkedID, visit); err != nil {
				return fmt.Errorf("reading the rows of %s: %w", source, err)
			}
		}
	}
	return nil
}

// Runs lists the repository's runs, by their IDs (publication.Records).
func (s *PublicationStore) Runs(ctx context.Context, orgID, repoID uuid.UUID) (map[uuid.UUID]publication.Run, error) {
	rows, err := s.db.In(orgID).PublishedRunJobs(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the repository's runs: %w", err)
	}
	out := make(map[uuid.UUID]publication.Run, len(rows))
	for _, r := range rows {
		out[r.ID] = publication.Run{Number: r.Number, JobID: r.JobID}
	}
	return out, nil
}

// paged calls visit with each row of the pages read answers, as row makes it of the page's, from after the zero
// cursor and then after each page's last, until a page is short.
func paged[R any, C any](ctx context.Context, read func(ctx context.Context, after C) ([]R, error), cursor func(R) C,
	row func(R) publication.Row, visit func(publication.Row) error) error {
	var after C
	for {
		page, err := read(ctx, after)
		if err != nil {
			return err
		}
		for _, r := range page {
			if err := visit(row(r)); err != nil {
				return err
			}
		}
		if len(page) < rowPage {
			return nil
		}
		after = cursor(page[len(page)-1])
	}
}

// fields are a row's fields, by their names and what they hold, in the order given.
func fields(namesAndContents ...string) []publication.Field {
	out := make([]publication.Field, 0, len(namesAndContents)/2)
	for i := 0; i+1 < len(namesAndContents); i += 2 {
		out = append(out, publication.Field{Name: namesAndContents[i], Content: []byte(namesAndContents[i+1])})
	}
	return out
}

// jsonText is what a JSON document says, as a person reads it once it is shown: each of its strings, keys and values,
// unescaped, and its other values, each on a line of its own, so that a value a string escapes is found as it is.
// A document that isn't JSON is itself.
func jsonText(doc []byte) string {
	var out bytes.Buffer
	decoder := json.NewDecoder(bytes.NewReader(doc))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return out.String()
		}
		if err != nil {
			return string(doc)
		}
		switch t := token.(type) {
		case string:
			out.WriteString(t)
		case json.Number:
			out.WriteString(t.String())
		case bool:
			out.WriteString(strconv.FormatBool(t))
		default:
			continue
		}
		out.WriteByte('\n')
	}
}

func organizationRows(ctx context.Context, q Scope, orgID uuid.UUID, visit func(publication.Row) error) error {
	o, err := q.PublishedOrganization(ctx, orgID)
	if err != nil {
		return fmt.Errorf("reading the organization: %w", err)
	}
	return visit(publication.Row{Kind: publication.ObjectOrganization, ID: orgID, Fields: fields("slug", o.Slug, "name", o.Name)})
}

func repositoryRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	r, err := q.PublishedRepository(ctx, repoID)
	if err != nil {
		return fmt.Errorf("reading the repository: %w", err)
	}
	return visit(publication.Row{Kind: publication.ObjectRepository, ID: repoID, Fields: fields("slug", r.Slug, "name", r.Name,
		"description", r.Description)})
}

func archivedBranchRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedArchivedBranchesRow, error) {
		return q.PublishedArchivedBranches(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedArchivedBranchesRow) uuid.UUID { return r.ID }, func(r queries.PublishedArchivedBranchesRow) publication.Row {
		return publication.Row{Kind: publication.ObjectBranch, ID: r.ID, Fields: fields("name", r.Name)}
	}, visit)
}

func annotationRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedAnnotationsRow, error) {
		return q.PublishedAnnotations(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedAnnotationsRow) uuid.UUID { return r.ID }, func(r queries.PublishedAnnotationsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectAnnotation, ID: r.ID, Commit: r.Sha, Path: r.Name,
			Fields: fields("name", r.Name, "summary", r.Summary, "link", r.Link)}
	}, visit)
}

// runRows reads the runs, each in the group of its job, so that what each of a job's runs holds, such as a value in
// its definition, is one finding.
func runRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after int64) ([]queries.PublishedRunsRow, error) {
		return q.PublishedRuns(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedRunsRow) int64 { return r.Number }, func(r queries.PublishedRunsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectRun, ID: r.ID, Number: r.Number, Group: r.JobID,
			Fields: fields("trigger", jsonText(r.Trigger), "definition", jsonText(r.Definition), "reason", r.Reason, "steps", r.Steps)}
	}, visit)
}

func issueRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after int32) ([]queries.PublishedIssuesRow, error) {
		return q.PublishedIssues(ctx, &repoID, after, rowPage)
	}, func(r queries.PublishedIssuesRow) int32 { return r.Number }, func(r queries.PublishedIssuesRow) publication.Row {
		return publication.Row{Kind: publication.ObjectIssue, ID: r.ID, Number: int64(r.Number),
			Fields: fields("title", r.Title, "description", r.Description, "activity", jsonText(r.Activity))}
	}, visit)
}

func labelRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	rows, err := q.PublishedLabels(ctx, &repoID)
	if err != nil {
		return fmt.Errorf("listing the labels: %w", err)
	}
	for _, r := range rows {
		if err := visit(publication.Row{Kind: publication.ObjectLabel, ID: r.ID, Path: r.Name,
			Fields: fields("name", r.Name, "description", r.Description)}); err != nil {
			return err
		}
	}
	return nil
}

func issueCommentRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedIssueCommentsRow, error) {
		return q.PublishedIssueComments(ctx, &repoID, after, rowPage)
	}, func(r queries.PublishedIssueCommentsRow) uuid.UUID { return r.ID }, func(r queries.PublishedIssueCommentsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectComment, ID: r.ID, Number: int64(r.IssueNumber), Fields: fields("body", r.Body)}
	}, visit)
}

func branchCommentRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedBranchCommentsRow, error) {
		return q.PublishedBranchComments(ctx, &repoID, after, rowPage)
	}, func(r queries.PublishedBranchCommentsRow) uuid.UUID { return r.ID }, func(r queries.PublishedBranchCommentsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectComment, ID: r.ID, Commit: derefString(r.Sha), Path: r.BranchName, Fields: fields("body", r.Body)}
	}, visit)
}

// branchDescriptionRows reads the branches' descriptions: a live branch's by its name, an archived one's by its ID
// alone, as archivedBranchRows reads its name.
func branchDescriptionRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedBranchDescriptionsRow, error) {
		return q.PublishedBranchDescriptions(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedBranchDescriptionsRow) uuid.UUID { return r.ID }, func(r queries.PublishedBranchDescriptionsRow) publication.Row {
		row := publication.Row{Kind: publication.ObjectBranch, ID: r.ID, Fields: fields("description", r.Description)}
		if !r.Archived {
			row.Path = r.Name
		}
		return row
	}, visit)
}

func reviewRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedReviewsRow, error) {
		return q.PublishedReviews(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedReviewsRow) uuid.UUID { return r.ID }, func(r queries.PublishedReviewsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectReview, ID: r.ID, Commit: r.Sha, Fields: fields("body", r.Body)}
	}, visit)
}

func deliveryRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after int64) ([]queries.PublishedDeliveriesRow, error) {
		return q.PublishedDeliveries(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedDeliveriesRow) int64 { return r.Number }, func(r queries.PublishedDeliveriesRow) publication.Row {
		return publication.Row{Kind: publication.ObjectDelivery, ID: r.ID, Number: r.Number, Fields: fields("trigger", r.Trigger, "reason", r.Reason)}
	}, visit)
}

func environmentRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedEnvironmentsRow, error) {
		return q.PublishedEnvironments(ctx, repoID, after, rowPage)
	}, func(r queries.PublishedEnvironmentsRow) uuid.UUID { return r.ID }, func(r queries.PublishedEnvironmentsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectEnvironment, ID: r.ID, Path: derefString(r.Branch),
			Fields: fields("branch", derefString(r.Branch), "namespace", r.Namespace, "revision", r.Revision, "objects", r.Objects)}
	}, visit)
}

func artifactRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	return paged(ctx, func(ctx context.Context, after uuid.UUID) ([]queries.PublishedArtifactsRow, error) {
		return q.PublishedArtifacts(ctx, &repoID, after, rowPage)
	}, func(r queries.PublishedArtifactsRow) uuid.UUID { return r.ID }, func(r queries.PublishedArtifactsRow) publication.Row {
		return publication.Row{Kind: publication.ObjectArtifact, ID: r.ID, Fields: fields("title", r.Title, "summary", r.Summary)}
	}, visit)
}

// versionPage is how many artifact versions a check reads at a time: a version's body holds up to 1 MiB.
const versionPage = 16

// artifactVersionRows reads every version of the artifacts marked public, each in the group of its artifact, so that
// what many of an artifact's versions hold is one finding, which its oldest version holding it stands for.
func artifactVersionRows(ctx context.Context, q Scope, repoID uuid.UUID, visit func(publication.Row) error) error {
	var after uuid.UUID
	for {
		page, err := q.PublishedArtifactVersions(ctx, &repoID, after, versionPage)
		if err != nil {
			return fmt.Errorf("listing the artifacts' versions: %w", err)
		}
		for _, v := range page {
			row := publication.Row{Kind: publication.ObjectArtifact, ID: v.ArtifactID, Number: int64(v.Number), Group: v.ArtifactID,
				Fields: fields("body", v.Body, "note", v.Note)}
			if v.ObjectKey != nil {
				row.File = &publication.StoredFile{Key: *v.ObjectKey, Size: v.Size}
			}
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(page) < versionPage {
			return nil
		}
		after = page[len(page)-1].ID
	}
}

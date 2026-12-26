package issues

import (
	"context"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// Preview is a draft of an issue's description as an issue shows it once saved: what it is written in, and its HTML
// for Markdown. An empty draft and an MDX one have no HTML, as a saved description doesn't.
type Preview struct {
	Format Format
	HTML   string
}

// Preview renders description, a draft of the description of one of the organization's issues, as the issue shows it
// once saved, and keeps nothing; it takes issues.write, at the organization or on any of its repositories or its issues, as saving a
// description does. orgSlug is the organization's slug, which the draft's links name. Every issue's page is beside the
// organization's other issues, so a draft's relative links resolve the same whichever issue it is for, a new one
// included.
func (s *Service) Preview(ctx context.Context, v Viewer, orgID uuid.UUID, orgSlug, description string) (Preview, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Preview")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	if _, err := s.reachOf(ctx, v, orgID, PermWrite); err != nil {
		return Preview{}, recordFailure(span, "previewing a description", err)
	}
	if err := ValidateDescription(description); err != nil {
		return Preview{}, err
	}
	html, err := s.descriptionHTML(ctx, orgID, orgSlug, "issues/new", description)
	if err != nil {
		return Preview{}, recordFailure(span, "previewing a description", err)
	}
	return Preview{Format: FormatOf(description), HTML: html}, nil
}

package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
)

// ReportImageRoot keeps what a delivery's pod reported of one of its image roots, over what it reported before, at
// the place the delivery planned the root (code.ImageStore). A delivery that no longer renders, or that copies no root
// of that name, is code.ErrNotCopyingImage.
func (s *CodeStore) ReportImageRoot(ctx context.Context, deliveryID uuid.UUID, report code.ImageRootReport) error {
	destinations, err := json.Marshal(append([]code.ImageDestination{}, report.Destinations...))
	if err != nil {
		return fmt.Errorf("writing image root %s's destinations: %w", report.Name, err)
	}
	kept, err := s.db.Of(Deliveries, deliveryID).UpsertImageRoot(ctx, queries.UpsertImageRootParams{DeliveryID: deliveryID, Name: report.Name,
		State: string(report.State), Source: report.Source, SourceDigest: report.SourceDigest, Destinations: destinations})
	if err != nil {
		return fmt.Errorf("keeping delivery %s's report of image root %s: %w", deliveryID, report.Name, err)
	}
	if kept == 0 {
		return code.ErrNotCopyingImage
	}
	return nil
}

// ImageRoots lists what a delivery's pods reported of its image roots, in the order it planned them
// (code.ImageStore).
func (s *CodeStore) ImageRoots(ctx context.Context, deliveryID uuid.UUID) ([]code.ImageRootReport, error) {
	rows, err := s.db.Of(Deliveries, deliveryID).ImageRoots(ctx, deliveryID)
	if err != nil {
		return nil, fmt.Errorf("listing delivery %s's image roots: %w", deliveryID, err)
	}
	reports := make([]code.ImageRootReport, 0, len(rows))
	for _, row := range rows {
		report := code.ImageRootReport{Name: row.Name, State: code.ImageRootState(row.State), Source: row.Source, SourceDigest: row.SourceDigest,
			ReportedAt: row.ReportedAt}
		if err := json.Unmarshal(row.Destinations, &report.Destinations); err != nil {
			return nil, fmt.Errorf("decoding image root %s's destinations: %w", row.Name, err)
		}
		reports = append(reports, report)
	}
	return reports, nil
}

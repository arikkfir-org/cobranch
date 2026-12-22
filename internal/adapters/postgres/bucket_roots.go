package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
)

// ReportBucketRoot keeps what a delivery's pod reported of one of its bucket roots, over what it reported before, at
// the place the delivery planned the root (code.BucketStore). A delivery that no longer renders, or that publishes
// no root of that name, is code.ErrNotPublishingBucket.
func (s *CodeStore) ReportBucketRoot(ctx context.Context, deliveryID uuid.UUID, report code.BucketRootReport) error {
	objects, err := json.Marshal(append([]code.BucketObject{}, report.Objects...))
	if err != nil {
		return fmt.Errorf("writing bucket root %s's objects: %w", report.Name, err)
	}
	counts := report.Counts
	if counts == nil {
		counts = map[code.ObjectState]int{}
	}
	encodedCounts, err := json.Marshal(counts)
	if err != nil {
		return fmt.Errorf("writing bucket root %s's counts: %w", report.Name, err)
	}
	kept, err := s.db.Of(Deliveries, deliveryID).UpsertBucketRoot(ctx, queries.UpsertBucketRootParams{DeliveryID: deliveryID, Name: report.Name,
		State: string(report.State), Source: report.Source, Bucket: report.Bucket, Destination: report.Destination, Counts: encodedCounts, Objects: objects})
	if err != nil {
		return fmt.Errorf("keeping delivery %s's report of bucket root %s: %w", deliveryID, report.Name, err)
	}
	if kept == 0 {
		return code.ErrNotPublishingBucket
	}
	return nil
}

// BucketRoots lists what a delivery's pods reported of its bucket roots, in the order it planned them
// (code.BucketStore).
func (s *CodeStore) BucketRoots(ctx context.Context, deliveryID uuid.UUID) ([]code.BucketRootReport, error) {
	return bucketReports(ctx, s.db.Of(Deliveries, deliveryID).Queries, deliveryID)
}

// bucketReports lists what a delivery's pods reported of its bucket roots, in the order it planned them.
func bucketReports(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID) ([]code.BucketRootReport, error) {
	rows, err := q.BucketRoots(ctx, deliveryID)
	if err != nil {
		return nil, fmt.Errorf("listing delivery %s's bucket roots: %w", deliveryID, err)
	}
	reports := make([]code.BucketRootReport, 0, len(rows))
	for _, row := range rows {
		report := code.BucketRootReport{Name: row.Name, State: code.BucketRootState(row.State), Source: row.Source, Bucket: row.Bucket, Destination: row.Destination,
			ReportedAt: row.ReportedAt}
		if err := json.Unmarshal(row.Counts, &report.Counts); err != nil {
			return nil, fmt.Errorf("decoding bucket root %s's counts: %w", row.Name, err)
		}
		if err := json.Unmarshal(row.Objects, &report.Objects); err != nil {
			return nil, fmt.Errorf("decoding bucket root %s's objects: %w", row.Name, err)
		}
		reports = append(reports, report)
	}
	return reports, nil
}

// keepBuckets keeps the bucket roots a delivery publishes on its row.
func keepBuckets(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID, buckets deliverer.Buckets) error {
	encoded, err := json.Marshal(buckets)
	if err != nil {
		return fmt.Errorf("writing delivery %s's bucket roots: %w", deliveryID, err)
	}
	return wrapIf(q.SetDeliveryBuckets(ctx, encoded, deliveryID), "keeping delivery "+deliveryID.String()+"'s bucket roots")
}

// bucketsOf reads the bucket roots a delivery keeps: nil without any.
func bucketsOf(encoded []byte) (*deliverer.Buckets, error) {
	if encoded == nil {
		return nil, nil
	}
	var buckets deliverer.Buckets
	if err := json.Unmarshal(encoded, &buckets); err != nil {
		return nil, fmt.Errorf("decoding bucket roots: %w", err)
	}
	return &buckets, nil
}

// KeepBuckets keeps a delivery's bucket roots over those its claim planned (deliverer.Store).
func (s *DeliveryStore) KeepBuckets(ctx context.Context, deliveryID uuid.UUID, buckets deliverer.Buckets) error {
	return keepBuckets(ctx, s.db.Everywhere(controllerQueues).Queries, deliveryID, buckets)
}

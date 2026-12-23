package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// ReportTerraformRoot keeps what a delivery's pod reported of one of its Terraform roots, over what it reported
// before, in one transaction (code.TerraformStore). A delivery that ended, or that runs no root of that name, is
// code.ErrNotRunningTerraform. A look whose plan holds changes turns its environment Out of sync: it drifted, and the
// look's apply brings it back.
func (s *CodeStore) ReportTerraformRoot(ctx context.Context, deliveryID uuid.UUID, report code.TerraformRootReport) error {
	return s.db.Of(Deliveries, deliveryID).Transact(ctx, "keeping the Terraform root's report", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.DeliveryTerraform(ctx, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return code.ErrNotRunningTerraform
		}
		if err != nil {
			return fmt.Errorf("reading delivery %s's Terraform roots: %w", deliveryID, err)
		}
		terraform, err := terraformOf(row.Terraform)
		if err != nil {
			return fmt.Errorf("reading delivery %s's Terraform roots: %w", deliveryID, err)
		}
		position := -1
		if terraform != nil {
			position = slices.IndexFunc(terraform.Roots, func(r delivery.TerraformRoot) bool { return r.Name == report.Name })
		}
		if position < 0 {
			return code.ErrNotRunningTerraform
		}
		resources, err := json.Marshal(append([]code.TerraformResource{}, report.Resources...))
		if err != nil {
			return fmt.Errorf("writing Terraform root %s's resources: %w", report.Name, err)
		}
		outputs, err := json.Marshal(append([]code.TerraformOutput{}, report.Outputs...))
		if err != nil {
			return fmt.Errorf("writing Terraform root %s's outputs: %w", report.Name, err)
		}
		err = q.UpsertTerraformRoot(ctx, queries.UpsertTerraformRootParams{DeliveryID: deliveryID, OrgID: row.OrgID, Name: report.Name,
			Position: int32(position), State: string(report.State), AddCount: count32(report.AddCount), //nolint:gosec // a root's place in a short list
			ChangeCount: count32(report.ChangeCount), DestroyCount: count32(report.DestroyCount), Resources: resources, Outputs: outputs})
		if err != nil {
			return fmt.Errorf("keeping delivery %s's report of Terraform root %s: %w", deliveryID, report.Name, err)
		}
		switch kind := code.DeliveryKind(row.Kind); {
		case report.State == code.TerraformPlanned && kind == code.Resync:
			return wrapIf(q.MarkOutOfSync(ctx, row.EnvironmentID), "marking environment "+row.EnvironmentID.String()+" out of sync")
		case report.State == code.TerraformApplying && kind == code.DeliverCommit:
			// From here the environment may hold what this commit's roots apply: its looks plan them, and its teardown
			// destroys them.
			return wrapIf(q.SetEnvironmentTerraform(ctx, row.Terraform, row.EnvironmentID),
				"keeping environment "+row.EnvironmentID.String()+"'s Terraform roots")
		}
		return nil
	})
}

// count32 is a count as its column holds it, the largest it holds at most.
func count32(count int) int32 {
	return int32(min(max(count, 0), math.MaxInt32)) //nolint:gosec // min caps it
}

// TerraformRoots lists what a delivery's pod reported of its Terraform roots, in the order it runs them
// (code.TerraformStore).
func (s *CodeStore) TerraformRoots(ctx context.Context, deliveryID uuid.UUID) ([]code.TerraformRootReport, error) {
	rows, err := s.db.Of(Deliveries, deliveryID).TerraformRoots(ctx, deliveryID)
	if err != nil {
		return nil, fmt.Errorf("listing delivery %s's Terraform roots: %w", deliveryID, err)
	}
	reports := make([]code.TerraformRootReport, 0, len(rows))
	for _, row := range rows {
		report := code.TerraformRootReport{Name: row.Name, State: code.TerraformRootState(row.State), AddCount: int(row.AddCount),
			ChangeCount: int(row.ChangeCount), DestroyCount: int(row.DestroyCount), ReportedAt: row.ReportedAt}
		if err := json.Unmarshal(row.Resources, &report.Resources); err != nil {
			return nil, fmt.Errorf("decoding Terraform root %s's resources: %w", row.Name, err)
		}
		if err := json.Unmarshal(row.Outputs, &report.Outputs); err != nil {
			return nil, fmt.Errorf("decoding Terraform root %s's outputs: %w", row.Name, err)
		}
		reports = append(reports, report)
	}
	return reports, nil
}

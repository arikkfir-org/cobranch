package deliverer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// errLeaseLost is why a pass stops once the controller no longer holds the delivery it works.
var errLeaseLost = errors.New("the controller no longer holds it")

// leaseUntil is when a lease the controller takes now lapses: Lease from now, to the microsecond the database keeps,
// so that KeepLease and ReleaseRoots find it as it was written.
func (s *Service) leaseUntil() time.Time {
	return s.now().Add(s.settings.Lease).Truncate(time.Microsecond)
}

// keepLease runs work while it keeps the controller's lease on a delivery, which it holds until heldUntil, and answers
// until when the lease holds once work is done, with work's error, or errLeaseLost when work stopped for it. Every
// quarter of Lease it holds the delivery for another Lease, and it cancels work's context once it can't: another
// controller holds the delivery, or the lease would lapse before it tries again. A pass that outlived the lease it took
// would otherwise find another controller working the same delivery, each starting the same roots
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/root-causes/2026-12-15-vanished-root-pods.md).
func (s *Service) keepLease(ctx context.Context, deliveryID uuid.UUID, heldUntil time.Time, work func(context.Context) error) (time.Time, error) {
	workCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	kept := make(chan time.Time, 1)
	go func() { kept <- s.renew(ctx, workCtx, cancel, deliveryID, heldUntil) }()
	err := work(workCtx)
	cause := context.Cause(workCtx)
	cancel(nil)
	heldUntil = <-kept
	if errors.Is(cause, errLeaseLost) {
		return heldUntil, errors.Join(err, fmt.Errorf("working delivery %s: %w", deliveryID, cause))
	}
	return heldUntil, err
}

// renew holds a delivery the controller holds until heldUntil for another Lease every quarter of Lease, until workCtx
// ends, and answers until when it holds it. It cancels workCtx for errLeaseLost once the delivery is no longer the
// controller's, or once renewing failed and the lease would lapse before the next try. Its renewals run on ctx, so
// that one in flight as work ends still says where the lease stands.
func (s *Service) renew(ctx, workCtx context.Context, cancel context.CancelCauseFunc, deliveryID uuid.UUID, heldUntil time.Time) time.Time {
	every := s.settings.Lease / 4
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-workCtx.Done():
			return heldUntil
		case <-ticker.C:
		}
		leaseUntil := s.leaseUntil()
		ok, err := s.store.KeepLease(ctx, deliveryID, heldUntil, leaseUntil)
		switch {
		case err == nil && ok:
			heldUntil = leaseUntil
		case err == nil:
			cancel(fmt.Errorf("%w: another controller holds it", errLeaseLost))
			return heldUntil
		case ctx.Err() != nil:
			return heldUntil
		case !s.now().Add(every).Before(heldUntil):
			cancel(fmt.Errorf("%w: keeping its lease failed: %w", errLeaseLost, err))
			return heldUntil
		}
		// A renewal that failed while the lease still holds past the next try is tried again then.
	}
}

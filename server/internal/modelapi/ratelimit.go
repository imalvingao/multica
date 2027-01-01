package modelapi

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// RateLimitClass identifies the caller class charged against the shared
// per-tenant model API request quota. Probes are charged against both the
// shared max_requests_per_minute budget and the dedicated probe budget;
// future outbound inference callers use RateLimitClassInference so both
// directions consume the same shared counter.
type RateLimitClass string

const (
	RateLimitClassProbe     RateLimitClass = "probe"
	RateLimitClassInference RateLimitClass = "inference"
)

// RateLimitReservation is the outcome of one atomic shared quota reservation.
type RateLimitReservation struct {
	Allowed   bool
	TotalUsed int64
	ProbeUsed int64
}

// ReserveRateLimit atomically reserves one request slot in the shared
// per-tenant per-calendar-minute counter inside tx. It fails closed when the
// shared budget or (for probes) the dedicated probe budget is exhausted, and
// leaves the counters unchanged on refusal. Multi-instance callers coordinate
// through the same primary-database row; a transaction rollback releases the
// reservation automatically.
func ReserveRateLimit(ctx context.Context, tx pgx.Tx, tenantID string, class RateLimitClass, sharedPerMinute, probePerMinute int64) (RateLimitReservation, error) {
	if tx == nil || tenantID == "" {
		return RateLimitReservation{}, errors.New("modelapi: rate limit reservation arguments are invalid")
	}
	isProbe := class == RateLimitClassProbe
	if class != RateLimitClassProbe && class != RateLimitClassInference {
		return RateLimitReservation{}, errors.New("modelapi: rate limit class is invalid")
	}
	if sharedPerMinute < 1 || (isProbe && probePerMinute < 1) {
		return RateLimitReservation{}, errors.New("modelapi: rate limit is not configured")
	}
	if !isProbe {
		probePerMinute = 0
	}
	var totalUsed, probeUsed int64
	err := tx.QueryRow(ctx, `
		INSERT INTO model_api_rate_limit_window (tenant_id, window_start, total_used, probe_used, updated_at)
		VALUES ($1::uuid, date_trunc('minute', now()), 1, CASE WHEN $2::boolean THEN 1 ELSE 0 END, now())
		ON CONFLICT (tenant_id, window_start) DO UPDATE SET
			total_used = model_api_rate_limit_window.total_used + 1,
			probe_used = model_api_rate_limit_window.probe_used + CASE WHEN $2::boolean THEN 1 ELSE 0 END,
			updated_at = now()
		WHERE model_api_rate_limit_window.total_used < $3
		  AND (NOT $2::boolean OR model_api_rate_limit_window.probe_used < $4)
		RETURNING total_used, probe_used
	`, tenantID, isProbe, sharedPerMinute, probePerMinute).Scan(&totalUsed, &probeUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return RateLimitReservation{Allowed: false}, nil
	}
	if err != nil {
		return RateLimitReservation{}, err
	}
	return RateLimitReservation{Allowed: true, TotalUsed: totalUsed, ProbeUsed: probeUsed}, nil
}

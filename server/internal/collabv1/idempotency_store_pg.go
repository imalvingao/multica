package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PGIdempotencyStore persists write replay results in collab.request_key so
// multiple server instances sharing PostgreSQL observe the same idempotency
// namespace and replay stored responses instead of re-executing a write.
type PGIdempotencyStore struct {
	db PeopleDB
}

// NewPGIdempotencyStore creates a PostgreSQL-backed IdempotencyStore.
func NewPGIdempotencyStore(db PeopleDB) *PGIdempotencyStore {
	return &PGIdempotencyStore{db: bindTxDB(db)}
}

// BeginTx starts the request transaction that keeps the idempotency
// reservation/result and the handler's database writes atomic.
func (s *PGIdempotencyStore) BeginTx(ctx context.Context) (pgx.Tx, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	beginner, ok := s.db.(planningTxBeginner)
	if !ok {
		return nil, nil
	}
	return beginner.Begin(ctx)
}

type pgIdempotencyResult struct {
	Status      int    `json:"status"`
	ContentType string `json:"content_type,omitempty"`
	Body        string `json:"body,omitempty"`
}

// pgIdempotencyKeys maps the NUL-separated delegation namespace to the
// request_key tenant and a deterministic actor UUID, so human and agent
// delegation keys remain isolated while fitting the shared table schema.
func pgIdempotencyKeys(namespace, key string) (uuid.UUID, uuid.UUID, string, *Error) {
	tenantPart := namespace
	if idx := strings.IndexByte(namespace, 0); idx >= 0 {
		tenantPart = namespace[:idx]
	}
	tenant, err := uuid.Parse(tenantPart)
	if err != nil {
		return uuid.Nil, uuid.Nil, "", ErrInternal()
	}
	sum := sha256.Sum256([]byte(namespace))
	var actor uuid.UUID
	copy(actor[:], sum[:16])
	actor[6] = (actor[6] & 0x0f) | 0x40
	actor[8] = (actor[8] & 0x3f) | 0x80
	return tenant, actor, strings.TrimSpace(key), nil
}

// Begin reserves a request key or returns a completed replay record. A
// conflicting key with another fingerprint, or a reservation still in flight,
// returns 409 KEY_REUSED.
func (s *PGIdempotencyStore) Begin(ctx context.Context, namespace, key, fingerprint string) (*IdempotencyRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	tenant, actor, trimmedKey, aerr := pgIdempotencyKeys(namespace, key)
	if aerr != nil {
		return nil, aerr
	}
	if trimmedKey == "" || len(trimmedKey) > 255 {
		return nil, ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key is invalid")
	}
	var replay *IdempotencyRecord
	aerr = pgSyncWithTx(ctx, s.db, func(tx pgx.Tx) *Error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO collab.request_key (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
				created_by, updated_by, created_at, updated_at, actor, key, hash, result
			)
			VALUES (gen_random_uuid(), $1::uuid, 'tenant', NULL, NULL, $1::uuid, 1,
				$2::uuid, $2::uuid, now(), now(), $2::uuid, $3, $4, '{}'::jsonb)
			ON CONFLICT (tenant_id, actor, key) DO NOTHING`,
			uuidArg(tenant), uuidArg(actor), trimmedKey, fingerprint)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var storedHash, resultRaw string
		if err := tx.QueryRow(ctx, `
			SELECT hash, result::text FROM collab.request_key
			WHERE tenant_id = $1::uuid AND actor = $2::uuid AND key = $3
			FOR UPDATE`, uuidArg(tenant), uuidArg(actor), trimmedKey).Scan(&storedHash, &resultRaw); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if storedHash != fingerprint {
			return ErrKeyReused()
		}
		var result pgIdempotencyResult
		if strings.TrimSpace(resultRaw) != "" {
			if err := json.Unmarshal([]byte(resultRaw), &result); err != nil {
				return ErrInternal()
			}
		}
		if result.Status == 0 {
			return ErrKeyReused()
		}
		body, err := base64.StdEncoding.DecodeString(result.Body)
		if err != nil {
			return ErrInternal()
		}
		replay = &IdempotencyRecord{
			Fingerprint: fingerprint,
			Status:      result.Status,
			ContentType: result.ContentType,
			Body:        body,
		}
		return nil
	})
	if aerr != nil {
		return nil, aerr
	}
	return replay, nil
}

// Complete stores a successful handler response for cross-instance replay.
// When ctx carries the request transaction, the stored result commits atomically
// with the handler's business writes, so a crash cannot leave an empty
// reservation beside committed state.
func (s *PGIdempotencyStore) Complete(ctx context.Context, namespace, key, fingerprint string, status int, contentType string, body []byte) *Error {
	if s == nil || s.db == nil || status < 200 || status >= 300 {
		return nil
	}
	tenant, actor, trimmedKey, aerr := pgIdempotencyKeys(namespace, key)
	if aerr != nil {
		return aerr
	}
	payload, err := json.Marshal(pgIdempotencyResult{
		Status:      status,
		ContentType: contentType,
		Body:        base64.StdEncoding.EncodeToString(body),
	})
	if err != nil {
		return ErrInternal()
	}
	tag, err := s.db.Exec(ctx, `
		UPDATE collab.request_key
		SET result = $1::jsonb, rev = rev + 1, updated_by = $2::uuid, updated_at = now()
		WHERE tenant_id = $3::uuid AND actor = $2::uuid AND key = $4 AND hash = $5`,
		string(payload), uuidArg(actor), uuidArg(tenant), trimmedKey, fingerprint)
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	if tag.RowsAffected() != 1 {
		return ErrInternal()
	}
	return nil
}

// Abort releases an in-flight reservation so a failed request can be retried
// with the same key. Completed results are never removed.
func (s *PGIdempotencyStore) Abort(ctx context.Context, namespace, key, fingerprint string) *Error {
	if s == nil || s.db == nil {
		return nil
	}
	tenant, actor, trimmedKey, aerr := pgIdempotencyKeys(namespace, key)
	if aerr != nil {
		return aerr
	}
	if _, err := s.db.Exec(ctx, `
		DELETE FROM collab.request_key
		WHERE tenant_id = $1::uuid AND actor = $2::uuid AND key = $3
		  AND hash = $4 AND result = '{}'::jsonb`,
		uuidArg(tenant), uuidArg(actor), trimmedKey, fingerprint); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

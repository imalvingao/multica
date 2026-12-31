package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// SplitPolicyStore reads and writes template split policy versions. Template
// policy configuration is versioned per template: every accepted PUT creates a
// new rev row so existing progress keeps its policy_rev.
type SplitPolicyStore interface {
	SplitPolicyReader
	SavePolicy(ctx context.Context, scope Scope, templateID string, expectedRev int64, cfg SplitPolicyConfig, actor string, now time.Time) (SplitPolicy, *Error)
}

// SplitDefaultPolicyRev is the revision reported for a template that has no
// stored split policy override yet. The default configuration is documented in
// the split.v1 contract and is not persisted until a template admin saves it.
const SplitDefaultPolicyRev int64 = 1

// SplitPolicyReader reads the latest split policy revision for a template.
// Missing policies resolve to the documented default configuration at
// SplitDefaultPolicyRev; internal failures fail closed with an error.
type SplitPolicyReader interface {
	LatestPolicy(ctx context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error)
}

// cloneSplitPolicyConfig returns a deep copy so callers cannot mutate stored
// policy maps through a returned configuration.
func cloneSplitPolicyConfig(cfg SplitPolicyConfig) SplitPolicyConfig {
	out := SplitPolicyConfig{
		Enabled:           cfg.Enabled,
		Agents:            SplitPolicyAgents{},
		StoryToEpic:       map[string]string{},
		EpicToRequirement: map[string]string{},
	}
	if cfg.Agents.Epic != nil {
		v := *cfg.Agents.Epic
		out.Agents.Epic = &v
	}
	if cfg.Agents.Story != nil {
		v := *cfg.Agents.Story
		out.Agents.Story = &v
	}
	if cfg.Agents.Issue != nil {
		v := *cfg.Agents.Issue
		out.Agents.Issue = &v
	}
	for k, v := range cfg.StoryToEpic {
		out.StoryToEpic[k] = v
	}
	for k, v := range cfg.EpicToRequirement {
		out.EpicToRequirement[k] = v
	}
	return out
}

type memorySplitPolicyRow struct {
	rev    int64
	config SplitPolicyConfig
}

// MemorySplitPolicyReader is a concurrency-safe in-memory policy reader for
// tests and the contract harness.
type MemorySplitPolicyReader struct {
	mu   sync.RWMutex
	rows map[string]memorySplitPolicyRow
}

func NewMemorySplitPolicyReader() *MemorySplitPolicyReader {
	return &MemorySplitPolicyReader{rows: map[string]memorySplitPolicyRow{}}
}

func splitPolicyKey(tenantID, templateID string) string {
	return tenantID + "\x00" + templateID
}

// SetPolicy seeds or replaces a template policy version for tests.
func (s *MemorySplitPolicyReader) SetPolicy(tenantID, templateID string, rev int64, cfg SplitPolicyConfig) {
	if s == nil {
		return
	}
	if rev < 1 {
		rev = 1
	}
	s.mu.Lock()
	s.rows[splitPolicyKey(tenantID, templateID)] = memorySplitPolicyRow{rev: rev, config: cloneSplitPolicyConfig(cfg)}
	s.mu.Unlock()
}

// SavePolicy creates the next in-memory policy revision for a template.
func (s *MemorySplitPolicyReader) SavePolicy(_ context.Context, scope Scope, templateID string, expectedRev int64, cfg SplitPolicyConfig, _ string, _ time.Time) (SplitPolicy, *Error) {
	if s == nil {
		return SplitPolicy{}, ErrInternal()
	}
	if scope.TenantID == "" || !ValidUUID(scope.TenantID) {
		return SplitPolicy{}, ErrInvalidField("scope", "valid scope is required")
	}
	if !ValidUUID(templateID) {
		return SplitPolicy{}, ErrInvalidField("template_id", "template_id must be a UUID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := splitPolicyKey(scope.TenantID, templateID)
	currentRev := SplitDefaultPolicyRev
	if row, ok := s.rows[key]; ok {
		currentRev = row.rev
	}
	if expectedRev < 1 || expectedRev != currentRev {
		return SplitPolicy{}, ErrRevConflict("")
	}
	cfg = cloneSplitPolicyConfig(cfg)
	s.rows[key] = memorySplitPolicyRow{rev: expectedRev + 1, config: cfg}
	return SplitPolicy{Rev: expectedRev + 1, Config: cloneSplitPolicyConfig(cfg)}, nil
}

func (s *MemorySplitPolicyReader) LatestPolicy(_ context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error) {
	if s == nil {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	s.mu.RLock()
	row, ok := s.rows[splitPolicyKey(tenantID, templateID)]
	s.mu.RUnlock()
	if !ok {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	return row.rev, cloneSplitPolicyConfig(row.config), nil
}

// PGSplitPolicyReader reads the newest collab.split_policy row for a template.
type PGSplitPolicyReader struct {
	db PGExecutor
}

func NewPGSplitPolicyReader(db PGExecutor) *PGSplitPolicyReader {
	return &PGSplitPolicyReader{db: bindTxDB(db)}
}

func (s *PGSplitPolicyReader) LatestPolicy(ctx context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error) {
	if s == nil || s.db == nil || !ValidUUID(tenantID) || !ValidUUID(templateID) {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	var rev int64
	var raw []byte
	err := s.db.QueryRow(ctx, `
		SELECT rev, config
		FROM collab.split_policy
		WHERE tenant_id = $1::uuid AND template_id = $2::uuid
		ORDER BY rev DESC
		LIMIT 1
	`, tenantID, templateID).Scan(&rev, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	if err != nil {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	var cfg SplitPolicyConfig
	if uerr := json.Unmarshal(raw, &cfg); uerr != nil {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	if verr := cfg.Validate(); verr != nil {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	if rev < 1 {
		rev = SplitDefaultPolicyRev
	}
	return rev, cfg, nil
}

// PGSplitPolicyStore reads and saves template split policy versions in the
// isolated collab schema.
type PGSplitPolicyStore struct {
	reader *PGSplitPolicyReader
	db     PGExecutor
	tx     PGTxBeginner
}

func NewPGSplitPolicyStore(db PGExecutor) *PGSplitPolicyStore {
	tx, _ := db.(PGTxBeginner)
	return &PGSplitPolicyStore{reader: NewPGSplitPolicyReader(db), db: bindTxDB(db), tx: tx}
}

func (s *PGSplitPolicyStore) LatestPolicy(ctx context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error) {
	return s.reader.LatestPolicy(ctx, tenantID, templateID)
}

func (s *PGSplitPolicyStore) SavePolicy(ctx context.Context, scope Scope, templateID string, expectedRev int64, cfg SplitPolicyConfig, actor string, now time.Time) (SplitPolicy, *Error) {
	if s == nil || s.db == nil {
		return SplitPolicy{}, ErrInternal()
	}
	if contextTxFrom(ctx) == nil && s.tx != nil {
		tx, txErr := s.tx.Begin(ctx)
		if txErr != nil || tx == nil {
			return SplitPolicy{}, ErrInternal()
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback(context.Background())
			}
		}()
		saved, serr := s.savePolicy(withContextTx(ctx, tx), scope, templateID, expectedRev, cfg, actor, now)
		if serr != nil {
			return SplitPolicy{}, serr
		}
		if err := tx.Commit(ctx); err != nil {
			return SplitPolicy{}, ErrInternal()
		}
		committed = true
		return saved, nil
	}
	return s.savePolicy(ctx, scope, templateID, expectedRev, cfg, actor, now)
}

func (s *PGSplitPolicyStore) savePolicy(ctx context.Context, scope Scope, templateID string, expectedRev int64, cfg SplitPolicyConfig, actor string, now time.Time) (SplitPolicy, *Error) {
	if err := scope.Validate(); err != nil {
		return SplitPolicy{}, err
	}
	if !ValidUUID(templateID) {
		return SplitPolicy{}, ErrInvalidField("template_id", "template_id must be a UUID")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	lockKey := scope.TenantID + "|split_policy|" + templateID
	if _, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return SplitPolicy{}, ErrInternal()
	}
	var currentRev int64
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(MAX(rev), 0) FROM collab.split_policy
		WHERE tenant_id = $1::uuid AND template_id = $2::uuid`, scope.TenantID, templateID).Scan(&currentRev); err != nil {
		return SplitPolicy{}, ErrInternal()
	}
	if currentRev < 1 {
		currentRev = SplitDefaultPolicyRev
	}
	if expectedRev < 1 || expectedRev != currentRev {
		return SplitPolicy{}, ErrRevConflict("")
	}
	nextRev := currentRev + 1
	raw, merr := json.Marshal(cfg)
	if merr != nil {
		return SplitPolicy{}, ErrInternal()
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO collab.split_policy (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		template_id, config
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, $6,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::jsonb
	)`,
		scope.TenantID, string(scope.Kind), nullableScopeUUID(scope.WorkspaceID), nullableScopeUUID(scope.ProjectID), scope.ScopeKey(), nextRev,
		syncActorUUID(actor), now.UTC(), templateID, raw); err != nil {
		return SplitPolicy{}, ErrInternal()
	}
	return SplitPolicy{Rev: nextRev, Config: cloneSplitPolicyConfig(cfg)}, nil
}

var (
	_ SplitPolicyReader = (*MemorySplitPolicyReader)(nil)
	_ SplitPolicyReader = (*PGSplitPolicyReader)(nil)
	_ SplitPolicyStore  = (*MemorySplitPolicyReader)(nil)
	_ SplitPolicyStore  = (*PGSplitPolicyStore)(nil)
)

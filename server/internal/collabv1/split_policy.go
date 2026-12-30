package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
)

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

var (
	_ SplitPolicyReader = (*MemorySplitPolicyReader)(nil)
	_ SplitPolicyReader = (*PGSplitPolicyReader)(nil)
)

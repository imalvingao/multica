package handler

import (
	"context"
	"fmt"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// collabSplitLLMChangeRecorder persists operator + change summary for shared
// external split configuration publication. It never receives secret values;
// the state record carries only non-secret digest and generation facts.
type collabSplitLLMChangeRecorder struct {
	audit collabv1.AuditSink
}

func (r collabSplitLLMChangeRecorder) RecordSplitLLMConfigChange(ctx context.Context, rec splitllm.ChangeRecord) error {
	if r.audit == nil {
		return fmt.Errorf("splitllm change audit sink is unavailable")
	}
	r.audit.Record(ctx, collabv1.AuditRecord{
		OccurredAt: rec.At,
		Category:   "split",
		Action:     "split.llm.config.change",
		ActorType:  "operator",
		ActorID:    rec.Operator,
		TargetType: "split_llm_config",
		TargetID:   "current",
		Result:     "success",
		Metadata: map[string]any{
			"operator":       rec.Operator,
			"change_summary": rec.ChangeSummary,
			"before": map[string]any{
				"enabled":    rec.Before.Enabled,
				"generation": rec.Before.Generation,
				"digest":     rec.Before.Digest,
				"rev":        rec.Before.Rev,
			},
			"after": map[string]any{
				"enabled":    rec.After.Enabled,
				"generation": rec.After.Generation,
				"digest":     rec.After.Digest,
				"rev":        rec.After.Rev,
			},
		},
	})
	return nil
}

func splitLLMJobFacts(job splitllm.Job) collabv1.SplitExternalCallFacts {
	return collabv1.SplitExternalCallFacts{
		TenantID:       job.TenantID,
		WorkspaceID:    job.WorkspaceID,
		ProjectID:      job.ProjectID,
		BatchID:        job.BatchID,
		AttemptID:      job.AttemptID,
		CallID:         job.CallID,
		Step:           job.Step,
		Attempt:        job.Attempt,
		ProfileID:      job.ProfileID,
		AgentID:        job.AgentID,
		Model:          job.Model,
		TemplateDigest: job.TemplateDigest,
		Generation:     job.Generation,
		PolicyRev:      job.PolicyRev,
		SourceKind:     job.SourceKind,
		SourceID:       job.SourceID,
		SourceRev:      job.SourceRev,
		SnapshotHash:   job.SnapshotHash,
		BaselineID:     job.BaselineID,
	}
}

// splitLLMGuarder revalidates external calls through the configuration adapter
// before send and before write-back.
type splitLLMGuarder struct {
	adapter *collabv1.SplitExternalConfigAdapter
}

func (g splitLLMGuarder) authorize(ctx context.Context, job splitllm.Job, phase string) error {
	if g.adapter == nil {
		return fmt.Errorf("split external guard is unavailable")
	}
	if err := g.adapter.RevalidateSplitExternalCall(ctx, splitLLMJobFacts(job), phase); err != nil {
		return fmt.Errorf("split external %s revalidation failed: %s", phase, err.Code)
	}
	return nil
}

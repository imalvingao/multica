package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/notice"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// RegisterCollabV1Routes is the single router integration point for the
// collaboration domain contract v0.1. It must run inside the standard
// authenticated REST group so platform credentials, rate limiting and request
// metadata behave like every other authenticated endpoint.
//
// The new domain stays closed in legacy tenant mode (no effective tenant
// context). Implementation slices register their contract endpoints on the
// handle kept on the Handler, so router.go changes once.
func (h *Handler) RegisterCollabV1Routes(r chi.Router) {
	if !tenantSaaSEnabled() {
		return
	}
	// Upstream wiring dependencies:
	//   - Requirements: authoritative requirement reader from the requirement
	//     slice (T-01a). Nil intentionally fails closed, so resolve rejects
	//     until that reader is injected; nomination routes return an internal
	//     error instead of trusting client-supplied requirement data.
	//   - GateConfig: trusted stage-gate config from the template/gate slice.
	//     Nil means no gate is exempt and resolution evaluates gate.vote.
	//   - Policies and Planning use the durable collab tables from the slice-05
	//     migration (collab.policy, collab.iteration, collab.release).
	//   - Idempotency uses the durable collab.request_key table so replay is
	//     shared across server instances.
	policyStore := collabv1.NewPGPolicyStore(h.DB)
	requirements := h.CollabV1Requirements
	if requirements == nil {
		requirements = collabv1.NewPGRequirementReader(h.DB)
	}
	auditSink := collabv1.NewDBAuditSink(h.DB)
	syncStore := collabv1.NewPGSyncStore(h.DB)
	h.CollabV1 = collabv1.Mount(r, collabv1.Deps{
		Directory:      collabv1.NewPGDirectory(h.DB),
		Policies:       policyStore,
		PolicyAdmin:    policyStore,
		Idempotency:    collabv1.NewPGIdempotencyStore(h.DB),
		Audit:          auditSink,
		People:         collabv1.NewPGPeopleStore(h.DB),
		Planning:       collabv1.NewPGPlanningStore(h.DB),
		Sync:           syncStore,
		GateConfig:     h.CollabV1GateConfig,
		Requirements:   requirements,
		ReleaseContent: h.CollabV1ReleaseContent,
		TenantModeOn:   tenantSaaSEnabled,
	})
	eventStore := trace.NewPGEventStore(h.DB, h.TxStarter)
	traceSvc := trace.NewService(
		eventStore,
		trace.NewPGRelationStore(h.DB),
		trace.NewPGAuditQuery(h.DB),
		auditSink,
		nil,
	)
	traceSvc.Now = time.Now
	traceSvc.Tx = h.TxStarter
	noticeSvc := notice.NewService(notice.NewPGStore(h.DB), eventStore, h.CollabV1.Authorizer(), auditSink)
	noticeSvc.Now = time.Now
	// Subscriber handles both regular and failure events inside the event
	// transaction, writing the consumer marker and all recipient outbox rows
	// atomically with the immutable event.
	traceSvc.Subscriber = noticeSvc
	h.CollabNoticeWorker = noticeSvc
	requirementEventAppender := trace.NewRequirementEventAdapter(traceSvc)
	templateStore := collabv1.NewPGTemplateStoreWithTx(h.DB, h.TxStarter)
	reqStore := collabv1.NewPGRequirementStoreWithTx(h.DB, h.TxStarter)
	noteStore := collabv1.NewPGNoteStore(h.DB)
	reviewStore := collabv1.NewPGReviewStore(h.DB)
	attachmentStore := collabv1.NewPGAttachmentStore(h.DB)
	baselineStore := collabv1.NewPGBaselineStoreWithTx(h.DB, h.TxStarter)
	changeStore := collabv1.NewPGChangeStoreWithTx(h.DB, h.TxStarter)
	epicStore := collabv1.NewPGEpicStoreWithTx(h.DB, h.TxStarter)
	solutionStore := collabv1.NewPGSolutionStoreWithTx(h.DB, h.TxStarter)
	storyStore := collabv1.NewPGStoryStoreWithTx(h.DB, h.TxStarter)
	templateService := collabv1.RegisterTemplateRoutes(h.CollabV1, templateStore)
	handoverStore := collabv1.NewPGHandoverStoreWithTx(h.DB, h.TxStarter)
	handoverService := collabv1.RegisterHandoverRoutes(h.CollabV1, collabv1.HandoverDeps{
		Handovers:    handoverStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Notes:        noteStore,
		Events:       requirementEventAppender,
	})
	requirementService := collabv1.RegisterRequirementRoutes(h.CollabV1, collabv1.RequirementDeps{
		Requirements: reqStore,
		Templates:    templateStore,
		Notes:        noteStore,
		Attachments:  attachmentStore,
		Reviews:      reviewStore,
		Handover:     handoverService,
		Baselines:    baselineStore,
		Events:       requirementEventAppender,
		Tx:           h.TxStarter,
	})
	gateStore := collabv1.NewPGGateStoreWithTx(h.DB, h.TxStarter)
	gateService := collabv1.RegisterGateRoutes(h.CollabV1, collabv1.GateDeps{
		Gates:        gateStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Audit:        auditSink,
	})
	requirementService.Gates = gateService
	handoverService.Gates = gateService
	collabv1.RegisterAcceptanceRoutes(h.CollabV1, collabv1.AcceptanceDeps{
		Acceptances:  collabv1.NewPGAcceptanceStoreWithTx(h.DB, h.TxStarter),
		Requirements: reqStore,
		Templates:    templateStore,
		Gates:        gateStore,
		Baselines:    baselineStore,
		Audit:        auditSink,
	})
	collabv1.RegisterBaselineRoutes(h.CollabV1, collabv1.BaselineDeps{
		Requirements: reqStore,
		Baselines:    baselineStore,
		Reviews:      reviewStore,
		Templates:    templateStore,
	})
	collabv1.RegisterChangeRoutes(h.CollabV1, collabv1.ChangeDeps{Requirements: reqStore, Baselines: baselineStore, Changes: changeStore})
	collabv1.RegisterEpicRoutes(h.CollabV1, collabv1.EpicDeps{
		Epics:        epicStore,
		Baselines:    baselineStore,
		Requirements: reqStore,
		Solutions:    solutionStore,
		Stories:      storyStore,
	})
	collabv1.RegisterSolutionRoutes(h.CollabV1, collabv1.SolutionDeps{
		Solutions:   solutionStore,
		Epics:       epicStore,
		Attachments: attachmentStore,
		Stories:     storyStore,
	})
	storyUpstream := collabv1.NewPGStoryUpstreamPort(h.DB)
	storyUpstreamForRoutes := collabv1.StoryIssuePort(storyUpstream)
	var splitIssuePort *collabSplitIssuePort
	splitIssueAvailable := h.IssueService != nil && h.DB != nil
	if splitIssueAvailable {
		splitIssuePort = newCollabSplitIssuePort(h)
		storyUpstreamForRoutes = &collabStoryUpstream{
			PGStoryUpstreamPort: storyUpstream,
			creator:             splitIssuePort,
		}
	}
	collabv1.RegisterStoryRoutes(h.CollabV1, collabv1.StoryDeps{
		Stories:      storyStore,
		Epics:        epicStore,
		Solutions:    solutionStore,
		Baselines:    baselineStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Planning:     collabv1.NewPGPlanningStore(h.DB),
		Upstream:     storyUpstreamForRoutes,
		UpstreamPG:   storyUpstream,
		Tx:           h.TxStarter,
	})
	splitPolicyStore := collabv1.NewPGSplitPolicyStore(h.DB)
	splitSync := collabv1.NewPGSplitSync(h.DB)
	templateService.Policies = splitPolicyStore
	splitBatches := collabv1.NewPGSplitBatchStoreWithTx(h.DB, h.TxStarter)
	splitQueue := collabv1.NewPGSplitLayerQueue(h.DB)
	splitExternalQueue := collabv1.NewPGSplitExternalLayerQueue(h.DB)
	splitGuard := collabv1.NewPGSplitClaimGuard(h.DB, h.TxStarter, h.splitClaimAuthorizer())
	splitScheduler := collabv1.NewSplitScheduler(collabv1.SplitSchedulerDeps{
		Batches:       splitBatches,
		Queue:         splitQueue,
		ExternalQueue: splitExternalQueue,
		Tasks:         splitCandidateTaskDispatcher{tasks: h.TaskService},
		Audit:         auditSink,
		AuthorizeDispatch: func(ctx context.Context, job collabv1.SplitLayerJob) *collabv1.Error {
			return splitGuard.AuthorizeClaim(ctx, collabv1.SplitClaimInput{
				TenantID:    job.TenantID,
				WorkspaceID: job.WorkspaceID,
				ProjectID:   job.ProjectID,
				ScopeKind:   job.ScopeKind,
				ScopeKey:    job.ScopeKey,
				BatchID:     job.BatchID,
				Step:        job.Step,
				Attempt:     job.Attempt,
				AgentID:     job.AgentID,
				InitiatorID: job.Actor,
			})
		},
	})
	h.CollabSplitScheduler = splitScheduler
	splitWriters := map[string]collabv1.SplitTargetWriter{
		collabv1.SplitKindEpic:  collabv1.NewSplitEpicWriter(h.DB),
		collabv1.SplitKindStory: collabv1.NewSplitStoryWriter(h.DB),
	}
	splitAgents := collabv1.NewPGSplitAgentDirectory(h.DB)
	splitWorkspaceConfig := collabv1.NewPGSplitWorkspaceConfigReader(h.DB)
	splitIssueSupported := func() bool { return splitIssueAvailable }
	splitDeps := collabv1.SplitDeps{
		Requirements:    reqStore,
		Templates:       templateStore,
		Reviews:         reviewStore,
		Baselines:       baselineStore,
		Handovers:       handoverStore,
		Epics:           epicStore,
		Stories:         storyStore,
		Solutions:       solutionStore,
		Attachments:     attachmentStore,
		Policies:        splitPolicyStore,
		Agents:          splitAgents,
		Capability:      collabv1.NewPGSplitAgentCapabilityChecker(h.DB),
		WorkspaceConfig: splitWorkspaceConfig,
		Issues:          storyUpstream,
		Audit:           auditSink,
		Batches:         splitBatches,
		Writers:         splitWriters,
		Generator:       splitScheduler,
		SourceLocker:    collabv1.NewPGSplitSourceLocker(h.DB),
		IssueSupported:  splitIssueSupported,
		Progress:        collabv1.NewPGSplitProgressReader(h.DB),
		StateSync:       splitSync,
	}
	var splitLLMLocalConfig func() (splitllm.Config, error)
	var splitLLMState splitllm.StateStore
	splitTenantMode := h.splitTenantModeRequested()
	if !splitTenantMode {
		splitLLMConfig, splitLLMConfigErr := splitllm.LoadFromEnv()
		splitLLMLocalConfig = func() (splitllm.Config, error) {
			return splitLLMConfig, splitLLMConfigErr
		}
		splitLLMState = splitllm.NewPGStateStore(h.DB, h.TxStarter, collabSplitLLMChangeRecorder{audit: auditSink})
	}
	splitExternalResolver := &collabv1.SplitEligibilityResolver{
		Requirements: reqStore,
		Templates:    templateStore,
		Reviews:      reviewStore,
		Baselines:    baselineStore,
		Handovers:    handoverStore,
		Epics:        epicStore,
		Stories:      storyStore,
		Solutions:    solutionStore,
		Attachments:  attachmentStore,
		Policies:     splitPolicyStore,
		Issues:       storyUpstream,
		Authz:        h.CollabV1.Authorizer(),
	}
	splitExternalGuard := &collabv1.SplitGuard{
		Authz:         h.CollabV1.Authorizer(),
		Resolver:      splitExternalResolver,
		Directory:     splitAgents,
		Capability:    splitDeps.Capability,
		Config:        splitWorkspaceConfig,
		IssueProjects: splitDeps.IssueProjects,
	}
	splitProtectedTargets, splitProtectedTargetsErr := collabv1.LoadSplitProtectedTargetsFromEnv()
	tenantSplitWiring := tenantSplitLLMWiring{}
	if splitTenantMode {
		tenantSplitWiring = h.buildTenantSplitLLMWiring(splitBatches)
	}
	splitExternalAdapterOpts := collabv1.SplitExternalConfigAdapter{
		Authz:               h.CollabV1.Authorizer(),
		Resolver:            splitExternalResolver,
		Guard:               splitExternalGuard,
		Config:              splitWorkspaceConfig,
		Directory:           splitAgents,
		IssueSupported:      splitIssueSupported,
		BannedAgents:        splitProtectedTargets.AgentIDs,
		BannedGroups:        splitProtectedTargets.GroupIDs,
		ProtectedTargetsErr: splitProtectedTargetsErr,
		Batches:             splitBatches,
	}
	if splitTenantMode {
		splitExternalAdapterOpts.TenantResolver = tenantSplitWiring.resolver
	} else {
		splitExternalAdapterOpts.LocalConfig = splitLLMLocalConfig
		splitExternalAdapterOpts.State = splitLLMState
	}
	splitExternalAdapter := collabv1.NewSplitExternalConfigAdapter(splitExternalAdapterOpts)
	splitDeps.ExternalConfig = splitExternalAdapter
	splitDeps.ExternalOptions = splitExternalAdapter
	splitDeps.ExternalBindings = splitExternalAdapter
	splitLLMGuard := splitLLMGuarder{adapter: splitExternalAdapter}
	splitExternalBridge := collabv1.NewSplitExternalWorkerBridge(splitScheduler, splitBatches, splitExternalQueue)
	splitExternalBridge.RevalidateWriteBack = func(ctx context.Context, facts collabv1.SplitExternalCallFacts) *collabv1.Error {
		return splitExternalAdapter.RevalidateSplitExternalCall(ctx, facts, "writeback")
	}
	splitLLMWorkerOpts := splitllm.WorkerOptions{
		Invoker: splitllm.NewAdapter(splitllm.AdapterOptions{}),
		Source:  splitExternalBridge,
		Locker:  splitExternalBridge,
		Writer:  splitExternalBridge,
		Acker:   splitExternalBridge,
		Guard: splitllm.Guard{
			AuthorizeSend: func(ctx context.Context, job splitllm.Job) error {
				return splitLLMGuard.authorize(ctx, job, "send")
			},
			AuthorizeWriteBack: func(ctx context.Context, job splitllm.Job) error {
				return splitLLMGuard.authorize(ctx, job, "writeback")
			},
		},
	}
	if splitTenantMode {
		splitLLMWorkerOpts.TenantGate = tenantSplitWiring.gate
		splitLLMWorkerOpts.Secrets = tenantSplitWiring.secrets
	} else {
		splitLLMWorkerOpts.LocalConfig = splitLLMLocalConfig
		splitLLMWorkerOpts.State = splitLLMState
		splitLLMWorkerOpts.Secrets = splitllm.NewEnvSecretResolver()
	}
	h.CollabSplitLLMWorker = splitllm.NewWorker(splitLLMWorkerOpts)
	if splitIssueAvailable {
		splitWriters[collabv1.SplitKindIssue] = collabv1.NewSplitIssueWriter(h.DB, splitIssuePort)
		splitWriters[collabv1.SplitKindSubIssue] = collabv1.NewSplitSubIssueWriter(h.DB, splitIssuePort)
		splitDeps.IssueProjects = newCollabSplitIssueProjectGuard(h)
		splitExternalGuard.IssueProjects = splitDeps.IssueProjects
	}
	splitReplayStore := collabv1.NewPGSplitReplayStore(h.DB, h.TxStarter)
	splitReplayWorker := collabv1.NewSplitReplayWorker(splitReplayStore, auditSink, nil)
	splitReplayWorker.NotifyFailure = func(ctx context.Context, failure collabv1.SplitReplayFailure) error {
		refs := map[string]any{}
		if id := strings.TrimSpace(failure.BatchID); collabv1.ValidUUID(id) {
			refs["batch_id"] = id
		}
		if id := strings.TrimSpace(failure.EventID); collabv1.ValidUUID(id) {
			refs["event_id"] = id
		}
		if id := strings.TrimSpace(failure.SourceID); collabv1.ValidUUID(id) {
			refs["source_id"] = id
		}
		payload := map[string]any{
			"batch_id":      failure.BatchID,
			"event_id":      failure.EventID,
			"source_kind":   failure.SourceKind,
			"source_id":     failure.SourceID,
			"attempt":       failure.Attempt,
			"failure_round": failure.Round,
		}
		if recipient := strings.TrimSpace(failure.RecipientID); collabv1.ValidUUID(recipient) {
			payload["confirmed_by"] = recipient
			payload["recipient_ids"] = []string{recipient}
		}
		switch failure.SourceKind {
		case collabv1.SplitSourceRequirement:
			if collabv1.ValidUUID(failure.SourceID) {
				payload["requirement_id"] = failure.SourceID
			}
		case collabv1.SplitSourceStory:
			if collabv1.ValidUUID(failure.SourceID) {
				payload["story_id"] = failure.SourceID
			}
		case collabv1.SplitSourceEpic:
			if collabv1.ValidUUID(failure.SourceID) {
				payload["epic_id"] = failure.SourceID
			}
		}
		entityType, entityID := "split_batch", strings.TrimSpace(failure.BatchID)
		if !collabv1.ValidUUID(entityID) {
			entityType, entityID = "split_event", strings.TrimSpace(failure.EventID)
		}
		round := failure.Round
		if round <= 0 {
			round = int64(failure.Attempt)
		}
		// Stable per original event and failure round: retries after a lost
		// notification response reuse the event ID, so the trace store returns
		// the existing sync.failed event and notice dedupe stays exactly-once.
		failureEventID := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("split-replay-failure|%s|%s|%d", failure.TenantID, failure.EventID, round))).String()
		_, err := traceSvc.ReportFailure(ctx, trace.FailureReport{
			EventID:    failureEventID,
			Kind:       trace.FailureSyncFailed,
			Source:     trace.SourceExecution,
			Scope:      failure.Scope,
			EntityType: entityType,
			EntityID:   entityID,
			Reason:     failure.Reason,
			ErrorCode:  failure.ErrorCode,
			Retryable:  failure.Retryable,
			OccurredAt: failure.At,
			Refs:       refs,
			Payload:    payload,
		})
		return err
	}
	h.CollabSplitReplayWorker = splitReplayWorker
	splitDeps.Replay = splitReplayStore
	collabv1.RegisterSplitRoutes(h.CollabV1, splitDeps)
	h.CollabV1.RegisterPeopleRoutes()
	h.CollabV1.RegisterPolicyRoutes()
	h.CollabV1.RegisterPlanningRoutes()
	h.CollabV1.RegisterSyncRoutes()
	h.CollabV1SyncWorker = collabv1.NewSyncWorker(syncStore, auditSink, nil)
	trace.RegisterHandlers(h.CollabV1, traceSvc)
	notice.RegisterHandlers(h.CollabV1, noticeSvc)
}

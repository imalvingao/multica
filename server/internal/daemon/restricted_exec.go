package daemon

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// restrictedRuntimeState tracks one runtime's restricted split capability for
// a single registry generation/config fingerprint. Confirmed is set only after
// the server acknowledged a registration carrying the capability; a config
// change, failed recheck or generation bump revokes it and cancels active
// restricted executions.
type restrictedRuntimeState struct {
	Generation  string
	Fingerprint string
	Eligible    bool
	Confirmed   bool
}

type restrictedActiveExecution struct {
	runtimeID string
	cancel    context.CancelCauseFunc
	// cancelled, cause and committed are guarded by Daemon.restrictedMu. The
	// commit/cancel decision is made under that lock so a terminal callback can
	// never race with revocation or server-side cancellation.
	cancelled bool
	cause     error
	committed bool
}

type restrictedCommitDecision int

const (
	restrictedCommitAllowed restrictedCommitDecision = iota
	restrictedCommitCancelled
	restrictedCommitUnavailable
	restrictedCommitTimeout
)

const defaultRestrictedRegistryWatchInterval = 250 * time.Millisecond

func (d *Daemon) restrictedRegistryPath() string {
	if d == nil {
		return ""
	}
	return strings.TrimSpace(d.cfg.RestrictedModulesPath)
}

func (d *Daemon) restrictedLogger() *slog.Logger {
	if d != nil && d.logger != nil {
		return d.logger
	}
	return slog.Default()
}

// refreshRestrictedCapabilities re-probes the configured registry and revokes
// any runtime whose generation/fingerprint changed, is no longer eligible, or
// whose runtime disappeared. Revocation stops new declarations immediately and
// cancels active restricted executions before the capability is re-probed.
func (d *Daemon) refreshRestrictedCapabilities() restrictedRegistrySnapshot {
	snap := loadRestrictedRegistrySnapshot(d.restrictedRegistryPath())
	d.mu.Lock()
	runtimes := make(map[string]Runtime, len(d.runtimeIndex))
	for id, rt := range d.runtimeIndex {
		runtimes[id] = rt
	}
	d.mu.Unlock()

	var cancels []context.CancelCauseFunc
	d.restrictedMu.Lock()
	if d.restrictedStates == nil {
		d.restrictedStates = make(map[string]restrictedRuntimeState)
	}
	for id, rt := range runtimes {
		st, ok := d.restrictedStates[id]
		if !ok {
			continue
		}
		eligible := snap.runtimeEligible(rt.Provider, rt.ProfileID, id)
		if snap.Usable && eligible && st.Generation == snap.Generation && st.Fingerprint == snap.Fingerprint {
			continue
		}
		if st.Confirmed || st.Eligible || st.Generation != snap.Generation || st.Fingerprint != snap.Fingerprint {
			d.restrictedStates[id] = restrictedRuntimeState{
				Generation:  snap.Generation,
				Fingerprint: snap.Fingerprint,
				Eligible:    eligible,
				Confirmed:   false,
			}
			cancels = append(cancels, d.cancelActiveRestrictedForRuntimeLocked(id)...)
		}
	}
	for id, st := range d.restrictedStates {
		if _, present := runtimes[id]; present {
			continue
		}
		if st.Confirmed || st.Eligible {
			d.restrictedStates[id] = restrictedRuntimeState{
				Generation:  snap.Generation,
				Fingerprint: snap.Fingerprint,
				Eligible:    false,
				Confirmed:   false,
			}
			cancels = append(cancels, d.cancelActiveRestrictedForRuntimeLocked(id)...)
		}
	}
	d.restrictedMu.Unlock()
	for _, cancel := range cancels {
		cancel(errRestrictedCapabilityLost)
	}
	return snap
}

func markRestrictedActiveCancelledLocked(active *restrictedActiveExecution, cause error) (context.CancelCauseFunc, bool) {
	if active == nil || active.cancelled || active.committed {
		return nil, false
	}
	active.cancelled = true
	active.cause = cause
	return active.cancel, true
}

// cancelActiveRestrictedForRuntimeLocked marks every non-committed active
// execution for the runtime as cancelled while restrictedMu is held. The
// returned cancel functions must be invoked after unlocking.
func (d *Daemon) cancelActiveRestrictedForRuntimeLocked(runtimeID string) []context.CancelCauseFunc {
	var cancels []context.CancelCauseFunc
	for _, active := range d.restrictedActive {
		if active == nil || active.runtimeID != runtimeID {
			continue
		}
		if cancel, ok := markRestrictedActiveCancelledLocked(active, errRestrictedCapabilityLost); ok {
			cancels = append(cancels, cancel)
		}
	}
	return cancels
}

func (d *Daemon) cancelRestrictedActive(taskID string, active *restrictedActiveExecution, cause error) {
	d.restrictedMu.Lock()
	var cancel context.CancelCauseFunc
	if cur, ok := d.restrictedActive[taskID]; ok && cur == active {
		cancel, _ = markRestrictedActiveCancelledLocked(active, cause)
	}
	d.restrictedMu.Unlock()
	if cancel != nil {
		cancel(cause)
	}
}

// watchRestrictedRegistryChanges re-probes the registry while a restricted
// execution is in flight. Revocation therefore does not depend on a later
// registration, reconnect or claim: a removed/changed module or a generation
// bump interrupts the active instance promptly even when every task slot is
// busy and no further claim runs.
func (d *Daemon) watchRestrictedRegistryChanges(ctx context.Context) {
	if strings.TrimSpace(d.restrictedRegistryPath()) == "" {
		return
	}
	interval := d.restrictedWatchInterval
	if interval <= 0 {
		interval = defaultRestrictedRegistryWatchInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.refreshRestrictedCapabilities()
		}
	}
}

func (d *Daemon) existingRuntimeIDForEntry(provider, profileID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, rt := range d.runtimeIndex {
		if rt.Provider == provider && rt.ProfileID == profileID {
			return id
		}
	}
	return ""
}

func (d *Daemon) restrictedRegistrationCapabilities(snap restrictedRegistrySnapshot, entry map[string]string) []string {
	base := append([]string(nil), daemonCommonCapabilities()...)
	provider := entry["type"]
	profileID := entry["profile_id"]
	runtimeID := d.existingRuntimeIDForEntry(provider, profileID)
	if snap.runtimeEligible(provider, profileID, runtimeID) {
		base = append(base, protocol.DaemonCapabilitySplitRestrictedV1)
	}
	return base
}

// prepareRestrictedRegistration probes the registry and stamps each runtime
// entry with its per-runtime capability list for server metadata.capabilities.
func (d *Daemon) prepareRestrictedRegistration(runtimes []map[string]string) restrictedRegistrySnapshot {
	// Re-probe through the shared refresh path so a changed generation or
	// configuration revokes the previous capability and cancels active
	// restricted executions before the new registration is sent.
	snap := d.refreshRestrictedCapabilities()
	for _, entry := range runtimes {
		entry["capabilities"] = strings.Join(d.restrictedRegistrationCapabilities(snap, entry), ",")
	}
	return snap
}

// confirmRestrictedRegistration records the server's acknowledged runtime rows
// for the probed snapshot. Only runtimes whose per-runtime self-check passed
// and that the server returned in its register response become confirmed.
func (d *Daemon) confirmRestrictedRegistration(snap restrictedRegistrySnapshot, sentRuntimes []map[string]string, respRuntimes []Runtime) {
	type sentEntry struct {
		provider  string
		profileID string
	}
	byProfile := make(map[string]sentEntry)
	byProvider := make(map[string]sentEntry)
	for _, entry := range sentRuntimes {
		se := sentEntry{provider: entry["type"], profileID: entry["profile_id"]}
		if se.profileID != "" {
			byProfile[se.profileID] = se
		} else {
			byProvider[se.provider] = se
		}
	}
	var cancels []context.CancelCauseFunc
	d.restrictedMu.Lock()
	if d.restrictedStates == nil {
		d.restrictedStates = make(map[string]restrictedRuntimeState)
	}
	for _, rt := range respRuntimes {
		se, ok := byProfile[rt.ProfileID]
		if !ok {
			se, ok = byProvider[rt.Provider]
		}
		eligible := false
		if ok {
			eligible = snap.Usable && snap.runtimeEligible(se.provider, se.profileID, rt.ID)
		}
		old, hadOld := d.restrictedStates[rt.ID]
		next := restrictedRuntimeState{
			Generation:  snap.Generation,
			Fingerprint: snap.Fingerprint,
			Eligible:    eligible,
			Confirmed:   eligible,
		}
		if hadOld && old.Confirmed && (!next.Confirmed || old.Generation != next.Generation || old.Fingerprint != next.Fingerprint) {
			cancels = append(cancels, d.cancelActiveRestrictedForRuntimeLocked(rt.ID)...)
		}
		d.restrictedStates[rt.ID] = next
	}
	d.restrictedMu.Unlock()
	for _, cancel := range cancels {
		cancel(errRestrictedCapabilityLost)
	}
}

func (d *Daemon) restrictedRuntimeConfirmed(runtimeID string) bool {
	d.restrictedMu.Lock()
	defer d.restrictedMu.Unlock()
	st, ok := d.restrictedStates[runtimeID]
	return ok && st.Confirmed && st.Eligible
}

// restrictedClaimAllowed returns whether a runtime may currently advertise
// split-restricted-v1 on claims. Callers refresh capabilities first so a
// revoked or changed configuration is never declared.
func (d *Daemon) restrictedClaimAllowed(runtimeID string) bool {
	return d.restrictedRuntimeConfirmed(runtimeID)
}

func (d *Daemon) restrictedClaimCapabilities(runtimeID string) []string {
	caps := append([]string(nil), daemonCommonCapabilities()...)
	if d.restrictedClaimAllowed(runtimeID) {
		caps = append(caps, protocol.DaemonCapabilitySplitRestrictedV1)
	}
	return caps
}

func (d *Daemon) allRuntimesRestrictedCapable(runtimeIDs []string) bool {
	if len(runtimeIDs) == 0 {
		return false
	}
	for _, id := range runtimeIDs {
		if !d.restrictedClaimAllowed(id) {
			return false
		}
	}
	return true
}

func (d *Daemon) anyRuntimeRestrictedCapable(runtimeIDs []string) bool {
	for _, id := range runtimeIDs {
		if d.restrictedClaimAllowed(id) {
			return true
		}
	}
	return false
}

func (d *Daemon) revokeRestrictedRuntime(runtimeID string, cause error) {
	var cancels []context.CancelCauseFunc
	d.restrictedMu.Lock()
	if d.restrictedStates == nil {
		d.restrictedStates = make(map[string]restrictedRuntimeState)
	}
	st := d.restrictedStates[runtimeID]
	st.Eligible = false
	st.Confirmed = false
	d.restrictedStates[runtimeID] = st
	cancels = append(cancels, d.cancelActiveRestrictedForRuntimeLocked(runtimeID)...)
	d.restrictedMu.Unlock()
	for _, cancel := range cancels {
		cancel(cause)
	}
}

func (d *Daemon) restrictedCapabilityForStart(runtimeID string, snap restrictedRegistrySnapshot) bool {
	d.restrictedMu.Lock()
	st, ok := d.restrictedStates[runtimeID]
	d.restrictedMu.Unlock()
	if !ok || !st.Confirmed || !st.Eligible {
		return false
	}
	if !snap.Usable || snap.Generation == "" || st.Generation != snap.Generation || st.Fingerprint != snap.Fingerprint {
		return false
	}
	return true
}

// logRestrictedAudit records only correlation identifiers, version digest,
// duration and reason. Never include source text, output, credentials or raw
// exceptions.
func (d *Daemon) logRestrictedAudit(reason string, task Task, rc *restrictedContext, generation, digest string, started time.Time) {
	attrs := []any{
		"trace", task.ID,
		"runtime_id", task.RuntimeID,
		"agent_id", task.AgentID,
		"task_id", task.ID,
		"run_id", task.ID,
		"generation", generation,
		"module_digest", digest,
		"duration_ms", time.Since(started).Milliseconds(),
		"reason", reason,
	}
	if rc != nil {
		attrs = append(attrs,
			"batch_id", rc.Context.BatchID,
			"step", rc.Context.Step,
			"attempt", rc.Context.Attempt,
			"attempt_id", rc.Context.AttemptID,
		)
	}
	d.restrictedLogger().Info("restricted split execution", attrs...)
}

func (d *Daemon) failRestrictedTask(ctx context.Context, task Task, rc *restrictedContext, reason, failureReason, generation, digest string, started time.Time) {
	errorMessage := "restricted split execution failed: " + reason
	if err := d.reportTerminalTask(ctx, terminalTaskReport{
		kind:          terminalTaskReportFail,
		taskID:        task.ID,
		errorMessage:  errorMessage,
		failureReason: failureReason,
	}); err != nil {
		d.restrictedLogger().Warn("restricted split failure callback failed",
			"task_id", task.ID, "runtime_id", task.RuntimeID, "reason", restrictedReasonCallbackFailed)
	}
	d.logRestrictedAudit(reason, task, rc, generation, digest, started)
}

func classifyRestrictedCommitCause(cause error) restrictedCommitDecision {
	switch {
	case cause == nil:
		return restrictedCommitAllowed
	case errors.Is(cause, errRestrictedCapabilityLost):
		return restrictedCommitUnavailable
	case errors.Is(cause, errRestrictedTimeout), errors.Is(cause, context.DeadlineExceeded):
		return restrictedCommitTimeout
	default:
		return restrictedCommitCancelled
	}
}

// tryCommitRestrictedSuccess makes the terminal callback decision under
// restrictedMu. A success is allowed only when the active execution has not
// been cancelled by the server or by revocation, the runtime's capability is
// still confirmed, and a fresh registry probe still matches the start-time
// generation, configuration fingerprint, module binding and digest. Marking
// the execution committed and revoking/cancelling are therefore mutually
// exclusive.
func (d *Daemon) tryCommitRestrictedSuccess(
	task Task,
	active *restrictedActiveExecution,
	rt Runtime,
	rc *restrictedContext,
	mod restrictedVerifiedModule,
	startGeneration string,
	runCtx context.Context,
	cancelledByPoll <-chan struct{},
) restrictedCommitDecision {
	select {
	case <-cancelledByPoll:
		// The watcher observed a server-side cancellation; apply it under the
		// same lock below before deciding.
	default:
	}

	d.restrictedMu.Lock()
	defer d.restrictedMu.Unlock()

	if cur, ok := d.restrictedActive[task.ID]; !ok || cur != active {
		return restrictedCommitCancelled
	}
	if active.committed {
		return restrictedCommitCancelled
	}
	if active.cancelled {
		return classifyRestrictedCommitCause(active.cause)
	}
	select {
	case <-cancelledByPoll:
		_, _ = markRestrictedActiveCancelledLocked(active, errRestrictedTaskCancelled)
		return restrictedCommitCancelled
	default:
	}
	if decision := classifyRestrictedCommitCause(context.Cause(runCtx)); decision != restrictedCommitAllowed {
		return decision
	}

	st, ok := d.restrictedStates[task.RuntimeID]
	if !ok || !st.Eligible || !st.Confirmed || st.Generation != startGeneration {
		return restrictedCommitUnavailable
	}
	fresh := loadRestrictedRegistrySnapshot(d.restrictedRegistryPath())
	if !fresh.Usable || fresh.Generation == "" ||
		fresh.Generation != startGeneration || fresh.Generation != st.Generation ||
		fresh.Fingerprint != st.Fingerprint {
		return restrictedCommitUnavailable
	}
	liveMod, ok := fresh.moduleFor(rt.Provider, rt.ProfileID, task.RuntimeID, task.AgentID, rc.EffectiveModel)
	if !ok || liveMod.Digest != mod.Digest ||
		!strings.EqualFold(liveMod.Spec.SHA256, mod.Spec.SHA256) ||
		liveMod.Spec.Path != mod.Spec.Path {
		return restrictedCommitUnavailable
	}
	active.committed = true
	return restrictedCommitAllowed
}

// handleRestrictedTask executes one restricted split_candidate task without
// touching the ordinary workdir/session/skills/env/tool initialization paths.
func (d *Daemon) handleRestrictedTask(ctx context.Context, task Task, rt Runtime, slot *taskSlotLease, releasePendingEnvMark func()) {
	started := time.Now()
	if releasePendingEnvMark != nil {
		releasePendingEnvMark()
	}
	runCtx, cancel := context.WithCancelCause(ctx)
	active := &restrictedActiveExecution{runtimeID: task.RuntimeID, cancel: cancel}
	d.restrictedMu.Lock()
	if d.restrictedActive == nil {
		d.restrictedActive = make(map[string]*restrictedActiveExecution)
	}
	if _, duplicate := d.restrictedActive[task.ID]; duplicate {
		d.restrictedMu.Unlock()
		cancel(nil)
		d.logRestrictedAudit("duplicate_discarded", task, nil, "", "", started)
		return
	}
	d.restrictedActive[task.ID] = active
	d.restrictedMu.Unlock()
	defer func() {
		cancel(nil)
		d.restrictedMu.Lock()
		if cur, ok := d.restrictedActive[task.ID]; ok && cur == active {
			delete(d.restrictedActive, task.ID)
		}
		d.restrictedMu.Unlock()
	}()

	rc, cerr := parseRestrictedTask(task)
	if cerr != nil {
		d.failRestrictedTask(ctx, task, nil, restrictedReasonContext, taskfailure.ReasonAgentUnknown.String(), "", "", started)
		return
	}
	snap := loadRestrictedRegistrySnapshot(d.restrictedRegistryPath())
	if !d.restrictedCapabilityForStart(task.RuntimeID, snap) {
		d.revokeRestrictedRuntime(task.RuntimeID, errRestrictedCapabilityLost)
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonUnavailable, taskfailure.ReasonAgentUnknown.String(), snap.Generation, "", started)
		return
	}
	mod, ok := snap.moduleFor(rt.Provider, rt.ProfileID, task.RuntimeID, task.AgentID, rc.EffectiveModel)
	if !ok {
		d.revokeRestrictedRuntime(task.RuntimeID, errRestrictedCapabilityLost)
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonUnavailable, taskfailure.ReasonAgentUnknown.String(), snap.Generation, "", started)
		return
	}
	envelope, err := buildRestrictedEnvelope(rc)
	if err != nil {
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonContext, taskfailure.ReasonAgentUnknown.String(), snap.Generation, mod.Digest, started)
		return
	}
	// Mark the claimed task running on the server before executing. The
	// restricted path skips workdir/env/session preparation but still owns the
	// ordinary dispatched -> running -> completed lifecycle, and the completion
	// handler only transitions tasks that are running.
	if _, err := d.client.StartTask(ctx, task); err != nil {
		// StartTask errors can embed the server response body. The restricted
		// path logs only allowed correlation fields and a fixed reason.
		d.restrictedLogger().Warn("restricted split start failed",
			"trace", task.ID,
			"task_id", task.ID,
			"run_id", task.ID,
			"runtime_id", task.RuntimeID,
			"agent_id", task.AgentID,
			"generation", snap.Generation,
			"module_digest", mod.Digest,
			"reason", restrictedReasonUnavailable)
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonUnavailable, taskfailure.ReasonAgentUnknown.String(), snap.Generation, mod.Digest, started)
		return
	}

	pollInterval := d.cancelPollInterval
	if pollInterval == 0 {
		pollInterval = 5 * time.Second
	}
	watchCtx, stopWatch := context.WithCancel(runCtx)
	defer stopWatch()
	// The watcher must not log raw status responses or request errors on the
	// restricted path; handleRestrictedTask audits a fixed reason below.
	cancelledByPoll := d.watchRestrictedTaskCancellation(watchCtx, task.ID, pollInterval)
	go func() {
		select {
		case <-cancelledByPoll:
			d.cancelRestrictedActive(task.ID, active, errRestrictedTaskCancelled)
		case <-runCtx.Done():
		}
	}()
	registryWatchCtx, stopRegistryWatch := context.WithCancel(runCtx)
	defer stopRegistryWatch()
	go d.watchRestrictedRegistryChanges(registryWatchCtx)

	d.restrictedStarts.Add(1)
	output, err := executeRestrictedModule(runCtx, mod, envelope)
	if err != nil {
		stopWatch()
		stopRegistryWatch()
		cause := context.Cause(runCtx)
		var sandboxErr *restrictedSandboxError
		switch {
		case errors.As(err, &sandboxErr) && sandboxErr.Category == restrictedReasonInvalidOutput:
			d.failRestrictedTask(ctx, task, &rc, restrictedReasonInvalidOutput, taskfailure.ReasonAgentEmptyOrUnparseableOutput.String(), snap.Generation, mod.Digest, started)
		case errors.Is(err, errRestrictedTaskCancelled) || errors.Is(cause, errRestrictedTaskCancelled),
			errors.Is(err, context.Canceled) && !errors.Is(cause, errRestrictedCapabilityLost):
			d.logRestrictedAudit(restrictedReasonCancelled, task, &rc, snap.Generation, mod.Digest, started)
		case errors.Is(err, errRestrictedCapabilityLost) || errors.Is(cause, errRestrictedCapabilityLost):
			d.revokeRestrictedRuntime(task.RuntimeID, errRestrictedCapabilityLost)
			d.failRestrictedTask(ctx, task, &rc, restrictedReasonUnavailable, taskfailure.ReasonAgentUnknown.String(), snap.Generation, mod.Digest, started)
		case errors.Is(err, errRestrictedTimeout) || errors.Is(cause, errRestrictedTimeout),
			errors.Is(err, context.DeadlineExceeded) || errors.Is(cause, context.DeadlineExceeded):
			d.failRestrictedTask(ctx, task, &rc, restrictedReasonTimeout, taskfailure.ReasonAgentTimeout.String(), snap.Generation, mod.Digest, started)
		default:
			d.failRestrictedTask(ctx, task, &rc, restrictedReasonTrap, taskfailure.ReasonAgentUnknown.String(), snap.Generation, mod.Digest, started)
		}
		return
	}
	if err := validateRestrictedOutput(output, rc.Context.Step); err != nil {
		stopWatch()
		stopRegistryWatch()
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonInvalidOutput, taskfailure.ReasonAgentEmptyOrUnparseableOutput.String(), snap.Generation, mod.Digest, started)
		return
	}
	if d.restrictedBeforeCommitHook != nil {
		d.restrictedBeforeCommitHook()
	}
	// Keep both watchers live through output validation and the pre-commit
	// hook so a server cancellation or registry revocation arriving just
	// before the commit decision still wins under restrictedMu.
	decision := d.tryCommitRestrictedSuccess(task, active, rt, &rc, mod, snap.Generation, runCtx, cancelledByPoll)
	stopWatch()
	stopRegistryWatch()
	switch decision {
	case restrictedCommitAllowed:
		if err := d.reportTerminalTask(ctx, terminalTaskReport{
			kind:   terminalTaskReportComplete,
			taskID: task.ID,
			output: string(output),
		}); err != nil {
			d.restrictedLogger().Warn("restricted split complete callback failed",
				"task_id", task.ID, "runtime_id", task.RuntimeID, "reason", restrictedReasonCallbackFailed)
			d.logRestrictedAudit(restrictedReasonCallbackFailed, task, &rc, snap.Generation, mod.Digest, started)
			return
		}
		d.logRestrictedAudit("completed", task, &rc, snap.Generation, mod.Digest, started)
	case restrictedCommitCancelled:
		d.logRestrictedAudit(restrictedReasonCancelled, task, &rc, snap.Generation, mod.Digest, started)
	case restrictedCommitTimeout:
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonTimeout, taskfailure.ReasonAgentTimeout.String(), snap.Generation, mod.Digest, started)
	case restrictedCommitUnavailable:
		d.revokeRestrictedRuntime(task.RuntimeID, errRestrictedCapabilityLost)
		d.failRestrictedTask(ctx, task, &rc, restrictedReasonUnavailable, taskfailure.ReasonAgentUnknown.String(), snap.Generation, mod.Digest, started)
	}
}

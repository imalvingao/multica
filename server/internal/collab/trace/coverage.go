package trace

import (
	"strings"
)

// EventCoverageRequirement describes one critical action class that must emit
// a complete process event. The checker verifies recorded events carry entity,
// actor, time, source, before/after references and evidence references.
type EventCoverageRequirement struct {
	Class       string   `json:"class"`
	Description string   `json:"description"`
	EventTypes  []string `json:"event_types"`
}

// EventCoverageManifest is the process event coverage checklist used by tests,
// business slices and reviewers to verify critical action coverage.
var EventCoverageManifest = []EventCoverageRequirement{
	{
		Class:       "requirement_change",
		Description: "Requirement field/state changes and corrections",
		EventTypes:  []string{"demand.requirement.updated", "demand.requirement.transitioned"},
	},
	{
		Class:       "baseline_confirmed",
		Description: "Baseline confirmation snapshot, target and acceptance references",
		EventTypes:  []string{"demand.baseline.confirmed"},
	},
	{
		Class:       "solution_version",
		Description: "Solution version creation or activation",
		EventTypes:  []string{"delivery.solution.changed", "delivery.solution.activated"},
	},
	{
		Class:       "handover",
		Description: "Handover decision and acceptance",
		EventTypes:  []string{"handover.accepted", "handover.decided"},
	},
	{
		Class:       "gate_check",
		Description: "Stage gate check/vote",
		EventTypes:  []string{"gate.voted", "delivery.gate.changed"},
	},
	{
		Class:       "acceptance",
		Description: "Stage, final or user acceptance change",
		EventTypes:  []string{"delivery.acceptance.changed"},
	},
	{
		Class:       "planning",
		Description: "Iteration and release master changes",
		EventTypes:  []string{"planning.iteration.changed", "planning.release.changed"},
	},
	{
		Class:       "delivery",
		Description: "Delivery progress and merge-back changes",
		EventTypes:  []string{"delivery.progress.changed", "delivery.merge.changed"},
	},
	{
		Class:       "failure",
		Description: "Sync failures, unmapped role blocks, agent blocked/failed",
		EventTypes:  []string{EventTypeSyncFailed, EventTypeRoleUnmapped, EventTypeAgentBlocked, EventTypeAgentFailed},
	},
}

// EventCoverageResult is the coverage outcome for one manifest entry.
type EventCoverageResult struct {
	Class         string   `json:"class"`
	Covered       bool     `json:"covered"`
	Count         int      `json:"count"`
	MissingFields []string `json:"missing_fields,omitempty"`
}

// MissingEventFields returns the contract fields or standard references that
// are missing from an event envelope.
func MissingEventFields(ev EventEnvelope) []string {
	missing := make([]string, 0)
	if ev.EventID == "" {
		missing = append(missing, "event_id")
	}
	if ev.TenantID == "" {
		missing = append(missing, "tenant_id")
	}
	if ev.Scope.TenantID == "" {
		missing = append(missing, "scope")
	}
	if ev.Source == "" {
		missing = append(missing, "source")
	}
	if ev.StreamID == "" {
		missing = append(missing, "stream_id")
	}
	if ev.Seq <= 0 {
		missing = append(missing, "seq")
	}
	if ev.SchemaVersion != EventSchemaVersion {
		missing = append(missing, "schema_version")
	}
	if ev.Type == "" {
		missing = append(missing, "type")
	}
	if ev.Actor.Type == "" || (ev.Actor.Type != "system" && (ev.Actor.ID == nil || *ev.Actor.ID == "")) {
		missing = append(missing, "actor")
	}
	if ev.OccurredAt == "" {
		missing = append(missing, "occurred_at")
	}
	if ev.TraceID == "" {
		missing = append(missing, "trace_id")
	}
	if ev.Refs == nil {
		missing = append(missing, "refs")
	} else {
		for _, key := range []string{RefKeyEntityID, RefKeyBefore, RefKeyAfter, RefKeyEvidence} {
			if _, ok := ev.Refs[key]; !ok {
				missing = append(missing, "refs."+key)
			}
		}
	}
	if ev.Payload == nil {
		missing = append(missing, "payload")
	}
	return missing
}

// CheckEventCoverage evaluates the event manifest against recorded events.
func CheckEventCoverage(events []EventEnvelope) []EventCoverageResult {
	results := make([]EventCoverageResult, len(EventCoverageManifest))
	for i, requirement := range EventCoverageManifest {
		result := EventCoverageResult{Class: requirement.Class}
		missingSeen := map[string]bool{}
		for _, ev := range events {
			if !eventTypeIn(ev.Type, requirement.EventTypes) {
				continue
			}
			result.Count++
			for _, field := range MissingEventFields(ev) {
				if !missingSeen[field] {
					missingSeen[field] = true
					result.MissingFields = append(result.MissingFields, field)
				}
			}
		}
		result.Covered = result.Count > 0 && len(result.MissingFields) == 0
		results[i] = result
	}
	return results
}

func eventTypeIn(typ string, candidates []string) bool {
	for _, candidate := range candidates {
		if typ == candidate {
			return true
		}
	}
	return false
}

// AuditCoverageRequirement describes one audit class that must be recorded and
// queryable. Actions match exact keys or prefixes; DeniedOnly matches any
// denied collab or collab_security authorization attempt.
type AuditCoverageRequirement struct {
	Class       string   `json:"class"`
	Description string   `json:"description"`
	Actions     []string `json:"actions,omitempty"`
	Prefixes    []string `json:"prefixes,omitempty"`
	DeniedOnly  bool     `json:"denied_only,omitempty"`
}

// AuditCoverageManifest is the audit coverage checklist for status transitions,
// configuration changes, permission changes, sync actions and authorization
// denials.
var AuditCoverageManifest = []AuditCoverageRequirement{
	{
		Class:       "status_transition",
		Description: "Requirement, handover, gate, acceptance, iteration and release status transitions",
		Actions: []string{
			"requirement.transition", "handover.decide", "gate.vote", "acceptance.decide",
			"acceptance.user_confirm", "iteration.update", "iteration.reopen", "release.update",
			"status.transition",
		},
		Prefixes: []string{"status."},
	},
	{
		Class:       "config_change",
		Description: "Workflow template and configuration changes",
		Actions:     []string{"template.create", "template.update", "template.archive", "config.change"},
		Prefixes:    []string{"config."},
	},
	{
		Class:       "permission_change",
		Description: "Policy, binding, organization membership and scope-change permission changes",
		Actions: []string{
			"policy.manage", "binding.create", "binding.update", "binding.archive",
			"org.member_manage", "iteration.scope_change", "release.scope_change", "permission.change",
		},
		Prefixes: []string{"permission."},
	},
	{
		Class:       "sync",
		Description: "Sync dispatch, retry, success, failure and stale-skip actions",
		Actions:     []string{"sync.retry", "sync.failed", "sync.success", "sync.dispatch", "sync.skipped_stale"},
		Prefixes:    []string{"sync."},
	},
	{
		Class:       "authorization_denial",
		Description: "Authorization denials recorded with category collab or collab_security",
		DeniedOnly:  true,
	},
}

// AuditCoverageResult is the coverage outcome for one audit manifest entry.
type AuditCoverageResult struct {
	Class    string   `json:"class"`
	Covered  bool     `json:"covered"`
	Count    int      `json:"count"`
	Examples []string `json:"examples,omitempty"`
}

// CheckAuditCoverage evaluates the audit manifest against audit rows.
func CheckAuditCoverage(entries []AuditEntry) []AuditCoverageResult {
	results := make([]AuditCoverageResult, len(AuditCoverageManifest))
	for i, requirement := range AuditCoverageManifest {
		result := AuditCoverageResult{Class: requirement.Class}
		for _, entry := range entries {
			if !auditMatchesRequirement(entry, requirement) {
				continue
			}
			result.Count++
			if len(result.Examples) < 3 && entry.Action != "" {
				example := entry.Action
				if entry.Result == "denied" {
					example += " (denied)"
				}
				result.Examples = append(result.Examples, example)
			}
		}
		result.Covered = result.Count > 0
		results[i] = result
	}
	return results
}

func auditMatchesRequirement(entry AuditEntry, requirement AuditCoverageRequirement) bool {
	if requirement.DeniedOnly {
		if entry.Result != "denied" {
			return false
		}
		return entry.Category == "collab" || entry.Category == "collab_security" || strings.HasPrefix(entry.TargetType, "collab")
	}
	for _, action := range requirement.Actions {
		if entry.Action == action {
			return true
		}
	}
	for _, prefix := range requirement.Prefixes {
		if strings.HasPrefix(entry.Action, prefix) {
			return true
		}
	}
	return false
}

package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
)

// UnmarshalJSON decodes Task while preserving top-level split_candidate key
// presence and duplicate count. Every claim transport (HTTP batch, WS RPC and
// legacy per-runtime claim) decodes into Task, so this is the single gate that
// keeps restricted tasks from ever being mistaken for ordinary work.
func (t *Task) UnmarshalJSON(data []byte) error {
	type taskAlias Task
	// Decode into the existing value so fields absent from a partial claim
	// payload keep values populated by the caller, matching encoding/json's
	// usual merge-into-struct behavior.
	alias := taskAlias(*t)
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	count, err := countTopLevelSplitCandidateKeys(data)
	if err != nil {
		return err
	}
	*t = Task(alias)
	t.splitCandidateKeyCount = count
	return nil
}

// hasSplitCandidateKey reports whether the decoded task carried the raw
// split_candidate key (including a JSON null value or an invalid shape) or had
// a context value attached programmatically.
func (t *Task) hasSplitCandidateKey() bool {
	return t.splitCandidateKeyCount > 0 || t.SplitCandidate != nil
}

func countTopLevelSplitCandidateKeys(data []byte) (int, error) {
	if !bytes.Contains(data, []byte(`"split_candidate"`)) {
		return 0, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return 0, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return 0, nil
	}
	count := 0
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return 0, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return 0, errors.New("task json object key is not a string")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return 0, err
		}
		if key == "split_candidate" {
			count++
		}
	}
	if _, err := dec.Token(); err != nil {
		return 0, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return 0, errors.New("trailing data after task json object")
	}
	return count, nil
}

// restrictedContext is the validated, immutable snapshot a restricted run uses.
// It is built solely from the server-issued split_candidate context plus
// identity checks against the outer task.
type restrictedContext struct {
	Context        service.SplitCandidateContext
	Input          json.RawMessage
	EffectiveModel string
}

type restrictedContextError struct {
	Category string
	Detail   string
}

func (e *restrictedContextError) Error() string {
	return e.Category
}

// parseRestrictedTask strictly validates the raw split_candidate payload and
// cross-checks it against the outer task identity. Any malformed shape fails
// closed with restricted_context.
func parseRestrictedTask(task Task) (restrictedContext, *restrictedContextError) {
	fail := func(detail string) (restrictedContext, *restrictedContextError) {
		return restrictedContext{}, &restrictedContextError{Category: restrictedReasonContext, Detail: detail}
	}
	if task.splitCandidateKeyCount > 1 {
		return fail("duplicate split_candidate key")
	}
	raw := bytes.TrimSpace(task.SplitCandidate)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return fail("split_candidate is missing or null")
	}
	fields, err := decodeStrictObject(raw,
		[]string{"type", "tenant_id", "workspace_id", "scope_kind", "project_id", "scope_key", "batch_id", "step", "attempt", "attempt_id", "input", "restrictions"},
		[]string{"type", "tenant_id", "workspace_id", "scope_kind", "scope_key", "batch_id", "step", "attempt", "attempt_id", "input", "restrictions"},
	)
	if err != nil {
		return fail("split_candidate object shape is invalid")
	}
	var sc service.SplitCandidateContext
	if sc.Type, err = strictString(fields, "type"); err != nil {
		return fail("split_candidate.type is invalid")
	}
	if sc.Type != service.SplitCandidateContextType {
		return fail("split_candidate.type is not split_candidate")
	}
	if sc.TenantID, err = strictString(fields, "tenant_id"); err != nil {
		return fail("split_candidate.tenant_id is invalid")
	}
	if sc.WorkspaceID, err = strictString(fields, "workspace_id"); err != nil {
		return fail("split_candidate.workspace_id is invalid")
	}
	if sc.ScopeKind, err = strictString(fields, "scope_kind"); err != nil {
		return fail("split_candidate.scope_kind is invalid")
	}
	if v, ok := fields["project_id"]; ok {
		if isJSONNull(v) {
			return fail("split_candidate.project_id is null")
		}
		if sc.ProjectID, err = strictString(fields, "project_id"); err != nil {
			return fail("split_candidate.project_id is invalid")
		}
	}
	if sc.ScopeKey, err = strictString(fields, "scope_key"); err != nil {
		return fail("split_candidate.scope_key is invalid")
	}
	if sc.BatchID, err = strictString(fields, "batch_id"); err != nil {
		return fail("split_candidate.batch_id is invalid")
	}
	if sc.Step, err = strictString(fields, "step"); err != nil {
		return fail("split_candidate.step is invalid")
	}
	if sc.Attempt, err = strictInt(fields, "attempt"); err != nil {
		return fail("split_candidate.attempt is invalid")
	}
	if sc.AttemptID, err = strictString(fields, "attempt_id"); err != nil {
		return fail("split_candidate.attempt_id is invalid")
	}
	if v, ok := fields["input"]; ok {
		if isJSONNull(v) {
			return fail("split_candidate.input is null")
		}
		if len(v) > service.SplitCandidateMaxInputBytes {
			return fail("split_candidate.input exceeds 1 MiB")
		}
		sc.Input = append(json.RawMessage(nil), v...)
	}
	restrictions, err := parseStrictRestrictions(fields["restrictions"])
	if err != nil {
		return fail("split_candidate.restrictions are invalid")
	}
	sc.Restrictions = restrictions
	if err := sc.Validate(); err != nil {
		return fail("split_candidate context validation failed")
	}
	// Outer identity checks. The restricted runner never accepts a context that
	// disagrees with the task row the server claimed it for.
	if _, err := util.ParseUUID(task.ID); err != nil {
		return fail("task id is invalid")
	}
	if _, err := util.ParseUUID(task.AgentID); err != nil {
		return fail("task agent id is invalid")
	}
	if task.RuntimeID == "" {
		return fail("task runtime id is missing")
	}
	if task.TenantID != sc.TenantID {
		return fail("task tenant does not match split context")
	}
	if task.WorkspaceID != sc.WorkspaceID {
		return fail("task workspace does not match split context")
	}
	if task.Agent == nil {
		return fail("task agent payload is missing")
	}
	if task.Agent.ID != task.AgentID {
		return fail("task agent identity does not match")
	}
	if hasOrdinaryTaskSource(task) {
		return fail("task mixes ordinary source, workdir, token or tool state")
	}
	model := task.Agent.Model
	if task.ModelOverride != "" {
		model = task.ModelOverride
	}
	if model == "" {
		return fail("task agent model is missing")
	}
	return restrictedContext{
		Context:        sc,
		Input:          append(json.RawMessage(nil), sc.Input...),
		EffectiveModel: model,
	}, nil
}

func hasOrdinaryTaskSource(task Task) bool {
	if task.IssueID != "" || task.IssueIdentifier != "" || task.ChatSessionID != "" ||
		task.ChatMessage != "" || task.AutopilotRunID != "" || task.AutopilotID != "" ||
		task.DocID != "" || task.DocThreadID != "" || task.DocCommentID != "" ||
		task.QuickCreatePrompt != "" || task.QuickCreatePriority != "" ||
		task.QuickCreateDueDate != "" || len(task.QuickCreateAttachmentIDs) > 0 ||
		len(task.QuickCreateSourceContext) > 0 || task.TriggerCommentID != "" ||
		task.TriggerCommentContent != "" || task.TriggerThreadID != "" ||
		len(task.CoalescedCommentIDs) > 0 || len(task.CoalescedComments) > 0 ||
		task.WakeupID != "" || task.WakeupSystemRule != "" || task.WakeupJoined != "" ||
		task.HandoffNote != "" || task.PriorSessionID != "" || task.PriorWorkDir != "" ||
		task.RegenerateQuickActionsFor != "" || task.SquadID != "" ||
		task.WorkspaceContext != "" || len(task.FirstTurnIssue) > 0 ||
		len(task.Repos) > 0 || len(task.ProjectResources) > 0 ||
		len(task.IssueStatuses) > 0 || task.ParkedStatusKeys != nil ||
		task.ProjectWorkflow != nil || task.ParentIssue != nil ||
		task.ChatSource != nil || task.ChatFeishuSource != nil ||
		len(task.ChatMessageAttachments) > 0 || len(task.ConnectedApps) > 0 ||
		len(task.PluginHookTools) > 0 || len(task.RemoteMCPConnections) > 0 ||
		task.AuthToken != "" || task.AppsGatewayToken != "" ||
		task.RemoteMCPDaemonToken != "" {
		return true
	}
	if task.Agent != nil {
		if task.Agent.Instructions != "" || len(task.Agent.Skills) > 0 ||
			len(task.Agent.SkillRefs) > 0 || len(task.Agent.CustomEnv) > 0 ||
			len(task.Agent.CustomArgs) > 0 || len(task.Agent.McpConfig) > 0 ||
			len(task.Agent.DisabledRuntimeSkills) > 0 ||
			len(task.Agent.McpConfigWithoutApps) > 0 || task.Agent.AppsOverlayMerged {
			return true
		}
	}
	return false
}

func decodeStrictObject(raw []byte, allowed, required []string) (map[string]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, errors.New("value is not a json object")
	}
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		allowedSet[k] = struct{}{}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("value is not a json object")
	}
	out := make(map[string]json.RawMessage, len(allowed))
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("object key is not a string")
		}
		if _, seen := out[key]; seen {
			return nil, errors.New("duplicate object key")
		}
		if _, ok := allowedSet[key]; !ok {
			return nil, errors.New("unknown object key")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		out[key] = append(json.RawMessage(nil), value...)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after json object")
	}
	for _, k := range required {
		if _, ok := out[k]; !ok {
			return nil, errors.New("missing required object key")
		}
	}
	return out, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func strictString(fields map[string]json.RawMessage, key string) (string, error) {
	raw, ok := fields[key]
	if !ok || isJSONNull(raw) {
		return "", errors.New("string is missing or null")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func strictInt(fields map[string]json.RawMessage, key string) (int, error) {
	raw, ok := fields[key]
	if !ok || isJSONNull(raw) {
		return 0, errors.New("integer is missing or null")
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, err
	}
	return n, nil
}

func parseStrictRestrictions(raw json.RawMessage) (service.SplitCandidateRestrictions, error) {
	fields, err := decodeStrictObject(raw,
		[]string{"isolated_read_only_input", "workspace_write_token", "disable_tools_write", "disable_network_write", "disable_user_proxy"},
		[]string{"isolated_read_only_input", "workspace_write_token", "disable_tools_write", "disable_network_write", "disable_user_proxy"},
	)
	if err != nil {
		return service.SplitCandidateRestrictions{}, err
	}
	readBool := func(key string) (bool, error) {
		raw, ok := fields[key]
		if !ok || isJSONNull(raw) {
			return false, errors.New("restriction is missing or null")
		}
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return false, err
		}
		return b, nil
	}
	var r service.SplitCandidateRestrictions
	if r.IsolatedReadOnlyInput, err = readBool("isolated_read_only_input"); err != nil {
		return r, err
	}
	if r.WorkspaceWriteToken, err = readBool("workspace_write_token"); err != nil {
		return r, err
	}
	if r.DisableToolsWrite, err = readBool("disable_tools_write"); err != nil {
		return r, err
	}
	if r.DisableNetworkWrite, err = readBool("disable_network_write"); err != nil {
		return r, err
	}
	if r.DisableUserProxy, err = readBool("disable_user_proxy"); err != nil {
		return r, err
	}
	if !r.Valid() {
		return r, errors.New("restrictions do not match the required set")
	}
	return r, nil
}

package collabv1

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

const contractPath = "../../../docs/collab-v1-contract.md"

var (
	canonicalUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	uuidShape     = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	placeholder   = regexp.MustCompile(`:\s*"[A-Z]"`)
	jsonFence     = regexp.MustCompile("(?s)```json\n(.*?)\n```")
	commitSHA     = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

func readContract(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	return string(data)
}

func TestContractJSONExamples(t *testing.T) {
	doc := readContract(t)
	matches := jsonFence.FindAllStringSubmatch(doc, -1)
	if len(matches) < 20 {
		t.Fatalf("found only %d json examples, want at least 20", len(matches))
	}
	if loc := placeholder.FindStringIndex(doc); loc != nil {
		// Single-letter quoted values are placeholder IDs, not allowed in examples.
		line := strings.Count(doc[:loc[0]], "\n") + 1
		t.Errorf("contract line %d uses a single-letter placeholder value", line)
	}
	for i, m := range matches {
		block := m[1]
		var value any
		dec := json.NewDecoder(strings.NewReader(block))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			t.Errorf("json example %d is invalid: %v", i, err)
			continue
		}
		var trailing any
		if err := dec.Decode(&trailing); err == nil {
			t.Errorf("json example %d has trailing content", i)
			continue
		}
		validateDocumentedJSON(t, fmt.Sprintf("example[%d]", i), value)
	}
	// Verify every sample category named in the contract is actually present.
	var sawEnvelope, sawList, sawError, sawScope, sawEvent, sawRetry, sawRequest, sawSyncRecord, sawSyncPermissions bool
	for _, m := range matches {
		s := m[1]
		if strings.Contains(s, `"original_event_id"`) {
			sawRetry = true
		}
		if strings.Contains(s, `"event_type": "planning.`) && strings.Contains(s, `"action":`) {
			sawSyncRecord = true
		}
		if strings.Contains(s, `"next_cursor"`) && strings.Contains(s, `"permissions"`) {
			sawSyncPermissions = true
		}
		switch {
		case strings.Contains(s, `"schema_version": "v0.1"`):
			sawEvent = true
		case strings.Contains(s, `"allowed_actions"`):
			sawEnvelope = true
		case strings.Contains(s, `"next_cursor"`):
			sawList = true
		case strings.Contains(s, `"retryable"`):
			sawError = true
		case strings.Contains(s, `"scope"`):
			sawScope = true
		default:
			sawRequest = true
		}
	}
	if !sawEnvelope || !sawList || !sawError || !sawScope || !sawEvent || !sawRetry || !sawRequest || !sawSyncRecord || !sawSyncPermissions {
		t.Errorf("sample coverage: envelope=%v list=%v error=%v scope=%v event=%v retry=%v request=%v sync_record=%v sync_permissions=%v",
			sawEnvelope, sawList, sawError, sawScope, sawEvent, sawRetry, sawRequest, sawSyncRecord, sawSyncPermissions)
	}
}

func validateDocumentedJSON(t *testing.T, path string, value any) {
	t.Helper()
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			validateDocumentedField(t, path+"."+key, key, child)
		}
		if err := validateDocScopeField(v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		if err := validateDocEnvelope(v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		if err := validateDocError(v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		if err := validateDocRetry(v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		if err := validateDocSamples(v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	case []any:
		for i, child := range v {
			validateDocumentedJSON(t, fmt.Sprintf("%s[%d]", path, i), child)
		}
	}
}

var docUUIDFields = map[string]bool{
	"id": true, "tenant_id": true, "workspace_id": true, "project_id": true,
	"requirement_id": true, "baseline_id": true, "event_id": true,
	"original_event_id": true, "epic_id": true, "story_id": true,
	"iteration_id": true, "release_id": true, "pr_id": true, "issue_id": true,
	"run_id": true, "acceptance_id": true, "handover_id": true,
	"decided_by": true, "created_by": true, "sync_event_id": true,
	"task_id": true, "assignee": true, "parent": true, "owner": true,
	"user": true, "agent": true, "baseline": true, "review": true, "org": true,
	"link": true,
}

var docDateTimeFields = map[string]bool{
	"created_at": true, "updated_at": true, "occurred_at": true,
	"start_at": true, "end_at": true, "published_at": true, "closed_at": true,
	"synced_at": true, "decided_at": true, "confirmed_at": true,
	"scheduled_at": true, "valid_at": true,
}

func validateCanonicalUUIDString(t *testing.T, path, s string) {
	t.Helper()
	if uuidShape.MatchString(s) && !canonicalUUID.MatchString(s) {
		t.Errorf("%s: UUID %q is not canonical lowercase v4", path, s)
	}
}

func validateDocumentedField(t *testing.T, path, key string, value any) {
	t.Helper()
	switch v := value.(type) {
	case string:
		validateCanonicalUUIDString(t, path, v)
		if docUUIDFields[key] && !canonicalUUID.MatchString(v) {
			t.Errorf("%s: want canonical UUID, got %q", path, v)
		}
		if docDateTimeFields[key] {
			if _, err := time.Parse(time.RFC3339, v); err != nil {
				t.Errorf("%s: want RFC3339 date-time, got %q", path, v)
			}
		}
	case []any:
		uuidList := docUUIDFields[key] || map[string]bool{
			"story_ids": true, "baseline_ids": true, "executors": true,
			"users": true, "iterations": true, "baselines": true,
			"changes": true, "stories": true,
		}[key]
		for i, item := range v {
			if item == nil {
				t.Errorf("%s[%d]: arrays must not contain null", path, i)
			}
			if uuidList {
				if s, ok := item.(string); ok && !canonicalUUID.MatchString(s) {
					t.Errorf("%s[%d]: want canonical UUID, got %q", path, i, s)
				}
			}
			validateDocumentedJSON(t, fmt.Sprintf("%s[%d]", path, i), item)
		}
	case map[string]any:
		validateDocumentedJSON(t, path, v)
	}
}

func validateDocScopeField(m map[string]any) error {
	raw, ok := m["scope"]
	if !ok {
		return nil
	}
	scope, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("scope must be an object")
	}
	return validateDocumentedScope(scope)
}

func validateDocumentedScope(scope map[string]any) error {
	kind, _ := scope["kind"].(string)
	tenant, _ := scope["tenant_id"].(string)
	if !canonicalUUID.MatchString(tenant) {
		return fmt.Errorf("scope.tenant_id %q is not canonical UUID", tenant)
	}
	ws, hasWS := scope["workspace_id"]
	proj, hasProj := scope["project_id"]
	requireWS := func() error {
		s, ok := ws.(string)
		if !ok || !canonicalUUID.MatchString(s) {
			return fmt.Errorf("scope.workspace_id missing for kind %q", kind)
		}
		return nil
	}
	requireProj := func() error {
		s, ok := proj.(string)
		if !ok || !canonicalUUID.MatchString(s) {
			return fmt.Errorf("scope.project_id missing for kind %q", kind)
		}
		return nil
	}
	switch kind {
	case "tenant":
		if hasWS || hasProj {
			return fmt.Errorf("tenant scope must omit workspace_id and project_id")
		}
	case "workspace":
		if err := requireWS(); err != nil {
			return err
		}
		if hasProj {
			return fmt.Errorf("workspace scope must omit project_id")
		}
	case "project":
		if err := requireWS(); err != nil {
			return err
		}
		if err := requireProj(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown scope kind %q", kind)
	}
	return nil
}

func validateDocProof(m map[string]any) error {
	typ, _ := m["type"].(string)
	switch typ {
	case "file", "link", "text", "commit", "pr", "test", "run":
	default:
		return fmt.Errorf("proof.type %q is invalid", typ)
	}
	ref, _ := m["ref"].(string)
	if len(ref) < 1 || len(ref) > 2048 {
		return fmt.Errorf("proof.ref must be 1-2048 characters, got %d", len(ref))
	}
	if note, ok := m["note"]; ok {
		if _, isString := note.(string); !isString {
			return fmt.Errorf("proof.note must be a string when present")
		}
	}
	return nil
}

func validateDocEnvelope(m map[string]any) error {
	if allowed, ok := m["allowed_actions"]; ok {
		arr, isArr := allowed.([]any)
		if !isArr {
			return fmt.Errorf("allowed_actions must be an array")
		}
		for _, a := range arr {
			if s, ok := a.(string); !ok || s == "" {
				return fmt.Errorf("allowed_actions items must be non-empty strings")
			}
		}
	}
	if cursor, ok := m["next_cursor"]; ok {
		if _, isString := cursor.(string); !isString {
			return fmt.Errorf("next_cursor must be a string")
		}
	}
	if items, ok := m["items"]; ok {
		if _, isArr := items.([]any); !isArr {
			return fmt.Errorf("items must be an array (never null)")
		}
	}
	if trace, ok := m["trace_id"]; ok {
		if s, isString := trace.(string); !isString || s == "" {
			return fmt.Errorf("trace_id must be a non-empty string")
		}
	}
	if retryable, ok := m["retryable"]; ok {
		if _, isBool := retryable.(bool); !isBool {
			return fmt.Errorf("retryable must be a boolean")
		}
	}
	if raw, ok := m["permissions"]; ok {
		perms, isMap := raw.(map[string]any)
		if !isMap {
			return fmt.Errorf("permissions must be an object")
		}
		for _, key := range []string{"sync.read", "sync.retry"} {
			value, present := perms[key]
			if !present {
				return fmt.Errorf("permissions missing %q", key)
			}
			if _, isBool := value.(bool); !isBool {
				return fmt.Errorf("permissions[%q] must be a boolean", key)
			}
		}
		for key := range perms {
			if key != "sync.read" && key != "sync.retry" {
				return fmt.Errorf("permissions has unexpected key %q", key)
			}
		}
	}
	return nil
}

func validateDocError(m map[string]any) error {
	if _, hasCode := m["code"]; !hasCode {
		return nil
	}
	if _, hasMessage := m["message"]; !hasMessage {
		return nil
	}
	code, _ := m["code"].(string)
	known := false
	for _, e := range ErrorCodeCatalog {
		if e.Code == code {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("error example uses unknown code %q", code)
	}
	if _, ok := m["retryable"].(bool); !ok {
		return fmt.Errorf("error example requires boolean retryable")
	}
	if _, ok := m["trace_id"].(string); !ok {
		return fmt.Errorf("error example requires trace_id")
	}
	return nil
}

func validateDocRetry(m map[string]any) error {
	if _, ok := m["original_event_id"]; !ok {
		return nil
	}
	eventID, _ := m["event_id"].(string)
	original, _ := m["original_event_id"].(string)
	if eventID == "" || eventID != original {
		return fmt.Errorf("retry event_id %q must equal original_event_id %q", eventID, original)
	}
	if status, _ := m["status"].(string); status != "pending" {
		return fmt.Errorf("retry status must be pending, got %q", status)
	}
	attempt, ok := m["attempt"].(json.Number)
	if !ok {
		return fmt.Errorf("retry attempt must be an integer")
	}
	n, err := attempt.Int64()
	if err != nil || n < 1 {
		return fmt.Errorf("retry attempt must be >= 1, got %v", attempt)
	}
	if reason, _ := m["reason"].(string); reason == "" {
		return fmt.Errorf("retry reason required")
	}
	return nil
}

func hasAllKeys(m map[string]any, keys ...string) error {
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return fmt.Errorf("missing required field %q", k)
		}
	}
	return nil
}

func validateDocSamples(m map[string]any) error {
	// Proof objects may appear at any depth as a value of a "proof" key; the
	// field walker validates them through validateDocumentedField's map branch
	// only for nested maps. Do an explicit check here for direct fields.
	if raw, ok := m["proof"]; ok && raw != nil {
		proof, isMap := raw.(map[string]any)
		if !isMap {
			return fmt.Errorf("proof must be an object or null")
		}
		if err := validateDocProof(proof); err != nil {
			return err
		}
	}
	if raw, ok := m["subject"]; ok {
		subject, isMap := raw.(map[string]any)
		if !isMap {
			return fmt.Errorf("subject must be an object")
		}
		kind, _ := subject["kind"].(string)
		if kind != "requirement" && kind != "epic" && kind != "story" {
			return fmt.Errorf("subject.kind %q is invalid", kind)
		}
		if id, _ := subject["id"].(string); !canonicalUUID.MatchString(id) {
			return fmt.Errorf("subject.id must be canonical UUID")
		}
	}
	if raw, ok := m["receivers"]; ok {
		receivers, isArr := raw.([]any)
		if !isArr {
			return fmt.Errorf("receivers must be an array")
		}
		for i, item := range receivers {
			r, isMap := item.(map[string]any)
			if !isMap {
				return fmt.Errorf("receivers[%d] must be an object", i)
			}
			kind, _ := r["kind"].(string)
			if kind != "user" && kind != "agent" {
				return fmt.Errorf("receivers[%d].kind %q is invalid", i, kind)
			}
			if id, _ := r["id"].(string); !canonicalUUID.MatchString(id) {
				return fmt.Errorf("receivers[%d].id must be canonical UUID", i)
			}
		}
	}
	if raw, ok := m["content"]; ok {
		content, isArr := raw.([]any)
		if !isArr {
			return fmt.Errorf("content must be an array")
		}
		seen := map[string]bool{}
		for i, item := range content {
			ref, isMap := item.(map[string]any)
			if !isMap {
				return fmt.Errorf("content[%d] must be an object", i)
			}
			kind, _ := ref["kind"].(string)
			switch kind {
			case "baseline", "change", "story", "fix", "iteration":
			default:
				return fmt.Errorf("content[%d].kind %q is invalid", i, kind)
			}
			id, _ := ref["id"].(string)
			if !canonicalUUID.MatchString(id) {
				return fmt.Errorf("content[%d].id must be canonical UUID", i)
			}
			key := kind + ":" + id
			if seen[key] {
				return fmt.Errorf("content has duplicate entry %s", key)
			}
			seen[key] = true
		}
	}
	// Merge-back request/response and local projection.
	if mb, ok := m["merge_back"].(map[string]any); ok {
		if err := hasAllKeys(mb, "status", "source", "target", "commit", "pr", "proof", "updated_at"); err != nil {
			return fmt.Errorf("merge_back: %v", err)
		}
		switch mb["status"] {
		case "pending", "merged", "verified":
		default:
			return fmt.Errorf("merge_back.status %q is invalid", mb["status"])
		}
	}
	if _, has := m["required_merge_satisfied"]; has {
		if err := hasAllKeys(m, "release_id", "merge_back", "missing_gate_items", "required_merge_satisfied"); err != nil {
			return fmt.Errorf("merge response: %v", err)
		}
		if _, ok := m["required_merge_satisfied"].(bool); !ok {
			return fmt.Errorf("required_merge_satisfied must be boolean")
		}
		if items, ok := m["missing_gate_items"].([]any); !ok || items == nil {
			return fmt.Errorf("missing_gate_items must be an array, never null")
		}
	}
	if status, ok := m["commit"]; ok && status != nil {
		s, isString := status.(string)
		if !isString || !commitSHA.MatchString(s) {
			return fmt.Errorf("commit %v must be a 7-64 character hex SHA", status)
		}
	}
	// Planned master responses.
	if data, ok := m["data"].(map[string]any); ok {
		if _, hasSync := data["sync_status"]; hasSync {
			for _, k := range []string{"id", "scope", "rev", "state", "source_version", "sync_status", "updated_at", "source", "created_by", "created_at"} {
				if _, ok := data[k]; !ok {
					return fmt.Errorf("master response missing %q", k)
				}
			}
			switch data["sync_status"] {
			case "pending", "success", "failed", "skipped_stale":
			default:
				return fmt.Errorf("sync_status %q is invalid", data["sync_status"])
			}
			if source, _ := data["source"].(string); source != "demand" {
				return fmt.Errorf("master response source must be demand, got %q", source)
			}
		}
		if _, hasEvent := data["original_event_id"]; hasEvent {
			eventID, _ := data["event_id"].(string)
			original, _ := data["original_event_id"].(string)
			if eventID != original {
				return fmt.Errorf("retry response event_id must equal original_event_id")
			}
		}
		if _, hasBaseline := data["baseline_id"]; hasBaseline {
			if _, isConfirmation := data["no"]; isConfirmation {
				if err := hasAllKeys(data, "baseline_id", "requirement_id", "no", "target", "event_id", "confirmed_at"); err != nil {
					return fmt.Errorf("baseline confirmation response: %v", err)
				}
				if no, ok := data["no"].(json.Number); !ok || func() bool { n, _ := no.Int64(); return n < 1 }() {
					return fmt.Errorf("baseline confirmation no must be >= 1")
				}
			}
		}
		if _, hasRemaining := data["remaining_receivers"]; hasRemaining {
			if err := hasAllKeys(data, "id", "status", "source_state", "to_state", "remaining_receivers", "action", "decided_by", "decided_at", "event_id"); err != nil {
				return fmt.Errorf("handover decision response: %v", err)
			}
			switch data["status"] {
			case "pending", "partially_accepted", "accepted", "rejected", "revoked":
			default:
				return fmt.Errorf("handover status %q is invalid", data["status"])
			}
			switch data["action"] {
			case "accept", "reject", "revoke", "remind":
			default:
				return fmt.Errorf("handover action %q is invalid", data["action"])
			}
		}
	}
	// Event envelopes.
	if _, hasEventID := m["event_id"]; hasEventID {
		if _, hasPayload := m["payload"]; hasPayload {
			return validateDocEvent(m)
		}
	}
	if _, hasEventType := m["event_type"]; hasEventType {
		if err := validateDocSyncRecord(m); err != nil {
			return err
		}
	}
	// Projection items.
	if _, hasItems := m["items"]; hasItems {
		if rawItems, ok := m["items"].([]any); ok {
			for i, item := range rawItems {
				obj, isMap := item.(map[string]any)
				if !isMap {
					continue
				}
				if _, hasMaster := obj["master"]; !hasMaster {
					continue
				}
				if err := hasAllKeys(obj, "id", "scope", "master", "local", "stale", "stale_reason", "sync_status"); err != nil {
					return fmt.Errorf("projection item[%d]: %v", i, err)
				}
				if _, ok := obj["stale"].(bool); !ok {
					return fmt.Errorf("projection item[%d].stale must be boolean", i)
				}
				local, _ := obj["local"].(map[string]any)
				if progress, ok := local["progress"].(map[string]any); ok {
					if err := validateProgress(progress); err != nil {
						return fmt.Errorf("projection item[%d].local.progress: %w", i, err)
					}
				}
			}
		}
	}
	return nil
}

func validateDocSyncRecord(m map[string]any) error {
	if err := hasAllKeys(m, "event_id", "rev", "object_type", "object_id", "event_type", "source_version", "status", "attempt", "last_error", "updated_at"); err != nil {
		return fmt.Errorf("sync record: %v", err)
	}
	eventType, _ := m["event_type"].(string)
	if eventType != PlanningEventIterationChanged && eventType != PlanningEventReleaseChanged {
		return fmt.Errorf("sync record event_type %q is invalid", eventType)
	}
	if rawAction, present := m["action"]; present {
		action, ok := rawAction.(string)
		if !ok {
			return fmt.Errorf("sync record action must be a string")
		}
		switch action {
		case SyncActionCreate, SyncActionChange, SyncActionComplete, SyncActionCancel, SyncActionArchive:
		default:
			return fmt.Errorf("sync record action %q is invalid", action)
		}
		if state, ok := m["target_state"].(string); ok && state == "" {
			return fmt.Errorf("sync record target_state must be non-empty when present")
		}
	}
	status, _ := m["status"].(string)
	switch status {
	case SyncStatusPending, SyncStatusSuccess, SyncStatusFailed, SyncStatusSkipped:
	default:
		return fmt.Errorf("sync record status %q is invalid", status)
	}
	return nil
}

func validateProgress(progress map[string]any) error {
	total, hasTotal := progress["total"].(json.Number)
	done, hasDone := progress["done"].(json.Number)
	if !hasTotal || !hasDone {
		return fmt.Errorf("total and done must be integers")
	}
	totalN, err1 := total.Int64()
	doneN, err2 := done.Int64()
	if err1 != nil || err2 != nil || totalN < 0 || doneN < 0 || doneN > totalN {
		return fmt.Errorf("progress %v/%v must satisfy 0 <= done <= total", done, total)
	}
	return nil
}

func validateDocEvent(m map[string]any) error {
	for _, k := range []string{"event_id", "tenant_id", "scope", "source", "stream_id", "seq", "schema_version", "type", "actor", "occurred_at", "trace_id", "refs", "payload"} {
		if _, ok := m[k]; !ok {
			return fmt.Errorf("event envelope missing %q", k)
		}
	}
	if _, ok := m["scope"].(map[string]any); !ok {
		return fmt.Errorf("event scope must be an object")
	}
	source, _ := m["source"].(string)
	if source != "demand" && source != "execution" {
		return fmt.Errorf("event source %q must be demand or execution", source)
	}
	if v, _ := m["schema_version"].(string); v != "v0.1" {
		return fmt.Errorf("event schema_version must be v0.1, got %q", v)
	}
	seq, ok := m["seq"].(json.Number)
	if !ok {
		return fmt.Errorf("event seq must be an integer")
	}
	if n, err := seq.Int64(); err != nil || n < 1 {
		return fmt.Errorf("event seq must be >= 1")
	}
	stream, _ := m["stream_id"].(string)
	prefix, id, found := strings.Cut(stream, ":")
	if !found || prefix == "" || !canonicalUUID.MatchString(id) {
		return fmt.Errorf("event stream_id %q must be <object_type>:<uuid>", stream)
	}
	eventID, _ := m["event_id"].(string)
	if !canonicalUUID.MatchString(eventID) {
		return fmt.Errorf("event_id must be canonical UUID")
	}
	actor, ok := m["actor"].(map[string]any)
	if !ok {
		return fmt.Errorf("actor must be an object")
	}
	actorType, _ := actor["type"].(string)
	switch actorType {
	case "user", "agent":
		if id, _ := actor["id"].(string); !canonicalUUID.MatchString(id) {
			return fmt.Errorf("actor.id must be canonical UUID for %s", actorType)
		}
		if actorType == "agent" {
			if tid, _ := actor["task_id"].(string); !canonicalUUID.MatchString(tid) {
				return fmt.Errorf("agent actor requires task_id UUID")
			}
		}
	case "system":
		if id, present := actor["id"]; !present || id != nil {
			return fmt.Errorf("system actor must have id null")
		}
	default:
		return fmt.Errorf("actor.type %q is invalid", actorType)
	}
	refs, ok := m["refs"].(map[string]any)
	if !ok {
		return fmt.Errorf("refs must be an object")
	}
	for k, v := range refs {
		switch rv := v.(type) {
		case nil:
		case string:
			if uuidShape.MatchString(rv) && !canonicalUUID.MatchString(rv) {
				return fmt.Errorf("refs.%s UUID %q is not canonical", k, rv)
			}
		case []any:
			for i, item := range rv {
				s, isString := item.(string)
				if !isString || !canonicalUUID.MatchString(s) {
					return fmt.Errorf("refs.%s[%d] must be UUID", k, i)
				}
			}
		default:
			return fmt.Errorf("refs.%s must be UUID string, array, or null", k)
		}
	}
	payload, ok := m["payload"].(map[string]any)
	if !ok {
		return fmt.Errorf("payload must be an object")
	}
	typ, _ := m["type"].(string)
	switch typ {
	case "demand.baseline.confirmed":
		if err := hasAllKeys(payload, "baseline_id", "requirement_id", "no", "source_version", "snapshot", "target", "acceptance_refs", "proof"); err != nil {
			return fmt.Errorf("baseline payload: %v", err)
		}
		if _, bad := payload["event_id"]; bad {
			return fmt.Errorf("baseline payload must not repeat event_id")
		}
		if _, ok := payload["snapshot"].(map[string]any); !ok {
			return fmt.Errorf("baseline snapshot must be an object")
		}
		refs, isArr := payload["acceptance_refs"].([]any)
		if !isArr {
			return fmt.Errorf("baseline acceptance_refs must be an array")
		}
		for i, item := range refs {
			r, isMap := item.(map[string]any)
			if !isMap {
				return fmt.Errorf("acceptance_refs[%d] must be an object", i)
			}
			if err := hasAllKeys(r, "kind", "criteria", "assignee"); err != nil {
				return fmt.Errorf("acceptance_refs[%d]: %v", i, err)
			}
			switch r["kind"] {
			case "stage_acceptance", "final_acceptance", "user_final":
			default:
				return fmt.Errorf("acceptance_refs[%d].kind %q invalid", i, r["kind"])
			}
		}
	case "planning.iteration.changed", "planning.release.changed":
		if err := hasAllKeys(payload, "action", "master", "parent_refs"); err != nil {
			return fmt.Errorf("planning payload: %v", err)
		}
		switch payload["action"] {
		case "created", "updated", "scope_changed", "state_changed", "archived":
		default:
			return fmt.Errorf("planning action %q invalid", payload["action"])
		}
		master, ok := payload["master"].(map[string]any)
		if !ok {
			return fmt.Errorf("planning master must be an object")
		}
		parent, ok := payload["parent_refs"].(map[string]any)
		if !ok {
			return fmt.Errorf("parent_refs must be an object")
		}
		for _, k := range []string{"release", "baselines", "changes", "iterations", "stories"} {
			v, present := parent[k]
			if !present {
				return fmt.Errorf("parent_refs missing %q", k)
			}
			if k != "release" {
				if _, isArr := v.([]any); !isArr {
					return fmt.Errorf("parent_refs.%s must be an array, never null", k)
				}
			}
		}
		if err := validatePlanningParentRefs(typ, master, parent); err != nil {
			return err
		}
	case "delivery.progress.changed":
		if err := hasAllKeys(payload, "story_id", "epic_id", "requirement_id", "baseline_id", "iteration_id", "release_id", "issue_id", "run_id", "pr_id", "state", "progress", "test_evidence", "source_version"); err != nil {
			return fmt.Errorf("delivery progress payload: %v", err)
		}
		progress, ok := payload["progress"].(json.Number)
		if !ok {
			return fmt.Errorf("delivery progress must be integer")
		}
		if n, err := progress.Int64(); err != nil || n < 0 || n > 100 {
			return fmt.Errorf("delivery progress must be 0-100")
		}
		evidence, ok := payload["test_evidence"].([]any)
		if !ok {
			return fmt.Errorf("test_evidence must be an array, never null")
		}
		for i, item := range evidence {
			proof, isMap := item.(map[string]any)
			if !isMap {
				return fmt.Errorf("test_evidence[%d] must be an object", i)
			}
			if err := validateDocProof(proof); err != nil {
				return fmt.Errorf("test_evidence[%d]: %w", i, err)
			}
		}
	case "delivery.acceptance.changed":
		if err := hasAllKeys(payload, "acceptance_id", "requirement_id", "baseline_id", "story_id", "acceptance_kind", "round", "result", "decided_by", "source", "proof", "source_version"); err != nil {
			return fmt.Errorf("delivery acceptance payload: %v", err)
		}
		switch payload["acceptance_kind"] {
		case "stage_acceptance", "final_acceptance", "user_final":
		default:
			return fmt.Errorf("acceptance_kind %q invalid", payload["acceptance_kind"])
		}
		switch payload["result"] {
		case "pending", "exempt":
			if payload["decided_by"] != nil || payload["proof"] != nil {
				return fmt.Errorf("system-generated %v requires null decided_by and proof", payload["result"])
			}
		case "passed", "returned", "rejected":
			if payload["decided_by"] == nil || payload["proof"] == nil {
				return fmt.Errorf("human acceptance result requires decided_by and proof")
			}
		default:
			return fmt.Errorf("acceptance result %q invalid", payload["result"])
		}
	case "delivery.merge.changed":
		if err := hasAllKeys(payload, "release_id", "baseline_ids", "story_id", "issue_id", "pr_id", "source", "target", "commit", "status", "proof", "source_version"); err != nil {
			return fmt.Errorf("delivery merge payload: %v", err)
		}
		if _, ok := payload["baseline_ids"].([]any); !ok {
			return fmt.Errorf("baseline_ids must be an array, never null")
		}
		switch payload["status"] {
		case "pending", "merged", "verified":
		default:
			return fmt.Errorf("merge status %q invalid", payload["status"])
		}
		if commit, _ := payload["commit"].(string); !commitSHA.MatchString(commit) {
			return fmt.Errorf("merge commit %q invalid", commit)
		}
		if _, ok := payload["proof"].(map[string]any); !ok {
			return fmt.Errorf("merge proof must be an object")
		}
	default:
		return fmt.Errorf("unknown event type %q", typ)
	}
	return nil
}

func validatePlanningParentRefs(typ string, master, parent map[string]any) error {
	if typ == "planning.iteration.changed" {
		if parent["release"] != nil {
			return fmt.Errorf("iteration parent_refs.release must be null")
		}
		for _, k := range []string{"baselines", "changes", "iterations", "stories"} {
			if arr, ok := parent[k].([]any); !ok || len(arr) != 0 {
				return fmt.Errorf("iteration parent_refs.%s must be empty", k)
			}
		}
		for _, k := range []string{"id", "scope", "name", "start_at", "end_at", "state", "source_version", "source", "created_by", "updated_at"} {
			if _, ok := master[k]; !ok {
				return fmt.Errorf("iteration master missing %q", k)
			}
		}
		return nil
	}
	for _, k := range []string{"id", "scope", "number", "kind", "parent", "main", "target", "must_merge", "content", "state", "published_at", "closed_at", "source_version", "source", "created_by", "updated_at"} {
		if _, ok := master[k]; !ok {
			return fmt.Errorf("release master missing %q", k)
		}
	}
	if parent["release"] != master["parent"] {
		return fmt.Errorf("parent_refs.release must equal master.parent")
	}
	want := map[string][]any{"baselines": {}, "changes": {}, "iterations": {}, "stories": {}}
	if content, ok := master["content"].([]any); ok {
		for _, item := range content {
			ref, _ := item.(map[string]any)
			kind, _ := ref["kind"].(string)
			id, _ := ref["id"].(string)
			switch kind {
			case "baseline":
				want["baselines"] = append(want["baselines"], id)
			case "change":
				want["changes"] = append(want["changes"], id)
			case "iteration":
				want["iterations"] = append(want["iterations"], id)
			case "story":
				want["stories"] = append(want["stories"], id)
			}
		}
	}
	for k, wantIDs := range want {
		got, _ := parent[k].([]any)
		if len(got) != len(wantIDs) {
			return fmt.Errorf("parent_refs.%s length %d, want %d", k, len(got), len(wantIDs))
		}
		for i := range wantIDs {
			if got[i] != wantIDs[i] {
				return fmt.Errorf("parent_refs.%s[%d] = %v, want %v", k, i, got[i], wantIDs[i])
			}
		}
	}
	return nil
}

// splitTableRow splits a Markdown table row on unescaped pipes and unescapes
// the `\|` used in table cells.
func splitTableRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		if line[i] == '\\' && i+1 < len(line) && line[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if line[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(line[i])
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

func section(doc, start, end string) string {
	_, rest, ok := strings.Cut(doc, start)
	if !ok {
		return ""
	}
	body, _, _ := strings.Cut(rest, end)
	return body
}

func trimCode(s string) string {
	return strings.Trim(strings.TrimSpace(s), "`")
}

func TestContractPermissionTableMatchesCatalog(t *testing.T) {
	doc := readContract(t)
	sec := section(doc, "## 8. Permission key catalog", "### 8.1")
	if sec == "" {
		t.Fatal("permission catalog section not found")
	}
	rows := map[Permission]PermissionSpec{}
	for _, line := range strings.Split(sec, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "| `") {
			continue
		}
		cells := splitTableRow(line)
		if len(cells) != 4 {
			t.Errorf("permission row has %d cells, want 4: %s", len(cells), line)
			continue
		}
		key := Permission(trimCode(cells[0]))
		human := cells[1]
		if human != "yes" && human != "no" {
			t.Errorf("permission %s: human only column %q must be yes or no", key, human)
		}
		spec, found := LookupPermission(key)
		if !found {
			t.Errorf("contract permission %s is not in PermissionCatalog", key)
			continue
		}
		if _, dup := rows[key]; dup {
			t.Errorf("contract permission %s listed twice", key)
		}
		rows[key] = spec
		if spec.HumanOnly != (human == "yes") {
			t.Errorf("permission %s: contract human_only=%s, catalog %v", key, human, spec.HumanOnly)
		}
		if spec.DefaultRole != cells[2] {
			t.Errorf("permission %s: contract default role %q, catalog %q", key, cells[2], spec.DefaultRole)
		}
		if want := strings.ReplaceAll(cells[3], "`", ""); spec.Covers != want {
			t.Errorf("permission %s: contract coverage %q, catalog %q", key, want, spec.Covers)
		}
	}
	if len(rows) != len(PermissionCatalog) {
		t.Errorf("contract lists %d permission keys, catalog has %d", len(rows), len(PermissionCatalog))
	}
	for _, spec := range PermissionCatalog {
		if _, ok := rows[spec.Key]; !ok {
			t.Errorf("catalog permission %s is missing from the contract table", spec.Key)
		}
	}
}

func TestContractEndpointTableMatchesCatalog(t *testing.T) {
	doc := readContract(t)
	sec := section(doc, "## 9. Endpoint catalog", "## 10. Events")
	if sec == "" {
		t.Fatal("endpoint catalog section not found")
	}
	rows := map[string]Endpoint{}
	for _, line := range strings.Split(sec, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "| ") {
			continue
		}
		cells := splitTableRow(line)
		if len(cells) < 2 {
			continue
		}
		method := cells[0]
		switch method {
		case "GET", "POST", "PATCH", "PUT", "DELETE":
		default:
			continue
		}
		if len(cells) != 5 {
			t.Errorf("endpoint row %s %s has %d cells, want 5", method, cells[1], len(cells))
			continue
		}
		path := trimCode(cells[1])
		perm := Permission(trimCode(cells[2]))
		scope := cells[3]
		desc := cells[4]
		key := EndpointKey(method, path)
		if _, dup := rows[key]; dup {
			t.Errorf("contract endpoint %s %s listed twice", method, path)
		}
		ep, found := LookupEndpoint(method, path)
		if !found {
			t.Errorf("contract endpoint %s %s is not in EndpointCatalog", method, path)
			continue
		}
		rows[key] = ep
		if ep.Permission != perm {
			t.Errorf("%s %s: contract permission %s, catalog %s", method, path, perm, ep.Permission)
		}
		if string(ep.ScopeFrom) != scope {
			t.Errorf("%s %s: contract scope %s, catalog %s", method, path, scope, ep.ScopeFrom)
		}
		if want := strings.ReplaceAll(desc, "`", ""); ep.Description != want {
			t.Errorf("%s %s: contract description %q, catalog %q", method, path, want, ep.Description)
		}
	}
	if len(rows) != len(EndpointCatalog) {
		t.Errorf("contract lists %d endpoints, catalog has %d", len(rows), len(EndpointCatalog))
	}
	for _, ep := range EndpointCatalog {
		if _, ok := rows[EndpointKey(ep.Method, ep.Path)]; !ok {
			t.Errorf("catalog endpoint %s %s is missing from the contract table", ep.Method, ep.Path)
		}
	}
	// Direct or dynamic binding rule, mirrored from the implementation catalog.
	direct := map[Permission]bool{}
	for _, ep := range EndpointCatalog {
		direct[ep.Permission] = true
	}
	for _, spec := range PermissionCatalog {
		if direct[spec.Key] {
			if _, dynamic := DynamicPermissionBindings[spec.Key]; dynamic {
				t.Errorf("permission %s both directly bound and dynamically mapped", spec.Key)
			}
			continue
		}
		binding, ok := DynamicPermissionBindings[spec.Key]
		if !ok {
			t.Errorf("permission %s is neither directly bound nor dynamically mapped", spec.Key)
			continue
		}
		if _, ok := LookupEndpoint(binding.Method, binding.Path); !ok {
			t.Errorf("dynamic binding for %s references unknown endpoint %s %s", spec.Key, binding.Method, binding.Path)
		}
	}
	if _, ok := DynamicPermissionBindings[PermAcceptanceUserConfirm]; !ok {
		t.Error("acceptance.user_confirm must be a named dynamic binding")
	}
}

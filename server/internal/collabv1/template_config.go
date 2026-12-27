package collabv1

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Template lifecycle states. Draft versions may be edited and then activated
// or archived; active versions are immutable and participate in effective
// resolution until archived; archived versions are terminal, retained for
// history, and never resolved.
const (
	TemplateVersionDraft    = "draft"
	TemplateVersionActive   = "active"
	TemplateVersionArchived = "archived"
)

// Field types and built-in requirement fields.
const (
	FieldTypeText        = "text"
	FieldTypeTextarea    = "textarea"
	FieldTypeNumber      = "number"
	FieldTypeDate        = "date"
	FieldTypeSelect      = "select"
	FieldTypeMultiselect = "multiselect"
	FieldTypeUser        = "user"
	FieldTypeBoolean     = "boolean"
)

// Gate countersign modes, gate return targets, and acceptance return targets.
const (
	GateModeAll        = "all"
	GateModeAny        = "any"
	GateModeSequential = "sequential"

	GateReturnCurrent  = "current"
	GateReturnPrevious = "previous"

	AcceptanceReturnResubmit = "resubmit"
)

// BuiltinFieldTypes lists the fixed requirement fields every template may
// reference in state field lists and transition rules. Custom fields cannot
// redefine these keys.
var BuiltinFieldTypes = map[string]string{
	"title":               FieldTypeText,
	"goal":                FieldTypeTextarea,
	"scope":               FieldTypeTextarea,
	"acceptance_criteria": FieldTypeTextarea,
	"constraints":         FieldTypeTextarea,
	"priority":            FieldTypeText,
	"owner":               FieldTypeUser,
	"expected_at":         FieldTypeDate,
}

var (
	configSlugRe  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	configStageRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

// FieldDef defines a custom requirement field.
type FieldDef struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Default  any      `json:"default,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// StateDef defines one state of a requirement workflow template.
type StateDef struct {
	Code              string   `json:"code"`
	Name              string   `json:"name"`
	Initial           bool     `json:"initial"`
	Terminal          bool     `json:"terminal"`
	BaselineConfirmed bool     `json:"baseline_confirmed"`
	EditableFields    []string `json:"editable_fields"`
	VisibleFields     []string `json:"visible_fields"`
}

// ReceiverScope constrains who may receive a handover for an edge. Kinds is
// always present when handover_required is true. Roles and user_ids narrow
// eligible user receivers only; agent receivers require kinds to allow agent
// and both roles and user_ids to be empty.
type ReceiverScope struct {
	Kinds   []string `json:"kinds"`
	Roles   []string `json:"roles,omitempty"`
	UserIDs []string `json:"user_ids,omitempty"`
}

// EdgeDef defines one allowed transition of the transition matrix together
// with its field, comment, handover, and receiver rules.
type EdgeDef struct {
	From             string         `json:"from"`
	To               string         `json:"to"`
	Label            string         `json:"label,omitempty"`
	RequiredFields   []string       `json:"required_fields"`
	Defaults         map[string]any `json:"defaults"`
	EditableFields   []string       `json:"editable_fields"`
	CommentRequired  bool           `json:"comment_required"`
	HandoverRequired bool           `json:"handover_required"`
	ReceiverScope    *ReceiverScope `json:"receiver_scope,omitempty"`
}

// GateDef defines a stage gate check configuration.
type GateDef struct {
	Stage              string   `json:"stage"`
	Name               string   `json:"name"`
	Enabled            *bool    `json:"enabled"`
	Roles              []string `json:"roles"`
	CountersignMode    string   `json:"countersign_mode"`
	EvidenceRequired   bool     `json:"evidence_required"`
	AllowExempt        bool     `json:"allow_exempt"`
	SeparationOfDuties *bool    `json:"separation_of_duties"`
	HandoverRequired   bool     `json:"handover_required"`
	ReturnTo           string   `json:"return_to"`
}

// AcceptanceDef defines one acceptance stage configuration.
type AcceptanceDef struct {
	Key              string   `json:"key"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	Roles            []string `json:"roles"`
	Assignees        []string `json:"assignees"`
	Criteria         string   `json:"criteria"`
	EvidenceRequired bool     `json:"evidence_required"`
	ReturnTo         string   `json:"return_to"`
}

// TemplateConfig is the complete configuration payload of a template version.
type TemplateConfig struct {
	Fields            []FieldDef
	States            []StateDef
	Edges             []EdgeDef
	Gates             []GateDef
	Acceptances       []AcceptanceDef
	StoryStateLinkage map[string]string
}

// Normalize fills defaults and replaces nil collections with empty ones so the
// stored JSON and API responses always contain arrays and objects, never null.
func (c *TemplateConfig) Normalize() {
	if c.Fields == nil {
		c.Fields = []FieldDef{}
	}
	if c.States == nil {
		c.States = []StateDef{}
	}
	if c.Edges == nil {
		c.Edges = []EdgeDef{}
	}
	if c.Gates == nil {
		c.Gates = []GateDef{}
	}
	if c.Acceptances == nil {
		c.Acceptances = []AcceptanceDef{}
	}
	if c.StoryStateLinkage == nil {
		c.StoryStateLinkage = map[string]string{}
	}
	for i := range c.Fields {
		if c.Fields[i].Label == "" {
			c.Fields[i].Label = c.Fields[i].Key
		}
		if c.Fields[i].Options == nil && (c.Fields[i].Type == FieldTypeSelect || c.Fields[i].Type == FieldTypeMultiselect) {
			c.Fields[i].Options = []string{}
		}
		if c.Fields[i].Default != nil {
			c.Fields[i].Default = normalizeConfigValue(c.Fields[i].Default)
		}
	}
	for i := range c.States {
		c.States[i].EditableFields = nonNilStrings(c.States[i].EditableFields)
		c.States[i].VisibleFields = nonNilStrings(c.States[i].VisibleFields)
	}
	for i := range c.Edges {
		c.Edges[i].RequiredFields = nonNilStrings(c.Edges[i].RequiredFields)
		c.Edges[i].EditableFields = nonNilStrings(c.Edges[i].EditableFields)
		if c.Edges[i].Defaults == nil {
			c.Edges[i].Defaults = map[string]any{}
		}
		for k, v := range c.Edges[i].Defaults {
			c.Edges[i].Defaults[k] = normalizeConfigValue(v)
		}
		if c.Edges[i].ReceiverScope != nil {
			rs := c.Edges[i].ReceiverScope
			rs.Kinds = nonNilStrings(rs.Kinds)
			if len(rs.Roles) == 0 && len(rs.UserIDs) == 0 && len(rs.Kinds) == 0 {
				c.Edges[i].ReceiverScope = nil
			}
		}
	}
	for i := range c.Gates {
		if c.Gates[i].Enabled == nil {
			v := true
			c.Gates[i].Enabled = &v
		}
		if c.Gates[i].SeparationOfDuties == nil {
			v := true
			c.Gates[i].SeparationOfDuties = &v
		}
		if c.Gates[i].CountersignMode == "" {
			c.Gates[i].CountersignMode = GateModeAll
		}
		if c.Gates[i].ReturnTo == "" {
			c.Gates[i].ReturnTo = GateReturnCurrent
		}
		if c.Gates[i].Name == "" {
			c.Gates[i].Name = c.Gates[i].Stage
		}
		c.Gates[i].Roles = nonNilStrings(c.Gates[i].Roles)
	}
	for i := range c.Acceptances {
		if c.Acceptances[i].Name == "" {
			c.Acceptances[i].Name = c.Acceptances[i].Key
		}
		if c.Acceptances[i].ReturnTo == "" {
			c.Acceptances[i].ReturnTo = AcceptanceReturnResubmit
		}
		c.Acceptances[i].Roles = nonNilStrings(c.Acceptances[i].Roles)
		c.Acceptances[i].Assignees = nonNilStrings(c.Acceptances[i].Assignees)
	}
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func normalizeConfigValue(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case []string:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out
	default:
		return v
	}
}

// Validate checks the whole template configuration and rejects illegal or
// contradictory definitions with a field-addressed 400 INVALID_FIELD error.
func (c *TemplateConfig) Validate() *Error {
	if c == nil {
		return ErrInvalidField("", "template configuration is required")
	}
	if len(c.StoryStateLinkage) > maxStoryStateLinks {
		return ErrInvalidField("story_state_linkage", "story_state_linkage must contain at most 100 entries")
	}
	if len(c.StoryStateLinkage) > 0 {
		normalized := make(map[string]string, len(c.StoryStateLinkage))
		for storyState, epicState := range c.StoryStateLinkage {
			storyKey := strings.TrimSpace(storyState)
			epicValue := strings.TrimSpace(epicState)
			if !configSlugRe.MatchString(storyKey) {
				return ErrInvalidField("story_state_linkage", "story state keys must match ^[a-z][a-z0-9_-]{0,63}$")
			}
			if !configSlugRe.MatchString(epicValue) {
				return ErrInvalidField("story_state_linkage", "epic state values must match ^[a-z][a-z0-9_-]{0,63}$")
			}
			if _, exists := normalized[storyKey]; exists {
				return ErrInvalidField("story_state_linkage", "duplicate story state key after normalization")
			}
			normalized[storyKey] = epicValue
		}
		c.StoryStateLinkage = normalized
	}
	fieldTypes := map[string]string{}
	fieldOptions := map[string][]string{}
	for key, typ := range BuiltinFieldTypes {
		fieldTypes[key] = typ
	}

	// Custom fields.
	seenFields := map[string]bool{}
	for i := range c.Fields {
		f := &c.Fields[i]
		path := fmt.Sprintf("fields[%d]", i)
		f.Key = strings.TrimSpace(f.Key)
		f.Label = strings.TrimSpace(f.Label)
		f.Type = strings.TrimSpace(f.Type)
		if !configSlugRe.MatchString(f.Key) {
			return ErrInvalidField(path+".key", "field key must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		if _, builtin := BuiltinFieldTypes[f.Key]; builtin {
			return ErrInvalidField(path+".key", "field key is reserved for a built-in field")
		}
		if seenFields[f.Key] {
			return ErrInvalidField(path+".key", "duplicate field key")
		}
		seenFields[f.Key] = true
		if len(f.Label) > 200 {
			return ErrInvalidField(path+".label", "label must be at most 200 characters")
		}
		if !validFieldType(f.Type) {
			return ErrInvalidField(path+".type", "field type must be text, textarea, number, date, select, multiselect, user or boolean")
		}
		options, err := normalizeOptions(path+".options", f.Type, f.Options)
		if err != nil {
			return err
		}
		f.Options = options
		fieldTypes[f.Key] = f.Type
		fieldOptions[f.Key] = options
		if f.Default != nil {
			if err := validateConfigValue(path+".default", f.Type, options, f.Default); err != nil {
				return err
			}
		}
	}

	// States.
	if len(c.States) < 2 {
		return ErrInvalidField("states", "at least two states are required (initial and baseline-confirmed)")
	}
	stateByCode := map[string]int{}
	initialCode, baselineCode := "", ""
	initialCount, baselineCount := 0, 0
	for i := range c.States {
		st := &c.States[i]
		path := fmt.Sprintf("states[%d]", i)
		st.Code = strings.TrimSpace(st.Code)
		st.Name = strings.TrimSpace(st.Name)
		if !configSlugRe.MatchString(st.Code) {
			return ErrInvalidField(path+".code", "state code must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		if _, dup := stateByCode[st.Code]; dup {
			return ErrInvalidField(path+".code", "duplicate state code")
		}
		stateByCode[st.Code] = i
		if st.Name == "" || len(st.Name) > 200 {
			return ErrInvalidField(path+".name", "state name is required and must be at most 200 characters")
		}
		if st.Initial {
			initialCount++
			initialCode = st.Code
		}
		if st.BaselineConfirmed {
			baselineCount++
			baselineCode = st.Code
		}
		if err := validateFieldList(path+".editable_fields", st.EditableFields, fieldTypes); err != nil {
			return err
		}
		if err := validateFieldList(path+".visible_fields", st.VisibleFields, fieldTypes); err != nil {
			return err
		}
		st.EditableFields = dedupeStrings(st.EditableFields)
		st.VisibleFields = dedupeStrings(st.VisibleFields)
		if len(st.VisibleFields) > 0 {
			visible := stringSet(st.VisibleFields)
			for _, field := range st.EditableFields {
				if !visible[field] {
					return ErrInvalidField(path+".editable_fields", "editable fields must be visible in the same state")
				}
			}
		}
	}
	if initialCount != 1 {
		return ErrInvalidField("states", "exactly one initial state is required")
	}
	if baselineCount != 1 {
		return ErrInvalidField("states", "exactly one baseline_confirmed state is required")
	}
	if initialCode == baselineCode {
		return ErrInvalidField("states", "the initial state cannot be the baseline_confirmed state")
	}
	for i := range c.States {
		st := &c.States[i]
		path := fmt.Sprintf("states[%d]", i)
		if st.Terminal && st.BaselineConfirmed {
			return ErrInvalidField(path+".baseline_confirmed", "the baseline_confirmed state cannot be terminal")
		}
		if st.Initial && st.Terminal {
			return ErrInvalidField(path+".terminal", "the initial state cannot be terminal")
		}
	}

	// Gates are validated before edges and acceptances so return paths and
	// stage references can be checked against the configured stage set.
	if len(c.Gates) > 0 {
		c.Gates = append([]GateDef(nil), c.Gates...)
	}
	gateStages := map[string]bool{}
	for i := range c.Gates {
		g := &c.Gates[i]
		path := fmt.Sprintf("gates[%d]", i)
		g.Stage = strings.TrimSpace(g.Stage)
		g.Name = strings.TrimSpace(g.Name)
		if !configStageRe.MatchString(g.Stage) {
			return ErrInvalidField(path+".stage", "gate stage must match ^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")
		}
		if gateStages[g.Stage] {
			return ErrInvalidField(path+".stage", "duplicate gate stage")
		}
		gateStages[g.Stage] = true
		if g.Name == "" || len(g.Name) > 200 {
			return ErrInvalidField(path+".name", "gate name is required and must be at most 200 characters")
		}
		if g.Enabled == nil {
			v := true
			g.Enabled = &v
		}
		if g.SeparationOfDuties == nil {
			v := true
			g.SeparationOfDuties = &v
		}
		if g.CountersignMode == "" {
			g.CountersignMode = GateModeAll
		}
		if g.ReturnTo == "" {
			g.ReturnTo = GateReturnCurrent
		}
		switch g.CountersignMode {
		case GateModeAll, GateModeAny, GateModeSequential:
		default:
			return ErrInvalidField(path+".countersign_mode", "countersign_mode must be all, any or sequential")
		}
		switch g.ReturnTo {
		case GateReturnCurrent, GateReturnPrevious:
		default:
			return ErrInvalidField(path+".return_to", "return_to must be current or previous")
		}
		if err := validateRoleList(path+".roles", g.Roles); err != nil {
			return err
		}
		g.Roles = dedupeStrings(g.Roles)
		if *g.Enabled && len(g.Roles) == 0 {
			return ErrInvalidField(path+".roles", "an enabled gate requires at least one check role")
		}
	}

	// Edges (transition matrix).
	if len(c.Edges) == 0 {
		return ErrInvalidField("edges", "at least one transition edge is required")
	}
	edgePairs := map[string]bool{}
	outgoing := map[string][]string{}
	for i := range c.Edges {
		e := &c.Edges[i]
		path := fmt.Sprintf("edges[%d]", i)
		e.From = strings.TrimSpace(e.From)
		e.To = strings.TrimSpace(e.To)
		e.Label = strings.TrimSpace(e.Label)
		fromIdx, fromOK := stateByCode[e.From]
		if !fromOK {
			return ErrInvalidField(path+".from", "from state is not defined in states")
		}
		toIdx, toOK := stateByCode[e.To]
		if !toOK {
			return ErrInvalidField(path+".to", "to state is not defined in states")
		}
		if e.From == e.To {
			return ErrInvalidField(path+".to", "self transitions are not allowed")
		}
		if c.States[fromIdx].Terminal {
			return ErrInvalidField(path+".from", "terminal states cannot have outgoing transitions")
		}
		pair := e.From + "\x00" + e.To
		if edgePairs[pair] {
			return ErrInvalidField(path, "duplicate transition edge")
		}
		edgePairs[pair] = true
		outgoing[e.From] = append(outgoing[e.From], e.To)
		_ = toIdx

		if len(e.Label) > 200 {
			return ErrInvalidField(path+".label", "label must be at most 200 characters")
		}
		if err := validateFieldList(path+".required_fields", e.RequiredFields, fieldTypes); err != nil {
			return err
		}
		if err := validateFieldList(path+".editable_fields", e.EditableFields, fieldTypes); err != nil {
			return err
		}
		e.RequiredFields = dedupeStrings(e.RequiredFields)
		e.EditableFields = dedupeStrings(e.EditableFields)
		editable := stringSet(e.EditableFields)
		for _, field := range e.RequiredFields {
			if !editable[field] {
				return ErrInvalidField(path+".required_fields", "required fields must also be listed in editable_fields")
			}
		}
		if e.Defaults == nil {
			e.Defaults = map[string]any{}
		}
		keys := make([]string, 0, len(e.Defaults))
		for k := range e.Defaults {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, field := range keys {
			typ, ok := fieldTypes[field]
			if !ok {
				return ErrInvalidField(path+".defaults."+field, "default references an unknown field")
			}
			if err := validateConfigValue(path+".defaults."+field, typ, fieldOptions[field], e.Defaults[field]); err != nil {
				return err
			}
		}

		if e.HandoverRequired {
			if e.ReceiverScope == nil || len(e.ReceiverScope.Kinds) == 0 {
				return ErrInvalidField(path+".receiver_scope", "receiver_scope.kinds is required when handover_required is true")
			}
		} else if e.ReceiverScope != nil && (len(e.ReceiverScope.Kinds) > 0 || len(e.ReceiverScope.Roles) > 0 || len(e.ReceiverScope.UserIDs) > 0) {
			return ErrInvalidField(path+".receiver_scope", "receiver_scope must be empty unless handover_required is true")
		}
		if e.ReceiverScope != nil {
			rs := e.ReceiverScope
			rs.Kinds = dedupeStrings(rs.Kinds)
			for _, kind := range rs.Kinds {
				if kind != "user" && kind != "agent" {
					return ErrInvalidField(path+".receiver_scope.kinds", "receiver kinds must be user or agent")
				}
			}
			if err := validateRoleList(path+".receiver_scope.roles", rs.Roles); err != nil {
				return err
			}
			rs.Roles = dedupeStrings(rs.Roles)
			if err := validateUUIDList(path+".receiver_scope.user_ids", rs.UserIDs); err != nil {
				return err
			}
			rs.UserIDs = dedupeStrings(rs.UserIDs)
			if !e.HandoverRequired && len(rs.Kinds) == 0 && len(rs.Roles) == 0 && len(rs.UserIDs) == 0 {
				e.ReceiverScope = nil
			}
		}
	}

	// Reachability: every state must be reachable from the initial state and
	// every non-terminal state must have a way forward.
	reachable := map[string]bool{initialCode: true}
	queue := []string{initialCode}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range outgoing[cur] {
			if !reachable[next] {
				reachable[next] = true
				queue = append(queue, next)
			}
		}
	}
	for _, st := range c.States {
		if !reachable[st.Code] {
			return ErrInvalidField("edges", "state "+st.Code+" is not reachable from the initial state")
		}
		if !st.Terminal && len(outgoing[st.Code]) == 0 {
			return ErrInvalidField("edges", "non-terminal state "+st.Code+" has no outgoing transition")
		}
	}

	// Acceptance stages.
	seenAcceptance := map[string]bool{}
	for i := range c.Acceptances {
		a := &c.Acceptances[i]
		path := fmt.Sprintf("acceptances[%d]", i)
		a.Key = strings.TrimSpace(a.Key)
		a.Name = strings.TrimSpace(a.Name)
		a.Kind = strings.TrimSpace(a.Kind)
		a.Criteria = strings.TrimSpace(a.Criteria)
		a.ReturnTo = strings.TrimSpace(a.ReturnTo)
		if !configSlugRe.MatchString(a.Key) {
			return ErrInvalidField(path+".key", "acceptance key must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		if seenAcceptance[a.Key] {
			return ErrInvalidField(path+".key", "duplicate acceptance key")
		}
		seenAcceptance[a.Key] = true
		if a.Name == "" || len(a.Name) > 200 {
			return ErrInvalidField(path+".name", "acceptance name is required and must be at most 200 characters")
		}
		switch a.Kind {
		case AcceptanceKindStage, AcceptanceKindFinal, AcceptanceKindUserFinal:
		default:
			return ErrInvalidField(path+".kind", "kind must be stage_acceptance, final_acceptance or user_final")
		}
		if err := validateRoleList(path+".roles", a.Roles); err != nil {
			return err
		}
		a.Roles = dedupeStrings(a.Roles)
		if err := validateUUIDList(path+".assignees", a.Assignees); err != nil {
			return err
		}
		a.Assignees = dedupeStrings(a.Assignees)
		if len(a.Roles) == 0 && len(a.Assignees) == 0 && a.Kind == AcceptanceKindStage {
			return ErrInvalidField(path, "acceptance requires at least one role or assignee")
		}
		if a.Criteria == "" || len(a.Criteria) > 4000 {
			return ErrInvalidField(path+".criteria", "criteria is required and must be at most 4000 characters")
		}
		if a.ReturnTo == "" {
			a.ReturnTo = AcceptanceReturnResubmit
		}
		if a.ReturnTo != AcceptanceReturnResubmit && !gateStages[a.ReturnTo] {
			return ErrInvalidField(path+".return_to", "return_to must be resubmit or a configured gate stage")
		}
	}
	return nil
}

func validFieldType(typ string) bool {
	switch typ {
	case FieldTypeText, FieldTypeTextarea, FieldTypeNumber, FieldTypeDate,
		FieldTypeSelect, FieldTypeMultiselect, FieldTypeUser, FieldTypeBoolean:
		return true
	}
	return false
}

func normalizeOptions(path, typ string, options []string) ([]string, *Error) {
	needsOptions := typ == FieldTypeSelect || typ == FieldTypeMultiselect
	if !needsOptions {
		if len(options) > 0 {
			return nil, ErrInvalidField(path, "options are only allowed for select and multiselect fields")
		}
		return nil, nil
	}
	if len(options) == 0 {
		return nil, ErrInvalidField(path, "select and multiselect fields require non-empty options")
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(options))
	for i, raw := range options {
		opt := strings.TrimSpace(raw)
		if opt == "" || len(opt) > 200 {
			return nil, ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "option must be non-empty and at most 200 characters")
		}
		if seen[opt] {
			return nil, ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "duplicate option")
		}
		seen[opt] = true
		out = append(out, opt)
	}
	return out, nil
}

func validateConfigValue(path, typ string, options []string, value any) *Error {
	switch typ {
	case FieldTypeText, FieldTypeTextarea:
		s, ok := value.(string)
		if !ok {
			return ErrInvalidField(path, "value must be a string")
		}
		if typ == FieldTypeText && len(s) > 4000 {
			return ErrInvalidField(path, "text value must be at most 4000 characters")
		}
		if typ == FieldTypeTextarea && len(s) > 40000 {
			return ErrInvalidField(path, "textarea value must be at most 40000 characters")
		}
	case FieldTypeNumber:
		switch value.(type) {
		case float64, int, int64, json.Number:
		default:
			return ErrInvalidField(path, "value must be a number")
		}
	case FieldTypeDate:
		s, ok := value.(string)
		if !ok {
			return ErrInvalidField(path, "value must be a date string")
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return ErrInvalidField(path, "date value must use YYYY-MM-DD")
		}
	case FieldTypeUser:
		s, ok := value.(string)
		if !ok || !ValidUUID(s) || strings.ToLower(s) != s {
			return ErrInvalidField(path, "value must be a canonical UUID")
		}
	case FieldTypeBoolean:
		if _, ok := value.(bool); !ok {
			return ErrInvalidField(path, "value must be a boolean")
		}
	case FieldTypeSelect:
		s, ok := value.(string)
		if !ok {
			return ErrInvalidField(path, "value must be a string option")
		}
		if !containsString(options, s) {
			return ErrInvalidField(path, "value must be one of the configured options")
		}
	case FieldTypeMultiselect:
		values, err := stringSliceValue(path, value)
		if err != nil {
			return err
		}
		for _, s := range values {
			if !containsString(options, s) {
				return ErrInvalidField(path, "every value must be one of the configured options")
			}
		}
	default:
		return ErrInvalidField(path, "unknown field type")
	}
	return nil
}

func stringSliceValue(path string, value any) ([]string, *Error) {
	switch v := value.(type) {
	case []string:
		return v, nil
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "value must be a string")
			}
			out[i] = s
		}
		return out, nil
	default:
		return nil, ErrInvalidField(path, "value must be an array of strings")
	}
}

func validateFieldList(path string, fields []string, known map[string]string) *Error {
	for i, field := range fields {
		if _, ok := known[field]; !ok {
			return ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "field "+field+" is not a built-in or configured custom field")
		}
	}
	return nil
}

func validateRoleList(path string, roles []string) *Error {
	for i, raw := range roles {
		role := strings.TrimSpace(raw)
		if !configSlugRe.MatchString(role) {
			return ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "role must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		roles[i] = role
	}
	return nil
}

func validateUUIDList(path string, values []string) *Error {
	for i, raw := range values {
		if !ValidUUID(raw) || strings.ToLower(raw) != raw {
			return ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "value must be a canonical UUID")
		}
	}
	return nil
}

func dedupeStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func stringSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}
	return set
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

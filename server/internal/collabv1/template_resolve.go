package collabv1

import "sort"

// ShadowedTemplate describes an active template version in a wider scope that
// is overridden by a nearer scope's version for the same requirement type.
type ShadowedTemplate struct {
	Scope      Scope  `json:"scope"`
	TemplateID string `json:"template_id"`
	Version    int64  `json:"version"`
}

// EffectiveTemplate is one resolved effective template version for a type.
type EffectiveTemplate struct {
	Template    TemplateRecord
	Inherited   bool
	SourceScope Scope
	Shadowed    []ShadowedTemplate
}

// ScopeChain returns the inheritance chain for a requested scope from nearest
// to widest: project, workspace, tenant.
func ScopeChain(requested Scope) []Scope {
	switch requested.Kind {
	case ScopeKindProject:
		return []Scope{
			{Kind: ScopeKindProject, TenantID: requested.TenantID, WorkspaceID: requested.WorkspaceID, ProjectID: requested.ProjectID},
			{Kind: ScopeKindWorkspace, TenantID: requested.TenantID, WorkspaceID: requested.WorkspaceID},
			{Kind: ScopeKindTenant, TenantID: requested.TenantID},
		}
	case ScopeKindWorkspace:
		return []Scope{
			{Kind: ScopeKindWorkspace, TenantID: requested.TenantID, WorkspaceID: requested.WorkspaceID},
			{Kind: ScopeKindTenant, TenantID: requested.TenantID},
		}
	default:
		return []Scope{{Kind: ScopeKindTenant, TenantID: requested.TenantID}}
	}
}

func sameScope(a, b Scope) bool {
	return a.Kind == b.Kind && a.TenantID == b.TenantID && a.WorkspaceID == b.WorkspaceID && a.ProjectID == b.ProjectID
}

func scopeChainIndex(chain []Scope, target Scope) int {
	for i, s := range chain {
		if sameScope(s, target) {
			return i
		}
	}
	return -1
}

// ResolveEffectiveTemplates resolves the nearest active version per template
// type for the requested scope: project overrides workspace overrides tenant.
// Within one scope the highest active version wins. Draft and archived
// versions never participate. Results are ordered by type.
func ResolveEffectiveTemplates(requested Scope, records []TemplateRecord) []EffectiveTemplate {
	chain := ScopeChain(requested)
	byType := map[string][][]TemplateRecord{} // type -> chain index -> active rows
	for _, rec := range records {
		if rec.State != TemplateVersionActive {
			continue
		}
		idx := scopeChainIndex(chain, rec.Scope)
		if idx < 0 {
			continue
		}
		if byType[rec.Type] == nil {
			byType[rec.Type] = make([][]TemplateRecord, len(chain))
		}
		byType[rec.Type][idx] = append(byType[rec.Type][idx], rec)
	}
	types := make([]string, 0, len(byType))
	for typ := range byType {
		types = append(types, typ)
	}
	sort.Strings(types)

	out := make([]EffectiveTemplate, 0, len(types))
	for _, typ := range types {
		levels := byType[typ]
		winnerIdx := -1
		for i := range levels {
			if len(levels[i]) > 0 {
				winnerIdx = i
				break
			}
		}
		if winnerIdx < 0 {
			continue
		}
		winner := highestVersion(levels[winnerIdx])
		shadowed := make([]ShadowedTemplate, 0)
		for i := winnerIdx + 1; i < len(levels); i++ {
			if len(levels[i]) == 0 {
				continue
			}
			other := highestVersion(levels[i])
			shadowed = append(shadowed, ShadowedTemplate{
				Scope:      other.Scope,
				TemplateID: other.ID,
				Version:    other.Version,
			})
		}
		out = append(out, EffectiveTemplate{
			Template:    winner,
			Inherited:   !sameScope(winner.Scope, requested),
			SourceScope: winner.Scope,
			Shadowed:    shadowed,
		})
	}
	return out
}

func highestVersion(records []TemplateRecord) TemplateRecord {
	best := records[0]
	for _, rec := range records[1:] {
		if rec.Version > best.Version || (rec.Version == best.Version && rec.ID > best.ID) {
			best = rec
		}
	}
	return best
}

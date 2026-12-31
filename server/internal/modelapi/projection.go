package modelapi

// ProjectStepDefaults returns the effective default profile per supported step
// for one workspace. Explicit workspace choices always win over enterprise
// defaults, and an explicit choice is preserved verbatim even when it no
// longer resolves to an enabled profile: the options projection must surface
// that step as unavailable instead of silently falling back to the enterprise
// default. Unsupported step keys and empty values are ignored.
func ProjectStepDefaults(enterpriseDefaults, choices map[string]string) map[string]string {
	out := map[string]string{}
	for _, step := range SupportedSteps {
		if choice, ok := choices[step]; ok && choice != "" {
			out[step] = choice
			continue
		}
		if def, ok := enterpriseDefaults[step]; ok && def != "" {
			out[step] = def
		}
	}
	return out
}

// WorkspacePolicyRev derives the workspace-scoped split policy revision from
// the workspace choice revision. A workspace that still inherits enterprise
// defaults (no choice header yet, choice_rev 0) starts at revision 1; every
// accepted choice change advances choice_rev by one and therefore this policy
// revision by one in the same transaction. The value stays scoped to one
// workspace so changing workspace A never invalidates workspace B bindings.
func WorkspacePolicyRev(choiceRev int64) int64 {
	if choiceRev < 0 {
		choiceRev = 0
	}
	return choiceRev + 1
}

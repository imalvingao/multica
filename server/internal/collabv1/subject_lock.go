package collabv1

import (
	"strings"
	"sync"
)

// requirementSubjectLocks serializes in-memory requirement close/archive
// guards with in-memory gate create/vote/pause operations for the same
// requirement. PostgreSQL uses the requirement row lock instead.
var requirementSubjectLocks sync.Map

func lockRequirementSubject(tenantID, requirementID string) func() {
	key := strings.ToLower(strings.TrimSpace(tenantID)) + ":" + strings.ToLower(strings.TrimSpace(requirementID))
	value, _ := requirementSubjectLocks.LoadOrStore(key, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

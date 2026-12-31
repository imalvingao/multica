package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *PGStoryStore) withStoryTx(ctx context.Context, fn func(pgx.Tx) *Error) *Error {
	if s == nil || s.tx == nil {
		return ErrInternal()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil || tx == nil {
		return ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if aerr := fn(tx); aerr != nil {
		return aerr
	}
	if err := tx.Commit(ctx); err != nil {
		return ErrInternal()
	}
	return nil
}

// lockStoryForMutationTx locks the parent epic then the story row so all
// story mutations share the fixed lock order epic -> story -> links/evidence
// with epic archival, solution archive, and solution creation.
func lockStoryForMutationTx(ctx context.Context, tx pgx.Tx, tenantID, storyID string, expectedRev int64) (StoryRecord, *Error) {
	if !ValidUUID(tenantID) || !ValidUUID(storyID) {
		return StoryRecord{}, ErrNotFound()
	}
	var epicID string
	if err := tx.QueryRow(ctx, `SELECT epic_id::text FROM collab.story WHERE id = $1::uuid AND tenant_id = $2::uuid`, storyID, tenantID).Scan(&epicID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StoryRecord{}, ErrNotFound()
		}
		return StoryRecord{}, ErrInternal()
	}
	var epicArchived pgtype.Timestamptz
	if err := tx.QueryRow(ctx, `SELECT archived_at FROM collab.epic WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, epicID, tenantID).Scan(&epicArchived); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StoryRecord{}, withEpicNotFoundField(ErrNotFound())
		}
		return StoryRecord{}, ErrInternal()
	}
	if epicArchived.Valid {
		return StoryRecord{}, epicArchivedError()
	}
	rec, err := scanStory(tx.QueryRow(ctx, `SELECT `+storyColumns+` FROM collab.story WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, storyID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StoryRecord{}, ErrNotFound()
		}
		return StoryRecord{}, mapEpicSolutionPGError(err, nil)
	}
	if rec.Archived() {
		return StoryRecord{}, storyArchivedError()
	}
	if rec.Rev != expectedRev {
		return StoryRecord{}, ErrRevConflict("")
	}
	return rec, nil
}

// validateStorySolutionRefsTx rechecks every solution reference after the
// parent epic lock is held, serializing with solution archival.
func validateStorySolutionRefsTx(ctx context.Context, tx pgx.Tx, tenantID, epicID string, refs []string) *Error {
	for _, ref := range refs {
		if !ValidUUID(ref) {
			return ErrNotFoundWithField("solution_refs", "solution reference not found")
		}
		var refTenant, refEpic string
		var archivedAt pgtype.Timestamptz
		err := tx.QueryRow(ctx, `SELECT tenant_id::text, epic_id::text, archived_at FROM collab.solution
			WHERE id = $1::uuid FOR SHARE`, ref).Scan(&refTenant, &refEpic, &archivedAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFoundWithField("solution_refs", "solution reference not found")
			}
			return ErrInternal()
		}
		if refTenant != tenantID {
			return ErrNotFoundWithField("solution_refs", "solution reference not found")
		}
		if archivedAt.Valid {
			return ErrInvalidEdge("solution reference is archived")
		}
		if refEpic != epicID {
			return ErrInvalidEdge("solution reference must belong to the story epic")
		}
	}
	return nil
}

// validateStoryPlanningTargetTx rechecks an iteration or release target after
// the story/epic locks are held, serializing with planning archival.
func validateStoryPlanningTargetTx(ctx context.Context, tx pgx.Tx, field string, storyScope Scope, targetID string) *Error {
	table := "collab.iteration"
	if field == "release" {
		table = "collab.release"
	}
	var tenantID, scopeKind, workspaceID, projectID string
	var archived bool
	err := tx.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''),
		COALESCE(project_id::text, ''), archived_at IS NOT NULL FROM `+table+` WHERE id = $1::uuid FOR SHARE`, targetID).
		Scan(&tenantID, &scopeKind, &workspaceID, &projectID, &archived)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFoundWithField(field, field+" not found")
		}
		return ErrInternal()
	}
	if tenantID != storyScope.TenantID {
		return ErrNotFoundWithField(field, field+" not found")
	}
	targetScope := Scope{Kind: ScopeKind(scopeKind), TenantID: tenantID, WorkspaceID: workspaceID, ProjectID: projectID}
	if targetScope.Validate() != nil {
		return ErrNotFoundWithField(field, field+" not found")
	}
	if !ScopeCovers(targetScope, storyScope) {
		scoped := ErrScopeMismatch(field + " is outside the story scope")
		scoped.Field = field
		return scoped
	}
	if archived {
		return ErrInvalidEdge(field + " is archived")
	}
	return nil
}

func (s *PGStoryStore) validateStoryIssueTx(ctx context.Context, tx pgx.Tx, storyScope Scope, issueID, field string) *Error {
	if s.upstream == nil {
		return nil
	}
	issue, err := s.upstream.lookupIssueWith(ctx, tx, storyScope.TenantID, issueID, true)
	if err != nil {
		if err.Code == CodeNotFound {
			return ErrNotFoundWithField(field, field+" not found")
		}
		return err
	}
	if issue.TenantID != storyScope.TenantID || !ScopeCovers(storyScope, issue.Scope()) {
		scoped := ErrScopeMismatch(field + " is outside the story scope")
		scoped.Field = field
		return scoped
	}
	return nil
}

func (s *PGStoryStore) validateStoryEvidenceTargetsTx(ctx context.Context, tx pgx.Tx, storyScope Scope, in StoryEvidenceInput) *Error {
	if in.IssueID != "" {
		if err := s.validateStoryIssueTx(ctx, tx, storyScope, in.IssueID, "evidence.issue"); err != nil {
			return err
		}
	}
	if in.RunID != "" && s.upstream != nil {
		run, err := s.upstream.lookupRunWith(ctx, tx, storyScope.TenantID, in.RunID)
		if err != nil {
			if err.Code == CodeNotFound {
				return ErrNotFoundWithField("evidence.run", "evidence.run not found")
			}
			return err
		}
		if err := s.validateStoryIssueTx(ctx, tx, storyScope, run.IssueID, "evidence.run"); err != nil {
			return err
		}
	}
	if in.PRID != "" && s.upstream != nil {
		pr, err := s.upstream.lookupPullRequestWith(ctx, tx, storyScope.TenantID, in.PRID)
		if err != nil {
			if err.Code == CodeNotFound {
				return ErrNotFoundWithField("evidence.pr", "evidence.pr not found")
			}
			return err
		}
		if err := s.validateStoryIssueTx(ctx, tx, storyScope, pr.IssueID, "evidence.pr"); err != nil {
			return err
		}
	}
	return nil
}

func (s *PGStoryStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec StoryRecord, actor string, now time.Time) (StoryRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return StoryRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.Followers == nil {
		rec.Followers = []string{}
	}
	if rec.SolutionRefs == nil {
		rec.SolutionRefs = []string{}
	}
	if rec.Criteria == nil {
		rec.Criteria = []string{}
	}
	if rec.Custom == nil {
		rec.Custom = map[string]any{}
	}
	if rec.StateLinkage == nil {
		rec.StateLinkage = map[string]string{}
	}
	followers, _ := json.Marshal(rec.Followers)
	refs, _ := json.Marshal(rec.SolutionRefs)
	criteria, _ := json.Marshal(rec.Criteria)
	custom, _ := json.Marshal(rec.Custom)
	linkage, _ := json.Marshal(rec.StateLinkage)
	var out StoryRecord
	aerr := s.withStoryTx(ctx, func(tx pgx.Tx) *Error {
		current, lockErr := lockStoryForMutationTx(ctx, tx, tenantID, id, expectedRev)
		if lockErr != nil {
			return lockErr
		}
		if refErr := validateStorySolutionRefsTx(ctx, tx, tenantID, current.EpicID, rec.SolutionRefs); refErr != nil {
			return refErr
		}
		iterIDs, relIDs, targetsErr := storyLinkedTargetIDsTx(ctx, tx, tenantID, id)
		if targetsErr != nil {
			return targetsErr
		}
		if aerr := lockStoryTargetProjectionsTx(ctx, tx, tenantID, iterIDs, relIDs); aerr != nil {
			return aerr
		}
		updated, scanErr := scanStory(tx.QueryRow(ctx, `UPDATE collab.story SET
			type = $3::text, title = $4::text, description = $5::text, state = $6::text,
			owner_type = NULLIF($7::text, ''), owner_id = $8::uuid,
			followers_json = $9::jsonb, solution_refs_json = $10::jsonb,
			criteria_json = $11::jsonb, custom_json = $12::jsonb, state_linkage_json = $13::jsonb,
			progress = $14, rev = rev + 1, updated_by = $15::uuid, updated_at = $16::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid
			RETURNING `+storyColumns,
			id, tenantID, rec.Type, rec.Title, rec.Description, rec.State,
			rec.OwnerType, nullableScopeUUID(rec.OwnerID), followers, refs, criteria, custom, linkage,
			rec.Progress, nullableScopeUUID(actor), now.UTC()))
		if scanErr != nil {
			return mapEpicSolutionPGError(scanErr, nil)
		}
		if current.State != updated.State {
			if epicState := storyLinkedEpicState(updated); epicState != "" {
				if _, err := tx.Exec(ctx, `UPDATE collab.epic SET state = $3::text, rev = rev + 1,
					updated_by = $4::uuid, updated_at = $5::timestamptz
					WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND state <> $3::text`,
					updated.EpicID, tenantID, epicState, actor, now.UTC()); err != nil {
					return ErrInternal()
				}
			}
		}
		if aerr := refreshStoryLocalTargets(ctx, tx, tenantID, iterIDs, relIDs); aerr != nil {
			return aerr
		}
		out = updated
		return nil
	})
	if aerr != nil {
		return StoryRecord{}, aerr
	}
	return out, nil
}

func (s *PGStoryStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (StoryRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return StoryRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out StoryRecord
	aerr := s.withStoryTx(ctx, func(tx pgx.Tx) *Error {
		if _, lockErr := lockStoryForMutationTx(ctx, tx, tenantID, id, expectedRev); lockErr != nil {
			return lockErr
		}
		iterIDs, relIDs, targetsErr := storyLinkedTargetIDsTx(ctx, tx, tenantID, id)
		if targetsErr != nil {
			return targetsErr
		}
		if aerr := lockStoryTargetProjectionsTx(ctx, tx, tenantID, iterIDs, relIDs); aerr != nil {
			return aerr
		}
		updated, scanErr := scanStory(tx.QueryRow(ctx, `UPDATE collab.story SET
			archived_at = $3::timestamptz, archived_by = $4::uuid,
			rev = rev + 1, updated_by = $4::uuid, updated_at = $3::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid
			RETURNING `+storyColumns, id, tenantID, now.UTC(), nullableScopeUUID(actor)))
		if scanErr != nil {
			return mapEpicSolutionPGError(scanErr, nil)
		}
		if aerr := refreshStoryLocalTargets(ctx, tx, tenantID, iterIDs, relIDs); aerr != nil {
			return aerr
		}
		out = updated
		return nil
	})
	if aerr != nil {
		return StoryRecord{}, aerr
	}
	return out, nil
}

func insertWorkLinkTx(ctx context.Context, tx pgx.Tx, story StoryRecord, issueID, iterationID, releaseID string, primary bool, actor string, now time.Time) *Error {
	id := uuid.NewString()
	_, err := tx.Exec(ctx, `INSERT INTO collab.work_link (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		story_id, issue_id, iteration_id, release_id, is_primary
	) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::uuid, $11::uuid, $12::uuid, $13)`,
		id, story.Scope.TenantID, string(story.Scope.Kind), nullableScopeUUID(story.Scope.WorkspaceID), nullableScopeUUID(story.Scope.ProjectID), story.Scope.ScopeKey(),
		nullableScopeUUID(actor), now.UTC(), story.ID, nullableScopeUUID(issueID), nullableScopeUUID(iterationID), nullableScopeUUID(releaseID), primary)
	if err != nil {
		return mapEpicSolutionPGError(err, map[string]*Error{
			"work_link_story_issue_unique": ErrInvalidEdge("issue is already linked to the story"),
		})
	}
	return nil
}

func upsertIssueLinkTx(ctx context.Context, tx pgx.Tx, story StoryRecord, issueID string, primary bool, actor string, now time.Time) *Error {
	if issueID == "" {
		return nil
	}
	if primary {
		if _, err := tx.Exec(ctx, `UPDATE collab.work_link SET is_primary = FALSE, rev = rev + 1,
			updated_by = $4::uuid, updated_at = $5::timestamptz
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id IS NOT NULL AND is_primary AND issue_id <> $3::uuid`,
			story.Scope.TenantID, story.ID, issueID, nullableScopeUUID(actor), now.UTC()); err != nil {
			return ErrInternal()
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE collab.work_link SET is_primary = $4,
		rev = rev + 1, updated_by = $5::uuid, updated_at = $6::timestamptz
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid`,
		story.Scope.TenantID, story.ID, issueID, primary, nullableScopeUUID(actor), now.UTC())
	if err != nil {
		return mapEpicSolutionPGError(err, nil)
	}
	if tag.RowsAffected() == 0 {
		return insertWorkLinkTx(ctx, tx, story, issueID, "", "", primary, actor, now)
	}
	return nil
}

func upsertPlanningLinkTx(ctx context.Context, tx pgx.Tx, story StoryRecord, column, targetID, actor string, now time.Time) *Error {
	if column != "iteration_id" && column != "release_id" {
		return ErrInternal()
	}
	if targetID == "" {
		if _, err := tx.Exec(ctx, `DELETE FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND `+column+` IS NOT NULL`,
			story.Scope.TenantID, story.ID); err != nil {
			return ErrInternal()
		}
		return nil
	}
	var existingID, existingTarget string
	err := tx.QueryRow(ctx, `SELECT id::text, `+column+`::text FROM collab.work_link
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND `+column+` IS NOT NULL LIMIT 1 FOR UPDATE`,
		story.Scope.TenantID, story.ID).Scan(&existingID, &existingTarget)
	if err == nil {
		if existingTarget == targetID {
			if _, err := tx.Exec(ctx, `UPDATE collab.work_link SET rev = rev + 1, updated_by = $3::uuid, updated_at = $4::timestamptz WHERE id = $1::uuid AND tenant_id = $2::uuid`,
				existingID, story.Scope.TenantID, nullableScopeUUID(actor), now.UTC()); err != nil {
				return ErrInternal()
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM collab.work_link WHERE id = $1::uuid AND tenant_id = $2::uuid`, existingID, story.Scope.TenantID); err != nil {
			return ErrInternal()
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return ErrInternal()
	}
	if column == "iteration_id" {
		return insertWorkLinkTx(ctx, tx, story, "", targetID, "", false, actor, now)
	}
	return insertWorkLinkTx(ctx, tx, story, "", "", targetID, false, actor, now)
}

func upsertEvidenceTx(ctx context.Context, tx pgx.Tx, story StoryRecord, in StoryEvidenceInput, actor string, now time.Time) *Error {
	linkID := ""
	if in.IssueID != "" {
		_ = tx.QueryRow(ctx, `SELECT id::text FROM collab.work_link
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid
			ORDER BY created_at ASC, id::text ASC LIMIT 1`,
			story.Scope.TenantID, story.ID, in.IssueID).Scan(&linkID)
	}
	dedupe := evidenceDedupeKey(in)
	_, err := tx.Exec(ctx, `INSERT INTO collab.evidence (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		story_id, link_id, issue_id, run_id, pr_id, test_ref, delivery_note, dedupe_key
	) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::uuid, $11::uuid, $12::uuid, $13::uuid, $14::text, $15::text, $16::text)
	ON CONFLICT (tenant_id, story_id, dedupe_key) DO UPDATE SET
		link_id = EXCLUDED.link_id, issue_id = EXCLUDED.issue_id, run_id = EXCLUDED.run_id,
		pr_id = EXCLUDED.pr_id, test_ref = EXCLUDED.test_ref, delivery_note = EXCLUDED.delivery_note,
		rev = collab.evidence.rev + 1, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		uuid.NewString(), story.Scope.TenantID, string(story.Scope.Kind), nullableScopeUUID(story.Scope.WorkspaceID), nullableScopeUUID(story.Scope.ProjectID), story.Scope.ScopeKey(),
		nullableScopeUUID(actor), now.UTC(), story.ID, nullableScopeUUID(linkID), nullableScopeUUID(in.IssueID),
		nullableScopeUUID(in.RunID), nullableScopeUUID(in.PRID), in.TestRef, in.DeliveryNote, dedupe)
	if err != nil {
		return mapEpicSolutionPGError(err, nil)
	}
	return nil
}

// LockStoryPrimaryEdge locks the story and its work_link rows in the same
// transaction and returns the current primary issue id. The lock serializes
// legacy generate_issue with story link and split confirmation mutations so a
// second primary issue is never created or overwritten.
func (s *PGStoryStore) LockStoryPrimaryEdge(ctx context.Context, tenantID, storyID string, expectedRev int64) (string, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return "", ErrInternal()
	}
	primary := ""
	count := 0
	aerr := s.withStoryTx(ctx, func(tx pgx.Tx) *Error {
		if _, err := lockStoryForMutationTx(ctx, tx, tenantID, storyID, expectedRev); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT issue_id::text, is_primary FROM collab.work_link
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id IS NOT NULL
			ORDER BY id ASC FOR UPDATE`, tenantID, storyID)
		if err != nil {
			return ErrInternal()
		}
		defer rows.Close()
		for rows.Next() {
			var issueID string
			var isPrimary bool
			if scanErr := rows.Scan(&issueID, &isPrimary); scanErr != nil {
				return ErrInternal()
			}
			if !isPrimary {
				continue
			}
			count++
			if primary == "" || issueID < primary {
				primary = issueID
			}
		}
		if rerr := rows.Err(); rerr != nil {
			return ErrInternal()
		}
		if count > 1 {
			return ErrInvalidEdge("story has more than one primary issue")
		}
		return nil
	})
	if aerr != nil {
		return "", aerr
	}
	return primary, nil
}

func (s *PGStoryStore) ApplyLinks(ctx context.Context, tenantID, storyID string, expectedRev int64, mutation StoryLinkMutation, actor string, now time.Time) (StoryRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return StoryRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out StoryRecord
	aerr := s.withStoryTx(ctx, func(tx pgx.Tx) *Error {
		current, lockErr := lockStoryForMutationTx(ctx, tx, tenantID, storyID, expectedRev)
		if lockErr != nil {
			return lockErr
		}
		oldIters, oldRels, targetsErr := storyLinkedTargetIDsTx(ctx, tx, tenantID, storyID)
		if targetsErr != nil {
			return targetsErr
		}
		iterCandidates := map[string]struct{}{}
		relCandidates := map[string]struct{}{}
		for _, v := range oldIters {
			iterCandidates[v] = struct{}{}
		}
		for _, v := range oldRels {
			relCandidates[v] = struct{}{}
		}
		if mutation.SetIteration && mutation.IterationID != "" {
			iterCandidates[mutation.IterationID] = struct{}{}
		}
		if mutation.SetRelease && mutation.ReleaseID != "" {
			relCandidates[mutation.ReleaseID] = struct{}{}
		}
		if aerr := lockStoryTargetProjectionsTx(ctx, tx, tenantID, sortedStringKeys(iterCandidates), sortedStringKeys(relCandidates)); aerr != nil {
			return aerr
		}
		if mutation.SetIssue && mutation.IssueID != "" {
			if err := s.validateStoryIssueTx(ctx, tx, current.Scope, mutation.IssueID, "issue"); err != nil {
				return err
			}
		}
		if mutation.SetIteration && mutation.IterationID != "" {
			if err := validateStoryPlanningTargetTx(ctx, tx, "iteration", current.Scope, mutation.IterationID); err != nil {
				return err
			}
		}
		if mutation.SetRelease && mutation.ReleaseID != "" {
			if err := validateStoryPlanningTargetTx(ctx, tx, "release", current.Scope, mutation.ReleaseID); err != nil {
				return err
			}
		}
		if mutation.Evidence != nil {
			if err := s.validateStoryEvidenceTargetsTx(ctx, tx, current.Scope, *mutation.Evidence); err != nil {
				return err
			}
		}
		if mutation.SetIssue {
			if mutation.IssueID == "" {
				if _, err := tx.Exec(ctx, `DELETE FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id IS NOT NULL`, tenantID, storyID); err != nil {
					return ErrInternal()
				}
			} else if err := upsertIssueLinkTx(ctx, tx, current, mutation.IssueID, mutation.Primary, actor, now); err != nil {
				return err
			}
		}
		if mutation.SetIteration {
			if err := upsertPlanningLinkTx(ctx, tx, current, "iteration_id", mutation.IterationID, actor, now); err != nil {
				return err
			}
		}
		if mutation.SetRelease {
			if err := upsertPlanningLinkTx(ctx, tx, current, "release_id", mutation.ReleaseID, actor, now); err != nil {
				return err
			}
		}
		if mutation.Evidence != nil {
			if err := upsertEvidenceTx(ctx, tx, current, *mutation.Evidence, actor, now); err != nil {
				return err
			}
		}
		updated, scanErr := scanStory(tx.QueryRow(ctx, `UPDATE collab.story SET rev = rev + 1, updated_by = $3::uuid, updated_at = $4::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid RETURNING `+storyColumns, storyID, tenantID, nullableScopeUUID(actor), now.UTC()))
		if scanErr != nil {
			return mapEpicSolutionPGError(scanErr, nil)
		}
		newIters, newRels, targetsErr := storyLinkedTargetIDsTx(ctx, tx, tenantID, storyID)
		if targetsErr != nil {
			return targetsErr
		}
		iterSet := map[string]struct{}{}
		relSet := map[string]struct{}{}
		for _, v := range append(oldIters, newIters...) {
			iterSet[v] = struct{}{}
		}
		for _, v := range append(oldRels, newRels...) {
			relSet[v] = struct{}{}
		}
		if aerr := refreshStoryLocalTargets(ctx, tx, tenantID, sortedStringKeys(iterSet), sortedStringKeys(relSet)); aerr != nil {
			return aerr
		}
		out = updated
		return nil
	})
	if aerr != nil {
		return StoryRecord{}, aerr
	}
	return out, nil
}

func (s *PGStoryStore) ApplyDispatch(ctx context.Context, tenantID, storyID string, expectedRev int64, mutation StoryDispatchMutation, actor string, now time.Time) (StoryRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return StoryRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	dispatchedAt := mutation.DispatchedAt
	if dispatchedAt.IsZero() {
		dispatchedAt = now.UTC()
	}
	dispatchedBy := mutation.DispatchedBy
	if dispatchedBy == "" {
		dispatchedBy = actor
	}
	var out StoryRecord
	aerr := s.withStoryTx(ctx, func(tx pgx.Tx) *Error {
		current, lockErr := lockStoryForMutationTx(ctx, tx, tenantID, storyID, expectedRev)
		if lockErr != nil {
			return lockErr
		}
		if mutation.PrimaryIssueID != "" {
			if err := s.validateStoryIssueTx(ctx, tx, current.Scope, mutation.PrimaryIssueID, "issue"); err != nil {
				return err
			}
		}
		for _, subID := range mutation.SubIssueIDs {
			if subID == mutation.PrimaryIssueID {
				continue
			}
			if err := s.validateStoryIssueTx(ctx, tx, current.Scope, subID, "sub_issues"); err != nil {
				return err
			}
		}
		for _, subID := range mutation.SubIssueIDs {
			if subID == mutation.PrimaryIssueID {
				continue
			}
			if err := upsertIssueLinkTx(ctx, tx, current, subID, false, actor, now); err != nil {
				return err
			}
		}
		if mutation.PrimaryIssueID != "" {
			if err := upsertIssueLinkTx(ctx, tx, current, mutation.PrimaryIssueID, true, actor, now); err != nil {
				return err
			}
		}
		updated, scanErr := scanStory(tx.QueryRow(ctx, `UPDATE collab.story SET
			dispatch_assignee_type = NULLIF($3::text, ''), dispatch_assignee_id = $4::uuid,
			dispatch_stage = $5::text, dispatched_by = $6::uuid, dispatched_at = $7::timestamptz,
			rev = rev + 1, updated_by = $6::uuid, updated_at = $8::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid RETURNING `+storyColumns,
			storyID, tenantID, mutation.AssigneeType, nullableScopeUUID(mutation.AssigneeID),
			mutation.Stage, nullableScopeUUID(dispatchedBy), dispatchedAt.UTC(), now.UTC()))
		if scanErr != nil {
			return mapEpicSolutionPGError(scanErr, nil)
		}
		out = updated
		return nil
	})
	if aerr != nil {
		return StoryRecord{}, aerr
	}
	return out, nil
}

const workLinkColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	story_id::text, COALESCE(issue_id::text, ''), COALESCE(iteration_id::text, ''), COALESCE(release_id::text, ''), is_primary,
	rev, created_by::text, updated_by::text, created_at, updated_at`

func scanWorkLink(row interface{ Scan(dest ...any) error }) (WorkLinkRecord, error) {
	var rec WorkLinkRecord
	var scopeKey string
	err := row.Scan(&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.StoryID, &rec.IssueID, &rec.IterationID, &rec.ReleaseID, &rec.Primary,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		return WorkLinkRecord{}, err
	}
	return rec, nil
}

// ListIssueLinks returns every work_link row that targets one issue, used by
// the split trace reverse lookup without copying the relation.
func (s *PGStoryStore) ListIssueLinks(ctx context.Context, tenantID, issueID string) ([]WorkLinkRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(issueID) {
		return []WorkLinkRecord{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+workLinkColumns+` FROM collab.work_link
		WHERE tenant_id = $1::uuid AND issue_id = $2::uuid ORDER BY created_at ASC, id::text ASC`, tenantID, issueID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []WorkLinkRecord{}
	for rows.Next() {
		rec, scanErr := scanWorkLink(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGStoryStore) ListLinks(ctx context.Context, tenantID, storyID string) ([]WorkLinkRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(storyID) {
		return []WorkLinkRecord{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+workLinkColumns+` FROM collab.work_link
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid ORDER BY created_at ASC, id::text ASC`, tenantID, storyID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []WorkLinkRecord{}
	for rows.Next() {
		rec, scanErr := scanWorkLink(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

const evidenceColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	story_id::text, COALESCE(link_id::text, ''), COALESCE(issue_id::text, ''), COALESCE(run_id::text, ''), COALESCE(pr_id::text, ''),
	test_ref, delivery_note, dedupe_key, rev, created_by::text, updated_by::text, created_at, updated_at`

func scanEvidence(row interface{ Scan(dest ...any) error }) (EvidenceRecord, error) {
	var rec EvidenceRecord
	var scopeKey string
	err := row.Scan(&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.StoryID, &rec.LinkID, &rec.IssueID, &rec.RunID, &rec.PRID,
		&rec.TestRef, &rec.DeliveryNote, &rec.DedupeKey, &rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		return EvidenceRecord{}, err
	}
	return rec, nil
}

func (s *PGStoryStore) ListEvidence(ctx context.Context, tenantID, storyID string) ([]EvidenceRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(storyID) {
		return []EvidenceRecord{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+evidenceColumns+` FROM collab.evidence
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid ORDER BY created_at ASC, id::text ASC`, tenantID, storyID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []EvidenceRecord{}
	for rows.Next() {
		rec, scanErr := scanEvidence(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

// compile-time check that helper strings stay referenced.
var _ = strings.TrimSpace

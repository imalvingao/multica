package collabimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

// authorizationDiff computes the expected grant set from the authorized source
// sample and manifest role map and compares it with the rows actually present
// for imported organizations. Any actual grant outside the expected set is an
// unauthorized privilege grant (无越权).
func authorizationDiff(ctx context.Context, q Querier, e *engine) (AuthDiff, error) {
	diff := AuthDiff{
		Missing: []string{}, Extra: []string{}, Notes: []string{},
	}
	expected := map[string]bool{}
	// Members: only mapped members with a mapped role and resolved user yield
	// an expected organization role grant.
	for _, item := range e.idx.members {
		key := importOldKey(KindMember, item.Member.OldID)
		if _, ok := e.mapped[key]; !ok {
			continue
		}
		orgID, ok := e.mappedID(KindTeam, item.Team.OldID)
		if !ok {
			continue
		}
		role, ok := e.mapRole(item.Member.LegacyRole)
		if !ok {
			continue
		}
		userID, reason, _ := e.resolveUser(item.Member.UserRef)
		if reason != "" {
			continue
		}
		scope := e.orgScope[item.Team.OldID]
		if scope.Kind == "" {
			scope = e.tenantScope()
		}
		expected["member:"+orgID+":"+scope.ScopeKey()+":"+role+":"+userID] = true
	}
	for _, item := range e.idx.bindings {
		key := importOldKey(KindBinding, item.Binding.OldID)
		if _, ok := e.mapped[key]; !ok {
			continue
		}
		orgID, ok := e.mappedID(KindTeam, item.Team.OldID)
		if !ok {
			continue
		}
		role, ok := e.mapRole(item.Binding.LegacyRole)
		if !ok {
			continue
		}
		scope, reason, _ := e.resolveScope(item.Binding.ScopeRef)
		if item.Binding.ScopeRef == nil && reason == "" {
			// resolveScope(nil) returns tenant scope; bindings default to the
			// team's scope, same as stageBindings.
			scope = e.orgScope[item.Team.OldID]
			if scope.Kind == "" {
				scope = e.tenantScope()
			}
		}
		if reason != "" {
			continue
		}
		expected["binding:"+orgID+":"+scope.ScopeKey()+":"+role] = true
	}
	diff.ExpectedGrants = len(expected)
	if !e.apply {
		diff.ActualGrants = len(expected)
		diff.Passed = true
		diff.Notes = append(diff.Notes, "dry-run: expected grants computed without database writes")
		return diff, nil
	}
	actual := map[string]bool{}
	orgIDs := make([]string, 0)
	for _, row := range e.mapped {
		if row.Kind == KindTeam {
			orgIDs = append(orgIDs, row.NewID)
		}
	}
	if len(orgIDs) > 0 {
		rows, err := q.Query(ctx, `
			SELECT org_id::text, scope_key::text, role, user_id::text
			  FROM collab.org_member
			 WHERE tenant_id = $1::uuid AND org_id::text = ANY($2::text[])
		`, e.target.tenantID, orgIDs)
		if err != nil {
			return diff, fmt.Errorf("load actual org members: %w", err)
		}
		for rows.Next() {
			var orgID, scopeKey, role, userID string
			if err := rows.Scan(&orgID, &scopeKey, &role, &userID); err != nil {
				rows.Close()
				return diff, err
			}
			actual["member:"+orgID+":"+scopeKey+":"+role+":"+userID] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return diff, err
		}
		rows, err = q.Query(ctx, `
			SELECT org_id::text, scope_key::text, role
			  FROM collab.binding
			 WHERE tenant_id = $1::uuid AND org_id::text = ANY($2::text[])
		`, e.target.tenantID, orgIDs)
		if err != nil {
			return diff, fmt.Errorf("load actual bindings: %w", err)
		}
		for rows.Next() {
			var orgID, scopeKey, role string
			if err := rows.Scan(&orgID, &scopeKey, &role); err != nil {
				rows.Close()
				return diff, err
			}
			actual["binding:"+orgID+":"+scopeKey+":"+role] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return diff, err
		}
	}
	for key := range expected {
		if !actual[key] {
			diff.Missing = append(diff.Missing, key)
		}
	}
	for key := range actual {
		if !expected[key] {
			diff.Extra = append(diff.Extra, key)
		}
	}
	sort.Strings(diff.Missing)
	sort.Strings(diff.Extra)
	diff.ActualGrants = len(actual)
	diff.Diff = len(diff.Missing) + len(diff.Extra)
	diff.Passed = diff.Diff == 0
	return diff, nil
}

// orphanReport verifies every mapping target exists and every imported child
// points at an imported parent.
func orphanReport(ctx context.Context, q Querier, e *engine) (OrphanReport, error) {
	rep := OrphanReport{Count: 0, Items: []OrphanItem{}}
	add := func(kind, oldID, newID, reason string) {
		rep.Items = append(rep.Items, OrphanItem{Kind: kind, OldID: oldID, NewID: newID, Reason: reason})
		rep.Count++
	}
	rep.Items = append(rep.Items, e.orphans...)
	rep.Count = len(rep.Items)
	if !e.apply {
		return rep, nil
	}
	// Every import_map row for this tenant/source must map back to an existing
	// entity and to a source object that still exists in the authorized sample.
	rows, err := q.Query(ctx, `
		SELECT old_id, new_id::text, batch
		  FROM collab.import_map
		 WHERE tenant_id = $1::uuid AND source = $2
		 ORDER BY old_id
	`, e.target.tenantID, e.in.Manifest.Source)
	if err != nil {
		return rep, fmt.Errorf("load import_map for orphan check: %w", err)
	}
	type mapRow struct{ oldKey, newID, batch string }
	var mapRows []mapRow
	for rows.Next() {
		var row mapRow
		if err := rows.Scan(&row.oldKey, &row.newID, &row.batch); err != nil {
			rows.Close()
			return rep, err
		}
		mapRows = append(mapRows, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}
	for _, row := range mapRows {
		kind, oldID, ok := splitOldKey(row.oldKey)
		if !ok || !e.idx.byKey[row.oldKey] {
			add(kind, oldID, row.newID, "import_map has no matching source object")
			continue
		}
		exists, err := e.entityExists(kind, row.newID)
		if err != nil {
			return rep, err
		}
		if !exists {
			add(kind, oldID, row.newID, "import_map target entity is missing")
		}
	}
	// Parent references of imported children must resolve to imported parents.
	reqIDs := e.mappedIDs(KindRequirement)
	orgIDs := e.mappedIDs(KindTeam)
	noteIDs := e.mappedIDs(KindNote)
	if len(reqIDs) > 0 {
		for _, child := range []struct {
			kind  string
			table string
		}{
			{KindNote, "note"}, {KindReview, "review"}, {KindBaseline, "baseline"},
			{KindChange, "change_req"}, {KindFile, "attachment"},
		} {
			rows, err := q.Query(ctx, fmt.Sprintf(`
				SELECT id::text, requirement_id::text
				  FROM collab.%s
				 WHERE tenant_id = $1::uuid AND id::text = ANY($2::text[])
			`, child.table), e.target.tenantID, e.mappedIDs(child.kind))
			if err != nil {
				return rep, fmt.Errorf("orphan check %s: %w", child.kind, err)
			}
			for rows.Next() {
				var id, reqID string
				if err := rows.Scan(&id, &reqID); err != nil {
					rows.Close()
					return rep, err
				}
				if !containsString(reqIDs, reqID) {
					add(child.kind, "", id, "parent requirement is not imported")
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return rep, err
			}
		}
	}
	if len(orgIDs) > 0 {
		for _, child := range []struct {
			kind  string
			table string
		}{{KindMember, "org_member"}, {KindBinding, "binding"}} {
			rows, err := q.Query(ctx, fmt.Sprintf(`
				SELECT id::text, org_id::text FROM collab.%s
				 WHERE tenant_id = $1::uuid AND id::text = ANY($2::text[])
			`, child.table), e.target.tenantID, e.mappedIDs(child.kind))
			if err != nil {
				return rep, fmt.Errorf("orphan check %s: %w", child.kind, err)
			}
			for rows.Next() {
				var id, orgID string
				if err := rows.Scan(&id, &orgID); err != nil {
					rows.Close()
					return rep, err
				}
				if !containsString(orgIDs, orgID) {
					add(child.kind, "", id, "parent organization is not imported")
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return rep, err
			}
		}
	}
	if len(e.mappedIDs(KindEdge)) > 0 {
		rows, err := q.Query(ctx, `
			SELECT id::text, src_id::text, dst_id::text FROM collab.relation
			 WHERE tenant_id = $1::uuid AND id::text = ANY($2::text[])
		`, e.target.tenantID, e.mappedIDs(KindEdge))
		if err != nil {
			return rep, fmt.Errorf("orphan check edge: %w", err)
		}
		for rows.Next() {
			var id, srcID, dstID string
			if err := rows.Scan(&id, &srcID, &dstID); err != nil {
				rows.Close()
				return rep, err
			}
			if !containsString(reqIDs, srcID) || !containsString(reqIDs, dstID) {
				add(KindEdge, "", id, "edge endpoint is not an imported requirement")
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return rep, err
		}
	}
	if len(e.mappedIDs(KindFile)) > 0 {
		rows, err := q.Query(ctx, `
			SELECT id::text, COALESCE(note_id::text, '') FROM collab.attachment
			 WHERE tenant_id = $1::uuid AND id::text = ANY($2::text[])
		`, e.target.tenantID, e.mappedIDs(KindFile))
		if err != nil {
			return rep, fmt.Errorf("orphan check attachment note: %w", err)
		}
		for rows.Next() {
			var id, noteID string
			if err := rows.Scan(&id, &noteID); err != nil {
				rows.Close()
				return rep, err
			}
			if noteID != "" && !containsString(noteIDs, noteID) {
				add(KindFile, "", id, "attachment note is not imported")
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return rep, err
		}
	}
	sort.SliceStable(rep.Items, func(i, j int) bool {
		if rep.Items[i].Kind != rep.Items[j].Kind {
			return rep.Items[i].Kind < rep.Items[j].Kind
		}
		if rep.Items[i].OldID != rep.Items[j].OldID {
			return rep.Items[i].OldID < rep.Items[j].OldID
		}
		return rep.Items[i].NewID < rep.Items[j].NewID
	})
	rep.Count = len(rep.Items)
	return rep, nil
}

func containsString(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func (e *engine) mappedIDs(kind string) []string {
	out := []string{}
	for _, row := range e.mapped {
		if row.Kind == kind {
			out = append(out, row.NewID)
		}
	}
	sort.Strings(out)
	return out
}

// sampleDownloadReport re-reads imported attachment bytes and verifies them
// against the authorized sample (size, sha256, content type and content).
func sampleDownloadReport(ctx context.Context, q Querier, e *engine, limit int) (SampleDownloadReport, error) {
	rep := SampleDownloadReport{Items: []SampleDownloadItem{}}
	if !e.apply {
		return rep, nil
	}
	checked := 0
	for _, file := range e.idx.files {
		if !e.auth.isAuthorized(KindFile, file.OldID) {
			continue
		}
		if limit > 0 && checked >= limit {
			break
		}
		row, ok := e.mapped[importOldKey(KindFile, file.OldID)]
		if !ok {
			continue
		}
		checked++
		item := SampleDownloadItem{FileOldID: file.OldID, AttachmentID: row.NewID, Filename: file.Filename}
		expected, err := base64.StdEncoding.DecodeString(stringsTrimSpace(file.ContentBase64))
		if err != nil {
			item.Reason = "source content is not valid base64"
			rep.Items = append(rep.Items, item)
			rep.Failed++
			continue
		}
		expectedSum := sha256.Sum256(expected)
		item.SHA256 = hex.EncodeToString(expectedSum[:])
		item.SizeBytes = len(expected)
		var dbFilename, dbContentType, dbSHA string
		var dbSize int64
		var dbContent []byte
		err = q.QueryRow(ctx, `
			SELECT filename, content_type, size_bytes, sha256, content
			  FROM collab.attachment
			 WHERE tenant_id = $1::uuid AND id = $2::uuid
		`, e.target.tenantID, row.NewID).Scan(&dbFilename, &dbContentType, &dbSize, &dbSHA, &dbContent)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				item.Reason = "imported attachment not found"
			} else {
				item.Reason = "read attachment failed"
			}
			rep.Items = append(rep.Items, item)
			rep.Failed++
			continue
		}
		switch {
		case dbFilename != file.Filename:
			item.Reason = "filename mismatch"
		case dbContentType != stringsTrimSpace(file.ContentType):
			item.Reason = "content type mismatch"
		case int(dbSize) != len(expected):
			item.Reason = "size mismatch"
		case dbSHA != item.SHA256 || !bytes.Equal(dbContent, expected):
			item.Reason = "content digest mismatch"
		default:
			item.Passed = true
		}
		rep.Items = append(rep.Items, item)
		if item.Passed {
			rep.Passed++
		} else {
			rep.Failed++
		}
	}
	rep.Checked = checked
	return rep, nil
}

func stringsTrimSpace(v string) string {
	for len(v) > 0 && (v[0] == ' ' || v[0] == '\n' || v[0] == '\t' || v[0] == '\r') {
		v = v[1:]
	}
	for len(v) > 0 && (v[len(v)-1] == ' ' || v[len(v)-1] == '\n' || v[len(v)-1] == '\t' || v[len(v)-1] == '\r') {
		v = v[:len(v)-1]
	}
	return v
}

// buildChecks fills the report checks and financial accounting invariants.
func buildChecks(rep *Report, in *Inputs, e *engine) {
	totals := e.totals()
	packet := totals
	rep.Totals = packet
	accountingOK := packet.SourceTotal == packet.Success+packet.Quarantined+packet.UnauthorizedSkipped+packet.Excluded &&
		packet.AuthorizedTotal == packet.Success+packet.Quarantined
	for _, kind := range allKinds() {
		c := e.counts[kind]
		total := c.SourceTotal
		accounted := c.Success + c.Quarantined + c.UnauthorizedSkipped + c.Excluded
		if total != accounted {
			accountingOK = false
		}
	}
	authorizedMissing := []string{}
	for _, ref := range in.Manifest.Authorized {
		if !e.idx.byKey[importOldKey(ref.Kind, ref.OldID)] {
			authorizedMissing = append(authorizedMissing, importOldKey(ref.Kind, ref.OldID))
		}
	}
	sort.Strings(authorizedMissing)
	rep.Authorization.MissingAuthorized = authorizedMissing
	authorizedSetOK := len(authorizedMissing) == 0 && rep.Authorization.Passed
	rep.Checks.SourceAccounting = accountingOK
	rep.Checks.AuthorizedSet = authorizedSetOK
	rep.Checks.NoPrivilegeEscalation = len(rep.Authorization.Extra) == 0 && rep.Authorization.Passed
	rep.Checks.OrphanZero = rep.Orphans.Count == 0
	rep.Checks.SampleDownload = rep.SampleDownload.Failed == 0
	rep.Checks.RerunZeroNew = rep.Rerun.Passed
	rep.Checks.QuarantineZero = len(rep.Quarantined) == 0
	rep.Checks.TenantPreflight = len(rep.TenantPreflight.Issues) == 0 && rep.TenantPreflight.PendingConflicts == 0
	// DBConsistent means every authorized source object is already present in the
	// database: a real apply writes them, while a read-only reconcile flags any
	// outstanding drift as not consistent.
	rep.Checks.DBConsistent = !e.apply || e.write || totals.Created == 0
	rep.Checks.Passed = rep.Checks.SourceAccounting && rep.Checks.AuthorizedSet &&
		rep.Checks.NoPrivilegeEscalation && rep.Checks.OrphanZero && rep.Checks.SampleDownload &&
		rep.Checks.RerunZeroNew && rep.Checks.QuarantineZero && rep.Checks.TenantPreflight &&
		rep.Checks.DBConsistent
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

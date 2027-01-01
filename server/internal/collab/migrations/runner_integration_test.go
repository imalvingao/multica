package migrations

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var testNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL (or DATABASE_URL) to an isolated collab_*_test database to run collab migration integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing destructive collab migration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

func newCollabTestPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testDatabaseURL(t))
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated test database: %v", err)
	}
	var currentDB string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
		t.Fatalf("check current_database: %v", err)
	}
	if !strings.HasPrefix(currentDB, "collab_") || !strings.HasSuffix(currentDB, "_test") {
		t.Fatalf("connected database %q is not an isolated collab_*_test database", currentDB)
	}
	dropCollabSchema(t, pool)
	t.Cleanup(func() {
		dropCollabSchema(t, pool)
	})
	return pool, ctx
}

func dropCollabSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS collab CASCADE"); err != nil {
		t.Fatalf("drop collab schema: %v", err)
	}
}

func TestV01UpSchemaMatchesDesign(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}

	var publicBefore int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&publicBefore); err != nil {
		t.Fatalf("count public tables before: %v", err)
	}

	result, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	if len(result.Applied) != len(plan) {
		t.Fatalf("applied count = %d, want %d", len(result.Applied), len(plan))
	}
	for i := range plan {
		if result.Applied[i] != plan[i].Version {
			t.Fatalf("applied[%d] = %q, want %q", i, result.Applied[i], plan[i].Version)
		}
	}
	if len(result.RolledBack) != 0 {
		t.Fatalf("rolled back = %v, want empty", result.RolledBack)
	}

	// Exact table set in the collab schema.
	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'collab' AND table_type = 'BASE TABLE' ORDER BY table_name`)
	if err != nil {
		t.Fatalf("list collab tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}
	wantTables := append([]string{"schema_version", "template", "requirement", "note", "attachment", "review", "baseline", "change_req", "epic", "solution", "story", "work_link", "evidence", "merge_back", "acceptance", "split_batch", "split_node", "split_attempt", "split_receipt", "split_origin", "split_policy", "split_progress", "split_llm_config"}, V01TableNamesForTest()...)
	if fmt.Sprint(sortedCopy(tables)) != fmt.Sprint(sortedCopy(wantTables)) {
		t.Fatalf("collab tables = %v, want %v", sortedCopy(tables), sortedCopy(wantTables))
	}

	// Column/type/nullability contract for every table.
	gotColumns, err := loadCollabColumns(ctx, pool)
	if err != nil {
		t.Fatalf("load collab columns: %v", err)
	}
	expected := expectedCollabColumns()
	for table, wantCols := range expected {
		got, ok := gotColumns[table]
		if !ok {
			t.Errorf("table %s missing from information_schema", table)
			continue
		}
		if len(got) != len(wantCols) {
			t.Errorf("table %s column count = %d, want %d (got %v)", table, len(got), len(wantCols), got)
		}
		for col, want := range wantCols {
			gotCol, ok := got[col]
			if !ok {
				t.Errorf("table %s missing column %s", table, col)
				continue
			}
			if gotCol != want {
				t.Errorf("table %s.%s = %+v, want %+v", table, col, gotCol, want)
			}
		}
	}

	// Constraints: primary keys, composite tenant identity uniqueness, scope
	// and version checks, business invariants; zero FK constraints.
	constraints := map[string]string{}
	rows, err = pool.Query(ctx, `SELECT conname, contype::text FROM pg_constraint WHERE connamespace = 'collab'::regnamespace`)
	if err != nil {
		t.Fatalf("list constraints: %v", err)
	}
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			t.Fatalf("scan constraint: %v", err)
		}
		if kind == "f" {
			t.Errorf("unexpected foreign key constraint %s in collab schema", name)
		}
		constraints[name] = kind
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate constraints: %v", err)
	}
	expectedConstraints := map[string]string{
		"schema_version_pkey": "p",
	}
	for _, table := range collabTableNamesForTest() {
		expectedConstraints[table+"_pkey"] = "p"
		expectedConstraints[table+"_tenant_id_id_key"] = "u"
		expectedConstraints[table+"_scope_check"] = "c"
		expectedConstraints[table+"_rev_check"] = "c"
	}
	for name, kind := range map[string]string{
		"policy_effect_check":                                     "c",
		"policy_non_empty_check":                                  "c",
		"request_key_actor_key_unique":                            "u",
		"request_key_non_empty_check":                             "c",
		"import_map_source_old_id_unique":                         "u",
		"import_map_non_empty_check":                              "c",
		"event_seq_positive_check":                                "c",
		"event_actor_object_check":                                "c",
		"event_non_empty_check":                                   "c",
		"outbox_event_destination_unique":                         "u",
		"outbox_attempt_non_negative_check":                       "c",
		"outbox_status_check":                                     "c",
		"outbox_non_empty_check":                                  "c",
		"inbox_event_consumer_event_unique":                       "u",
		"inbox_event_non_empty_check":                             "c",
		"projection_source_id_ref_unique":                         "u",
		"projection_last_seq_non_negative_check":                  "c",
		"projection_non_empty_check":                              "c",
		"relation_valid_window_check":                             "c",
		"relation_non_empty_check":                                "c",
		"notice_event_user_unique":                                "u",
		"template_pkey":                                           "p",
		"template_tenant_id_id_key":                               "u",
		"template_scope_check":                                    "c",
		"template_rev_check":                                      "c",
		"template_version_positive_check":                         "c",
		"template_state_check":                                    "c",
		"template_type_format_check":                              "c",
		"template_name_non_empty_check":                           "c",
		"template_type_version_unique":                            "u",
		"template_config_arrays_check":                            "c",
		"requirement_type_format_check":                           "c",
		"requirement_template_version_positive_check":             "c",
		"requirement_template_rev_positive_check":                 "c",
		"requirement_title_non_empty_check":                       "c",
		"requirement_priority_non_empty_check":                    "c",
		"requirement_state_format_check":                          "c",
		"requirement_values_object_check":                         "c",
		"requirement_roles_array_check":                           "c",
		"requirement_archive_pair_check":                          "c",
		"note_kind_check":                                         "c",
		"note_body_check":                                         "c",
		"note_file_refs_array_check":                              "c",
		"note_archive_pair_check":                                 "c",
		"attachment_filename_non_empty_check":                     "c",
		"attachment_content_type_non_empty_check":                 "c",
		"attachment_size_check":                                   "c",
		"attachment_sha256_format_check":                          "c",
		"review_result_check":                                     "c",
		"review_opinion_check":                                    "c",
		"review_reviewer_type_check":                              "c",
		"org_state_check":                                         "c",
		"org_non_empty_check":                                     "c",
		"org_member_user_role_unique":                             "u",
		"org_member_rank_non_negative_check":                      "c",
		"org_member_non_empty_check":                              "c",
		"binding_state_check":                                     "c",
		"binding_mode_check":                                      "c",
		"binding_non_empty_check":                                 "c",
		"nomination_req_role_user_unique":                         "u",
		"nomination_non_empty_check":                              "c",
		"nomination_state_check":                                  "c",
		"nomination_position_non_negative_check":                  "c",
		"handover_creator_kind_check":                             "c",
		"handover_subject_kind_check":                             "c",
		"handover_state_format_check":                             "c",
		"handover_status_check":                                   "c",
		"handover_candidate_object_check":                         "c",
		"handover_close_reason_check":                             "c",
		"handover_accepted_time_check":                            "c",
		"handover_closed_time_check":                              "c",
		"handover_remind_count_non_negative_check":                "c",
		"recipient_kind_check":                                    "c",
		"recipient_decision_check":                                "c",
		"recipient_handover_actor_unique":                         "u",
		"recipient_position_non_negative_check":                   "c",
		"recipient_decided_time_check":                            "c",
		"baseline_requirement_no_unique":                          "u",
		"baseline_no_positive_check":                              "c",
		"baseline_state_check":                                    "c",
		"baseline_target_non_empty_check":                         "c",
		"baseline_snapshot_object_check":                          "c",
		"baseline_proof_object_check":                             "c",
		"baseline_acceptance_refs_array_check":                    "c",
		"baseline_confirmed_pair_check":                           "c",
		"change_req_state_check":                                  "c",
		"change_req_kind_check":                                   "c",
		"change_req_reason_non_empty_check":                       "c",
		"change_req_delta_object_check":                           "c",
		"change_req_impact_object_check":                          "c",
		"change_req_proof_object_check":                           "c",
		"change_req_archive_pair_check":                           "c",
		"change_req_decision_pair_check":                          "c",
		"policy_subject_kind_check":                               "c",
		"policy_subject_id_format_check":                          "c",
		"iteration_state_check":                                   "c",
		"iteration_window_check":                                  "c",
		"iteration_source_version_check":                          "c",
		"iteration_sync_status_check":                             "c",
		"iteration_name_non_empty_check":                          "c",
		"iteration_goal_length_check":                             "c",
		"iteration_non_empty_check":                               "c",
		"iteration_requirement_unique":                            "u",
		"iteration_requirement_position_non_negative_check":       "c",
		"iteration_requirement_non_empty_check":                   "c",
		"release_kind_check":                                      "c",
		"release_parent_required_check":                           "c",
		"release_parent_not_self_check":                           "c",
		"release_state_check":                                     "c",
		"release_merge_back_status_check":                         "c",
		"release_number_non_empty_check":                          "c",
		"release_name_length_check":                               "c",
		"release_branch_non_empty_check":                          "c",
		"release_source_version_check":                            "c",
		"release_sync_status_check":                               "c",
		"release_non_empty_check":                                 "c",
		"release_content_kind_check":                              "c",
		"release_content_unique":                                  "u",
		"release_content_position_non_negative_check":             "c",
		"release_content_non_empty_check":                         "c",
		"sync_record_event_unique":                                "u",
		"sync_record_status_check":                                "c",
		"sync_record_attempt_non_negative_check":                  "c",
		"sync_record_source_version_check":                        "c",
		"sync_record_non_empty_check":                             "c",
		"execution_iteration_projection_state_check":              "c",
		"execution_iteration_projection_window_check":             "c",
		"execution_iteration_projection_name_non_empty_check":     "c",
		"execution_iteration_projection_goal_length_check":        "c",
		"execution_iteration_projection_requirements_array_check": "c",
		"execution_iteration_projection_source_version_check":     "c",
		"execution_iteration_projection_sync_status_check":        "c",
		"execution_iteration_projection_applied_check":            "c",
		"execution_iteration_projection_stale_reason_check":       "c",
		"execution_iteration_projection_local_object_check":       "c",
		"execution_release_projection_kind_check":                 "c",
		"execution_release_projection_parent_required_check":      "c",
		"execution_release_projection_parent_not_self_check":      "c",
		"execution_release_projection_state_check":                "c",
		"execution_release_projection_number_non_empty_check":     "c",
		"execution_release_projection_name_length_check":          "c",
		"execution_release_projection_branch_non_empty_check":     "c",
		"execution_release_projection_content_array_check":        "c",
		"execution_release_projection_source_version_check":       "c",
		"execution_release_projection_sync_status_check":          "c",
		"execution_release_projection_applied_check":              "c",
		"execution_release_projection_stale_reason_check":         "c",
		"execution_release_projection_local_object_check":         "c",
		"epic_tenant_code_unique":                                 "u",
		"epic_code_non_empty_check":                               "c",
		"epic_title_non_empty_check":                              "c",
		"epic_state_format_check":                                 "c",
		"epic_followers_array_check":                              "c",
		"epic_progress_check":                                     "c",
		"epic_archive_pair_check":                                 "c",
		"solution_epic_type_no_unique":                            "u",
		"solution_type_check":                                     "c",
		"solution_no_non_empty_check":                             "c",
		"solution_tag_non_empty_check":                            "c",
		"solution_reason_non_empty_check":                         "c",
		"solution_archive_pair_check":                             "c",
		"solution_activation_pair_check":                          "c",
		"solution_active_not_archived_check":                      "c",
		"story_type_check":                                        "c",
		"story_title_non_empty_check":                             "c",
		"story_state_format_check":                                "c",
		"story_owner_type_check":                                  "c",
		"story_followers_array_check":                             "c",
		"story_solution_refs_array_check":                         "c",
		"story_progress_check":                                    "c",
		"story_archive_pair_check":                                "c",
		"story_description_length_check":                          "c",
		"story_criteria_array_check":                              "c",
		"story_custom_object_check":                               "c",
		"story_state_linkage_object_check":                        "c",
		"story_dispatch_assignee_type_check":                      "c",
		"story_dispatch_pair_check":                               "c",
		"story_dispatch_pair_time_check":                          "c",
		"story_dispatch_stage_format_check":                       "c",
		"template_story_state_linkage_object_check":               "c",
		"work_link_story_issue_unique":                            "u",
		"work_link_scope_check":                                   "c",
		"work_link_rev_check":                                     "c",
		"work_link_target_check":                                  "c",
		"work_link_primary_check":                                 "c",
		"evidence_tenant_story_dedupe_unique":                     "u",
		"evidence_scope_check":                                    "c",
		"evidence_rev_check":                                      "c",
		"evidence_target_check":                                   "c",
		"evidence_test_ref_length_check":                          "c",
		"evidence_delivery_note_length_check":                     "c",
		"evidence_dedupe_key_non_empty_check":                     "c",
		"merge_back_release_unique":                               "u",
		"merge_back_scope_check":                                  "c",
		"merge_back_rev_check":                                    "c",
		"merge_back_status_check":                                 "c",
		"merge_back_branches_check":                               "c",
		"merge_back_commit_sha_check":                             "c",
		"merge_back_proof_object_check":                           "c",
		"merge_back_evidence_required_check":                      "c",
		"gate_subject_kind_check":                                 "c",
		"gate_stage_format_check":                                 "c",
		"gate_round_positive_check":                               "c",
		"gate_template_refs_check":                                "c",
		"gate_status_check":                                       "c",
		"gate_source_check":                                       "c",
		"gate_basis_length_check":                                 "c",
		"gate_return_to_check":                                    "c",
		"gate_returned_stage_length_check":                        "c",
		"gate_next_stage_length_check":                            "c",
		"gate_outcome_reason_length_check":                        "c",
		"gate_created_by_kind_check":                              "c",
		"gate_snapshot_object_check":                              "c",
		"gate_roster_object_check":                                "c",
		"gate_proof_object_check":                                 "c",
		"gate_decided_pair_check":                                 "c",
		"gate_round_unique":                                       "u",
		"vote_round_positive_check":                               "c",
		"vote_result_check":                                       "c",
		"vote_reason_length_check":                                "c",
		"vote_reason_required_check":                              "c",
		"vote_proof_object_check":                                 "c",
		"vote_sod_override_check":                                 "c",
		"vote_gate_user_unique":                                   "u",
		"vote_non_empty_check":                                    "c",
		"acceptance_subject_kind_check":                           "c",
		"acceptance_key_format_check":                             "c",
		"acceptance_name_length_check":                            "c",
		"acceptance_kind_check":                                   "c",
		"acceptance_round_positive_check":                         "c",
		"acceptance_template_refs_check":                          "c",
		"acceptance_status_check":                                 "c",
		"acceptance_source_length_check":                          "c",
		"acceptance_assignees_array_check":                        "c",
		"acceptance_roles_array_check":                            "c",
		"acceptance_criteria_length_check":                        "c",
		"acceptance_proof_object_check":                           "c",
		"acceptance_return_to_length_check":                       "c",
		"acceptance_reason_length_check":                          "c",
		"acceptance_decided_pair_check":                           "c",
		"acceptance_baseline_no_check":                            "c",
		"acceptance_created_by_kind_check":                        "c",
		"acceptance_round_unique":                                 "u",
		"split_batch_source_kind_check":                           "c",
		"split_batch_status_check":                                "c",
		"split_batch_committed_check":                             "c",
		"split_node_batch_local_unique":                           "u",
		"split_node_kind_check":                                   "c",
		"split_attempt_batch_step_attempt_unique":                 "u",
		"split_attempt_status_check":                              "c",
		"split_receipt_actor_operation_key_unique":                "u",
		"split_origin_parent_unique":                              "u",
		"split_origin_batch_local_unique":                         "u",
		"split_policy_template_rev_unique":                        "u",
		"split_progress_target_unique":                            "u",
		"split_progress_value_check":                              "c",
		"split_batch_executor_check":                              "c",
		"split_batch_generation_check":                            "c",
		"split_attempt_executor_check":                            "c",
		"split_attempt_binding_check":                             "c",
		"split_attempt_call_id_unique":                            "u",
		"split_llm_config_pkey":                                   "p",
		"split_llm_config_name_check":                             "c",
		"split_llm_config_rev_check":                              "c",
		"split_llm_config_generation_check":                       "c",
		"split_llm_config_digest_check":                           "c",
	} {
		expectedConstraints[name] = kind
	}
	for name, wantKind := range expectedConstraints {
		gotKind, ok := constraints[name]
		if !ok {
			t.Errorf("missing constraint %s", name)
			continue
		}
		if gotKind != wantKind {
			t.Errorf("constraint %s type = %q, want %q", name, gotKind, wantKind)
		}
	}
	// Every table's scope CHECK must spell out all three legal shapes.
	for _, table := range collabTableNamesForTest() {
		var def string
		if err := pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = $1`, table+"_scope_check").Scan(&def); err != nil {
			t.Errorf("read %s_scope_check definition: %v", table, err)
			continue
		}
		for _, fragment := range []string{
			"scope_kind = 'tenant'", "workspace_id IS NULL", "project_id IS NULL", "scope_key = tenant_id",
			"scope_kind = 'workspace'", "workspace_id IS NOT NULL", "scope_key = workspace_id",
			"scope_kind = 'project'", "project_id IS NOT NULL", "scope_key = project_id",
		} {
			if !strings.Contains(def, fragment) {
				t.Errorf("%s_scope_check missing %q in %q", table, fragment, def)
			}
		}
	}

	// Index contract.
	rows, err = pool.Query(ctx, `SELECT indexname FROM pg_indexes WHERE schemaname = 'collab'`)
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		indexes[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate indexes: %v", err)
	}
	expectedIndexes := []string{"schema_version_pkey"}
	for _, table := range V01TableNamesForTest() {
		expectedIndexes = append(expectedIndexes,
			table+"_pkey",
			table+"_tenant_id_id_key",
		)
		if table != "recipient" {
			expectedIndexes = append(expectedIndexes, table+"_scope_list_idx")
		}
	}
	expectedIndexes = append(expectedIndexes,
		"policy_lookup_idx",
		"request_key_actor_key_unique",
		"request_key_created_idx",
		"import_map_source_old_id_unique",
		"import_map_batch_idx",
		"import_map_new_id_idx",
		"event_source_stream_seq_unique",
		"event_at_idx",
		"event_type_at_idx",
		"outbox_event_destination_unique",
		"outbox_dispatch_idx",
		"outbox_lease_idx",
		"inbox_event_consumer_event_unique",
		"inbox_event_event_idx",
		"projection_source_id_ref_unique",
		"projection_source_idx",
		"relation_open_edge_idx",
		"relation_src_idx",
		"relation_dst_idx",
		"notice_event_user_unique",
		"notice_user_unread_idx",
		"template_pkey",
		"template_tenant_id_id_key",
		"template_scope_list_idx",
		"template_type_version_unique",
		"requirement_pkey",
		"requirement_tenant_id_id_key",
		"requirement_scope_list_idx",
		"requirement_title_unique",
		"requirement_handover_lock_idx",
		"note_pkey",
		"note_tenant_id_id_key",
		"note_scope_list_idx",
		"note_requirement_list_idx",
		"attachment_pkey",
		"attachment_tenant_id_id_key",
		"attachment_scope_list_idx",
		"attachment_requirement_list_idx",
		"review_pkey",
		"review_tenant_id_id_key",
		"review_scope_list_idx",
		"review_requirement_list_idx",
		"org_member_org_idx",
		"org_member_primary_idx",
		"org_member_user_role_unique",
		"binding_active_scope_role_idx",
		"binding_org_idx",
		"nomination_req_role_user_unique",
		"nomination_req_role_idx",
		"handover_subject_active_idx",
		"handover_creator_list_idx",
		"handover_subject_list_idx",
		"recipient_handover_actor_unique",
		"recipient_handover_idx",
		"recipient_actor_list_idx",
		"baseline_pkey",
		"baseline_tenant_id_id_key",
		"baseline_requirement_no_unique",
		"baseline_scope_list_idx",
		"baseline_requirement_list_idx",
		"change_req_pkey",
		"change_req_tenant_id_id_key",
		"change_scope_list_idx",
		"change_requirement_list_idx",
		"iteration_requirement_req_idx",
		"release_number_uniq",
		"release_parent_idx",
		"release_content_release_idx",
		"release_content_ref_idx",
		"sync_record_event_unique",
		"sync_record_scope_list_idx",
		"execution_iteration_projection_scope_list_idx",
		"execution_release_projection_scope_list_idx",
		"epic_pkey",
		"epic_tenant_id_id_key",
		"epic_tenant_code_unique",
		"epic_scope_list_idx",
		"solution_pkey",
		"solution_tenant_id_id_key",
		"solution_epic_type_no_unique",
		"solution_scope_list_idx",
		"solution_epic_list_idx",
		"solution_active_unique",
		"story_pkey",
		"story_tenant_id_id_key",
		"story_scope_list_idx",
		"story_epic_list_idx",
		"work_link_pkey",
		"work_link_tenant_id_id_key",
		"work_link_scope_list_idx",
		"work_link_story_idx",
		"work_link_issue_lookup_idx",
		"work_link_primary_issue_unique",
		"work_link_iteration_lookup_idx",
		"work_link_release_lookup_idx",
		"work_link_story_iteration_unique",
		"work_link_story_release_unique",
		"evidence_pkey",
		"evidence_tenant_id_id_key",
		"evidence_scope_list_idx",
		"evidence_story_idx",
		"evidence_run_lookup_idx",
		"evidence_issue_lookup_idx",
		"merge_back_pkey",
		"merge_back_tenant_id_id_key",
		"merge_back_release_unique",
		"merge_back_scope_list_idx",
		"acceptance_pkey",
		"acceptance_tenant_id_id_key",
		"acceptance_round_unique",
		"gate_subject_list_idx",
		"gate_active_unique",
		"vote_gate_list_idx",
		"split_batch_pkey",
		"split_batch_tenant_id_id_key",
		"split_node_pkey",
		"split_node_tenant_id_id_key",
		"split_node_batch_local_unique",
		"split_attempt_pkey",
		"split_attempt_tenant_id_id_key",
		"split_attempt_batch_step_attempt_unique",
		"split_attempt_run_idx",
		"split_receipt_pkey",
		"split_receipt_tenant_id_id_key",
		"split_receipt_actor_operation_key_unique",
		"split_origin_pkey",
		"split_origin_tenant_id_id_key",
		"split_origin_parent_unique",
		"split_origin_batch_local_unique",
		"split_origin_target_idx",
		"split_origin_source_idx",
		"split_policy_pkey",
		"split_policy_tenant_id_id_key",
		"split_policy_template_rev_unique",
		"split_progress_pkey",
		"split_progress_tenant_id_id_key",
		"split_progress_target_unique",
		"split_attempt_call_id_unique",
		"split_llm_config_pkey",
	)
	for _, name := range expectedIndexes {
		if !indexes[name] {
			t.Errorf("missing index %s", name)
		}
	}
	var invalidIndexCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'collab' AND NOT i.indisvalid
	`).Scan(&invalidIndexCount); err != nil {
		t.Fatalf("count invalid collab indexes: %v", err)
	}
	if invalidIndexCount != 0 {
		t.Errorf("invalid collab indexes = %d, want 0", invalidIndexCount)
	}

	// Append-only trigger, event-reference triggers and their functions exist.
	var triggerCount, functionCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'collab' AND c.relname = 'event'
		  AND t.tgname = 'event_append_only' AND NOT t.tgisinternal`).Scan(&triggerCount); err != nil {
		t.Fatalf("check event trigger: %v", err)
	}
	if triggerCount != 1 {
		t.Errorf("event append-only trigger count = %d, want 1", triggerCount)
	}
	referenceTriggers := map[string]string{
		"outbox":      "outbox_event_reference_check",
		"inbox_event": "inbox_event_event_reference_check",
		"notice":      "notice_event_reference_check",
	}
	for table, trigger := range referenceTriggers {
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_trigger t
			JOIN pg_class c ON c.oid = t.tgrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'collab' AND c.relname = $1
			  AND t.tgname = $2 AND NOT t.tgisinternal`, table, trigger).Scan(&count); err != nil {
			t.Fatalf("check %s reference trigger: %v", table, err)
		}
		if count != 1 {
			t.Errorf("%s reference trigger count = %d, want 1", table, count)
		}
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'collab' AND p.proname IN ('event_append_only', 'validate_event_reference')`).Scan(&functionCount); err != nil {
		t.Fatalf("check collab trigger functions: %v", err)
	}
	if functionCount != 2 {
		t.Errorf("collab trigger function count = %d, want 2", functionCount)
	}

	// Ledger rows cover every applied version with matching checksums.
	rows, err = pool.Query(ctx, `SELECT version, checksum, applied_at FROM collab.schema_version ORDER BY version`)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	var ledgerRows int
	for rows.Next() {
		var version, checksum string
		var appliedAt time.Time
		if err := rows.Scan(&version, &checksum, &appliedAt); err != nil {
			t.Fatalf("scan ledger row: %v", err)
		}
		if ledgerRows >= len(plan) {
			t.Fatalf("unexpected extra ledger row %q", version)
		}
		if version != plan[ledgerRows].Version || checksum != plan[ledgerRows].Checksum {
			t.Errorf("ledger[%d] = (%q, %q), want (%q, %q)", ledgerRows, version, checksum, plan[ledgerRows].Version, plan[ledgerRows].Checksum)
		}
		if appliedAt.IsZero() {
			t.Errorf("ledger %s applied_at must be populated", version)
		}
		ledgerRows++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate ledger rows: %v", err)
	}
	if ledgerRows != len(plan) {
		t.Errorf("ledger row count = %d, want %d", ledgerRows, len(plan))
	}

	// Second up is a no-op.
	second, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("second Run(up) error = %v", err)
	}
	if len(second.Applied) != 0 {
		t.Errorf("second Run(up) applied = %v, want none", second.Applied)
	}

	// Public schema untouched.
	var publicAfter int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&publicAfter); err != nil {
		t.Fatalf("count public tables after: %v", err)
	}
	if publicAfter != publicBefore {
		t.Errorf("public table count changed from %d to %d", publicBefore, publicAfter)
	}

	// Option validation happens before touching schema state.
	if _, err := Run(ctx, pool, Options{Direction: Direction("sideways")}); err == nil {
		t.Error("Run with invalid direction must fail")
	}
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.9999_missing"}); err == nil || !strings.Contains(err.Error(), "unknown collab migration version") {
		t.Errorf("Run with unknown target error = %v, want unknown version", err)
	}
}

func TestV01ScopeConstraintsAndBusinessInvariants(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}

	tenant := uuid.New()
	tenantScope, _ := sharedTenantScope(tenant)
	workspace := uuid.New()
	project := uuid.New()
	workspaceScope, _ := sharedWorkspaceScope(tenant, workspace)
	projectScope, _ := sharedProjectScope(tenant, workspace, project)

	// Seed one event per scope so outbox/inbox_event/notice reference rows are
	// valid for the reference trigger; each table then accepts all legal scopes.
	eventIDs := map[string]uuid.UUID{}
	for _, scope := range []scopeForTest{tenantScope, workspaceScope, projectScope} {
		eventID, err := insertTestEvent(ctx, pool, scope.scope)
		if err != nil {
			t.Fatalf("seed %s event: %v", scope.scope.Kind, err)
		}
		eventIDs[scope.scope.Kind] = eventID
		for _, table := range V01TableNamesForTest() {
			cols, vals := defaultExtras(table)
			vals = setEventID(cols, vals, eventIDs[scope.scope.Kind])
			if err := insertCollabRow(ctx, pool, table, scope.scope, 1, cols, vals); err != nil {
				t.Errorf("%s insert valid %s scope failed: %v", table, scope.scope.Kind, err)
			}
		}
	}

	// Every table's scope CHECK rejects malformed scope combinations and rev < 1.
	invalidScopes := []struct {
		name  string
		scope scopeForTest
	}{
		{"tenant_with_workspace", scopeForTest{scope: testScope{Kind: "tenant", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: tenant}}},
		{"tenant_with_project", scopeForTest{scope: testScope{Kind: "tenant", TenantID: tenant, ProjectID: &workspace, ScopeKey: tenant}}},
		{"workspace_missing_workspace", scopeForTest{scope: testScope{Kind: "workspace", TenantID: tenant, ScopeKey: workspace}}},
		{"workspace_with_project", scopeForTest{scope: testScope{Kind: "workspace", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &workspace, ScopeKey: workspace}}},
		{"project_missing_workspace", scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, ProjectID: &project, ScopeKey: project}}},
		{"project_missing_project", scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: workspace}}},
		{"project_wrong_scope_key", scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &project, ScopeKey: workspace}}},
		{"unknown_scope_kind", scopeForTest{scope: testScope{Kind: "global", TenantID: tenant, ScopeKey: tenant}}},
	}
	for _, table := range V01TableNamesForTest() {
		triggerName := eventReferenceTrigger(table)
		if triggerName != "" {
			if _, err := pool.Exec(ctx, fmt.Sprintf("ALTER TABLE collab.%s DISABLE TRIGGER %s", table, triggerName)); err != nil {
				t.Fatalf("disable %s trigger for scope constraint checks: %v", table, err)
			}
		}
		for _, invalid := range invalidScopes {
			cols, vals := defaultExtras(table)
			err := insertCollabRow(ctx, pool, table, invalid.scope.scope, 1, cols, vals)
			assertPgError(t, err, "23514", table+"_scope_check")
		}
		cols, vals := defaultExtras(table)
		err := insertCollabRow(ctx, pool, table, tenantScope.scope, 0, cols, vals)
		assertPgError(t, err, "23514", table+"_rev_check")
		if triggerName != "" {
			if _, err := pool.Exec(ctx, fmt.Sprintf("ALTER TABLE collab.%s ENABLE TRIGGER %s", table, triggerName)); err != nil {
				t.Fatalf("enable %s trigger after scope constraint checks: %v", table, err)
			}
		}
	}

	// Business check constraints.
	checkCases := []struct {
		name       string
		table      string
		cols       []string
		vals       []any
		constraint string
	}{
		{
			"policy invalid effect", "policy",
			[]string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "user", uuid.NewString(), "grant"}, "policy_effect_check",
		},
		{
			"policy invalid subject kind", "policy",
			[]string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "team", uuid.NewString(), "allow"}, "policy_subject_kind_check",
		},
		{
			"policy role with unknown role key", "policy",
			[]string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "role", "not_a_role", "allow"}, "policy_subject_id_format_check",
		},
		{
			"policy user with non-uuid subject", "policy",
			[]string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "user", "member", "allow"}, "policy_subject_id_format_check",
		},
		{
			"event zero seq", "event",
			[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"stream-zero", int64(0), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}, "event_seq_positive_check",
		},
		{
			"event actor array", "event",
			[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"stream-array", int64(1), "created", []any{"agent"}, "api", map[string]any{}, testNow, map[string]any{}}, "event_actor_object_check",
		},
		{
			"outbox negative attempt", "outbox",
			[]string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{eventIDs["tenant"], "webhook", -1, testNow.Add(time.Minute), nil, "pending"}, "outbox_attempt_non_negative_check",
		},
		{
			"outbox unsupported status", "outbox",
			[]string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{eventIDs["tenant"], "webhook", 0, testNow.Add(time.Minute), nil, "queued"}, "outbox_status_check",
		},
		{
			"projection negative last_seq", "projection",
			[]string{"source", "id_ref", "last_seq", "data"},
			[]any{"src", uuid.New(), int64(-1), map[string]any{}}, "projection_last_seq_non_negative_check",
		},
		{
			"relation window not after start", "relation",
			[]string{"src_kind", "src_id", "dst_kind", "dst_id", "kind", "valid_from", "valid_to"},
			[]any{"requirement", uuid.New(), "baseline", uuid.New(), "has", testNow, testNow}, "relation_valid_window_check",
		},
		{
			"nomination invalid state", "nomination",
			[]string{"req_id", "role", "user_id", "state", "position"},
			[]any{uuid.New(), "reviewer", uuid.New(), "deleted", 0}, "nomination_state_check",
		},
		{
			"nomination negative position", "nomination",
			[]string{"req_id", "role", "user_id", "state", "position"},
			[]any{uuid.New(), "reviewer", uuid.New(), "active", -1}, "nomination_position_non_negative_check",
		},
		{
			"iteration window not after start", "iteration",
			[]string{"name", "goal", "start_at", "end_at", "state", "source_version", "sync_status"},
			[]any{"Sprint X", "", testNow, testNow, "plan", int64(1), "pending"}, "iteration_window_check",
		},
		{
			"iteration invalid state", "iteration",
			[]string{"name", "start_at", "end_at", "state"},
			[]any{"Sprint X", testNow, testNow.Add(time.Hour), "active"}, "iteration_state_check",
		},
		{
			"iteration empty name", "iteration",
			[]string{"name", "start_at", "end_at"},
			[]any{"  ", testNow, testNow.Add(time.Hour)}, "iteration_name_non_empty_check",
		},
		{
			"release patch missing parent", "release",
			[]string{"number", "kind", "parent_id", "main_branch", "target_branch", "must_merge"},
			[]any{"1.2.0", "patch", nil, "main", "release/1.2.0", true}, "release_parent_required_check",
		},
		{
			"release invalid kind", "release",
			[]string{"number", "kind", "main_branch", "target_branch"},
			[]any{"1.3.0", "hotfix", "main", "release/1.3.0"}, "release_kind_check",
		},
		{
			"release invalid state", "release",
			[]string{"number", "kind", "main_branch", "target_branch", "state"},
			[]any{"1.4.0", "major", "main", "release/1.4.0", "active"}, "release_state_check",
		},
		{
			"release invalid merge-back status", "release",
			[]string{"number", "kind", "main_branch", "target_branch", "merge_back_status"},
			[]any{"1.5.0", "major", "main", "release/1.5.0", "done"}, "release_merge_back_status_check",
		},
		{
			"release content invalid kind", "release_content",
			[]string{"release_id", "kind", "ref_id"},
			[]any{uuid.New(), "task", uuid.New()}, "release_content_kind_check",
		},
	}
	for _, tt := range checkCases {
		t.Run(tt.name, func(t *testing.T) {
			err := insertCollabRow(ctx, pool, tt.table, tenantScope.scope, 1, tt.cols, tt.vals)
			assertPgError(t, err, "23514", tt.constraint)
		})
	}

	// Unique invariants.
	assertUnique := func(t *testing.T, table string, scope testScope, cols []string, vals []any, constraint string) {
		t.Helper()
		if err := insertCollabRow(ctx, pool, table, scope, 1, cols, vals); err != nil {
			t.Fatalf("%s first insert failed: %v", table, err)
		}
		err := insertCollabRow(ctx, pool, table, scope, 1, cols, vals)
		assertPgError(t, err, "23505", constraint)
	}

	actor := uuid.New()
	assertUnique(t, "request_key", tenantScope.scope,
		[]string{"actor", "key", "hash", "result"},
		[]any{actor, "key-1", "h1", map[string]any{}}, "request_key_actor_key_unique")
	// Different actor or key is allowed.
	if err := insertCollabRow(ctx, pool, "request_key", tenantScope.scope, 1,
		[]string{"actor", "key", "hash", "result"},
		[]any{uuid.New(), "key-1", "h1", map[string]any{}}); err != nil {
		t.Errorf("request_key different actor should be allowed: %v", err)
	}
	if err := insertCollabRow(ctx, pool, "request_key", tenantScope.scope, 1,
		[]string{"actor", "key", "hash", "result"},
		[]any{actor, "key-2", "h1", map[string]any{}}); err != nil {
		t.Errorf("request_key different key should be allowed: %v", err)
	}

	assertUnique(t, "import_map", tenantScope.scope,
		[]string{"source", "old_id", "new_id", "batch"},
		[]any{"legacy", "old-1", uuid.New(), "b1"}, "import_map_source_old_id_unique")
	otherTenantID := uuid.New()
	otherTenantScope, _ := sharedTenantScope(otherTenantID)
	if err := insertCollabRow(ctx, pool, "import_map", otherTenantScope.scope, 1,
		[]string{"source", "old_id", "new_id", "batch"},
		[]any{"legacy", "old-1", uuid.New(), "b1"}); err != nil {
		t.Errorf("import_map same old key in another tenant should be allowed: %v", err)
	}

	assertUnique(t, "event", tenantScope.scope,
		[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
		[]any{"stream-1", int64(1), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}, "event_source_stream_seq_unique")
	// Same sequence in the same stream is allowed for another source, while
	// the next sequence from the same source is allowed.
	if err := insertCollabRow(ctx, pool, "event", tenantScope.scope, 1,
		[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
		[]any{"stream-1", int64(1), "created", map[string]any{"kind": "agent"}, "execution", map[string]any{}, testNow, map[string]any{}}); err != nil {
		t.Errorf("event same seq from another source should be allowed: %v", err)
	}
	if err := insertCollabRow(ctx, pool, "event", tenantScope.scope, 1,
		[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
		[]any{"stream-1", int64(2), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}); err != nil {
		t.Errorf("event next seq should be allowed: %v", err)
	}

	outboxEvent := eventIDs["tenant"]
	assertUnique(t, "outbox", tenantScope.scope,
		[]string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
		[]any{outboxEvent, "webhook", 0, testNow.Add(time.Minute), nil, "pending"}, "outbox_event_destination_unique")
	inboxEvent := eventIDs["tenant"]
	assertUnique(t, "inbox_event", tenantScope.scope,
		[]string{"consumer", "event_id"},
		[]any{"consumer-1", inboxEvent}, "inbox_event_consumer_event_unique")
	projectionRef := uuid.New()
	assertUnique(t, "projection", tenantScope.scope,
		[]string{"source", "id_ref", "last_seq", "data"},
		[]any{"stream-1", projectionRef, int64(0), map[string]any{}}, "projection_source_id_ref_unique")
	noticeEvent := eventIDs["tenant"]
	noticeUser := uuid.New()
	assertUnique(t, "notice", tenantScope.scope,
		[]string{"event_id", "user_id", "read_at"},
		[]any{noticeEvent, noticeUser, nil}, "notice_event_user_unique")

	// Partial unique index allows only one open edge; closed edges are outside
	// the index.
	srcID := uuid.New()
	dstID := uuid.New()
	relationCols := []string{"src_kind", "src_id", "dst_kind", "dst_id", "kind", "valid_from", "valid_to"}
	openVals := []any{"requirement", srcID, "baseline", dstID, "has", testNow, nil}
	assertUnique(t, "relation", tenantScope.scope, relationCols, openVals, "relation_open_edge_idx")
	closedVals := []any{"requirement", srcID, "baseline", dstID, "has", testNow, testNow.Add(time.Hour)}
	if err := insertCollabRow(ctx, pool, "relation", tenantScope.scope, 1, relationCols, closedVals); err != nil {
		t.Errorf("closed relation edge should be allowed alongside open edge: %v", err)
	}

	// Planning master uniqueness: release number per tenant, iteration
	// requirement triple, and release content ref triple.
	assertUnique(t, "release", tenantScope.scope,
		[]string{"number", "kind", "main_branch", "target_branch"},
		[]any{"2027.1", "major", "main", "release/2027.1"}, "release_number_uniq")
	if err := insertCollabRow(ctx, pool, "release", otherTenantScope.scope, 1,
		[]string{"number", "kind", "main_branch", "target_branch"},
		[]any{"2027.1", "major", "main", "release/2027.1"}); err != nil {
		t.Errorf("release number in another tenant should be allowed: %v", err)
	}
	iterID := uuid.New()
	reqID := uuid.New()
	assertUnique(t, "iteration_requirement", tenantScope.scope,
		[]string{"iteration_id", "requirement_id", "position"},
		[]any{iterID, reqID, 0}, "iteration_requirement_unique")
	relID := uuid.New()
	refID := uuid.New()
	assertUnique(t, "release_content", tenantScope.scope,
		[]string{"release_id", "kind", "ref_id", "position"},
		[]any{relID, "story", refID, 0}, "release_content_unique")
}

func TestV01EventIsAppendOnly(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	tenant := uuid.New()
	eventID := uuid.New()
	cols := []string{"id", "tenant_id", "scope_kind", "workspace_id", "project_id", "scope_key", "rev", "created_by", "updated_by", "created_at", "updated_at", "stream", "seq", "type", "actor", "source", "refs", "at", "payload"}
	actor := uuid.New()
	_, err := pool.Exec(ctx, `INSERT INTO collab.event (`+strings.Join(cols, ",")+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
		eventID, tenant, "tenant", nil, nil, tenant, 1, actor, actor, testNow, testNow,
		"stream-append", int64(1), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{})
	if err != nil {
		t.Fatalf("insert event failed: %v", err)
	}

	_, err = pool.Exec(ctx, `UPDATE collab.event SET type = 'mutated' WHERE id = $1`, eventID)
	assertPgError(t, err, "55000", "")
	_, err = pool.Exec(ctx, `DELETE FROM collab.event WHERE id = $1`, eventID)
	assertPgError(t, err, "55000", "")
	_, err = pool.Exec(ctx, `TRUNCATE collab.event`)
	assertPgError(t, err, "55000", "")

	var remaining int
	var eventType string
	if err := pool.QueryRow(ctx, `SELECT count(*), min(type) FROM collab.event WHERE id = $1`, eventID).Scan(&remaining, &eventType); err != nil {
		t.Fatalf("read event after rejected mutations: %v", err)
	}
	if remaining != 1 || eventType != "created" {
		t.Errorf("event after rejected mutations = (%d, %q), want (1, created)", remaining, eventType)
	}
}

func TestV01DownRollbackAndChecksumGuard(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	version := plan[0].Version

	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	// Seed one row in a table to make rollback meaningful.
	tenant := uuid.New()
	scope, _ := sharedTenantScope(tenant)
	cols, vals := defaultExtras("policy")
	if err := insertCollabRow(ctx, pool, "policy", scope.scope, 1, cols, vals); err != nil {
		t.Fatalf("seed policy row: %v", err)
	}

	result, err := Run(ctx, pool, Options{Direction: Down})
	if err != nil {
		t.Fatalf("Run(down) error = %v", err)
	}
	if len(result.RolledBack) != len(plan) {
		t.Fatalf("rolled back count = %d, want %d (%v)", len(result.RolledBack), len(plan), result.RolledBack)
	}
	for i := range plan {
		want := plan[len(plan)-1-i].Version
		if result.RolledBack[i] != want {
			t.Fatalf("rolled back[%d] = %q, want %q", i, result.RolledBack[i], want)
		}
	}
	if len(result.Applied) != 0 {
		t.Fatalf("applied during down = %v, want none", result.Applied)
	}

	// Only the ledger table remains, with zero rows; the event function is gone.
	var tableCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name <> 'schema_version'`).Scan(&tableCount); err != nil {
		t.Fatalf("count remaining collab tables: %v", err)
	}
	if tableCount != 0 {
		t.Errorf("tables remaining after down = %d, want 0", tableCount)
	}
	var ledgerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger rows after down: %v", err)
	}
	if ledgerRows != 0 {
		t.Errorf("ledger rows after down = %d, want 0", ledgerRows)
	}
	var functionCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'collab' AND p.proname IN ('event_append_only', 'validate_event_reference')`).Scan(&functionCount); err != nil {
		t.Fatalf("count collab trigger functions after down: %v", err)
	}
	if functionCount != 0 {
		t.Errorf("collab trigger function count after down = %d, want 0", functionCount)
	}

	// Repeated down is a no-op.
	again, err := Run(ctx, pool, Options{Direction: Down})
	if err != nil {
		t.Fatalf("second Run(down) error = %v", err)
	}
	if len(again.RolledBack) != 0 {
		t.Errorf("second Run(down) rolled back = %v, want none", again.RolledBack)
	}

	// Re-apply after down succeeds (round trip).
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) after down error = %v", err)
	}

	// Tampered ledger checksum blocks both directions until repaired.
	if _, err := pool.Exec(ctx, `UPDATE collab.schema_version SET checksum = 'tampered' WHERE version = $1`, version); err != nil {
		t.Fatalf("tamper ledger: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("Run(up) with tampered checksum error = %v, want checksum mismatch", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("Run(down) with tampered checksum error = %v, want checksum mismatch", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.schema_version SET checksum = $1 WHERE version = $2`, plan[0].Checksum, version); err != nil {
		t.Fatalf("restore ledger checksum: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down}); err != nil {
		t.Fatalf("Run(down) after restoring checksum error = %v", err)
	}

	// Unknown applied version beyond the local plan is rejected.
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) before prefix test error = %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.schema_version (version, checksum) VALUES ('v99.0001_future', 'future')`); err != nil {
		t.Fatalf("insert future ledger row: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(err.Error(), "applied migrations") {
		t.Errorf("Run(up) with extra applied version error = %v, want applied prefix error", err)
	}
}

func TestV01ConcurrentRunsSerialize(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}

	start := make(chan struct{})
	type outcome struct {
		result Result
		err    error
	}
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := Run(ctx, pool, Options{Direction: Up})
			outcomes <- outcome{result: result, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	totalApplied := 0
	for out := range outcomes {
		if out.err != nil {
			t.Fatalf("concurrent Run(up) error = %v", out.err)
		}
		totalApplied += len(out.result.Applied)
	}
	if totalApplied != len(plan) {
		t.Errorf("total applied across concurrent runs = %d, want %d", totalApplied, len(plan))
	}
	var ledgerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger rows: %v", err)
	}
	if ledgerRows != len(plan) {
		t.Errorf("ledger rows = %d, want %d", ledgerRows, len(plan))
	}
	var versionCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version WHERE version = $1`, plan[0].Version).Scan(&versionCount); err != nil {
		t.Fatalf("check ledger version: %v", err)
	}
	if versionCount != 1 {
		t.Errorf("ledger rows for %q = %d, want 1", plan[0].Version, versionCount)
	}
}

func TestV01DownTargetKeepsCurrent(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	result, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: plan[0].Version})
	if err != nil {
		t.Fatalf("Run(down --to current) error = %v", err)
	}
	if len(result.RolledBack) != len(plan)-1 {
		t.Errorf("down --to base rolled back = %d versions, want %d", len(result.RolledBack), len(plan)-1)
	}
	var ledgerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger rows: %v", err)
	}
	if ledgerRows != 1 {
		t.Errorf("ledger rows after down --to current = %d, want 1", ledgerRows)
	}
	var policyExists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('collab.policy') IS NOT NULL`).Scan(&policyExists); err != nil {
		t.Fatalf("check base table after down --to: %v", err)
	}
	if !policyExists {
		t.Error("down --to base must keep the base table migration applied")
	}
	if _, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.9999_missing"}); err == nil {
		t.Error("down with unknown target must fail")
	}
}

func TestV01ReferenceValidation(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}

	tenantA := uuid.New()
	tenantScope, _ := sharedTenantScope(tenantA)
	workspaceA := uuid.New()
	workspaceScope, _ := sharedWorkspaceScope(tenantA, workspaceA)
	projectA1 := uuid.New()
	projectScope1, _ := sharedProjectScope(tenantA, workspaceA, projectA1)
	projectA2 := uuid.New()
	projectScope2, _ := sharedProjectScope(tenantA, workspaceA, projectA2)
	workspaceB := uuid.New()
	workspaceBScope, _ := sharedWorkspaceScope(tenantA, workspaceB)
	crossWorkspaceProjectScope := testScope{
		Kind:        "project",
		TenantID:    tenantA,
		WorkspaceID: &workspaceB,
		ProjectID:   &projectA1,
		ScopeKey:    projectA1,
	}
	tenantB := uuid.New()
	tenantBScope, _ := sharedTenantScope(tenantB)

	eventTenant, err := insertTestEvent(ctx, pool, tenantScope.scope)
	if err != nil {
		t.Fatalf("seed tenant event: %v", err)
	}
	eventWorkspace, err := insertTestEvent(ctx, pool, workspaceScope.scope)
	if err != nil {
		t.Fatalf("seed workspace event: %v", err)
	}
	eventProject, err := insertTestEvent(ctx, pool, projectScope1.scope)
	if err != nil {
		t.Fatalf("seed project event: %v", err)
	}
	eventWorkspaceB, err := insertTestEvent(ctx, pool, workspaceBScope.scope)
	if err != nil {
		t.Fatalf("seed other workspace event: %v", err)
	}
	eventTenantB, err := insertTestEvent(ctx, pool, tenantBScope.scope)
	if err != nil {
		t.Fatalf("seed tenant B event: %v", err)
	}

	refTables := []string{"outbox", "inbox_event", "notice"}
	tableCount := func(table string) int {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM collab."+table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return count
	}
	insertRef := func(table string, scope testScope, eventID uuid.UUID) error {
		cols, vals := referenceExtras(table, eventID)
		return insertCollabRow(ctx, pool, table, scope, 1, cols, vals)
	}

	// Positive containment: same tenant and child scope covering target scope.
	for _, table := range refTables {
		validRows := []struct {
			name    string
			scope   testScope
			eventID uuid.UUID
		}{
			{"tenant_covers_tenant", tenantScope.scope, eventTenant},
			{"workspace_covers_workspace", workspaceScope.scope, eventWorkspace},
			{"workspace_covers_project", workspaceScope.scope, eventProject},
			{"project_same_workspace_same_project", projectScope1.scope, eventProject},
		}
		for _, row := range validRows {
			if err := insertRef(table, row.scope, row.eventID); err != nil {
				t.Errorf("%s %s should succeed: %v", table, row.name, err)
			}
		}
	}

	// Negative cases: cross-tenant, out-of-bounds scope, dangling target.
	rejectCases := []struct {
		name    string
		scope   testScope
		eventID uuid.UUID
	}{
		{"cross_tenant", tenantBScope.scope, eventTenant},
		{"cross_tenant_child_of_target", tenantScope.scope, eventTenantB},
		{"project_outside_event_project", projectScope2.scope, eventProject},
		{"cross_workspace_same_project", crossWorkspaceProjectScope, eventProject},
		{"workspace_outside_event_workspace", workspaceScope.scope, eventWorkspaceB},
		{"project_cannot_cover_workspace", projectScope1.scope, eventWorkspace},
		{"workspace_cannot_cover_tenant", workspaceScope.scope, eventTenant},
		{"dangling_event", tenantScope.scope, uuid.New()},
	}
	for _, table := range refTables {
		for _, tc := range rejectCases {
			before := tableCount(table)
			err := insertRef(table, tc.scope, tc.eventID)
			assertPgError(t, err, "23503", "")
			if after := tableCount(table); after != before {
				t.Errorf("%s %s failed write left residue: before=%d after=%d", table, tc.name, before, after)
			}
		}
	}

	// A project-scoped reference must match both the event's workspace and
	// project. Updating only workspace_id to another workspace keeps the
	// project_id, still satisfies the scope CHECK, and must be rejected by the
	// trigger for every referencing table while leaving the original row
	// untouched.
	for _, table := range refTables {
		cols, vals := referenceExtras(table, eventProject)
		if err := insertCollabRow(ctx, pool, table, projectScope1.scope, 1, cols, vals); err != nil {
			t.Fatalf("%s seed project reference: %v", table, err)
		}
		var rowID uuid.UUID
		var lookupErr error
		switch table {
		case "outbox":
			lookupErr = pool.QueryRow(ctx, `SELECT id FROM collab.outbox WHERE event_id = $1 AND destination = $2`, eventProject, vals[1]).Scan(&rowID)
		case "inbox_event":
			lookupErr = pool.QueryRow(ctx, `SELECT id FROM collab.inbox_event WHERE event_id = $1 AND consumer = $2`, eventProject, vals[0]).Scan(&rowID)
		case "notice":
			lookupErr = pool.QueryRow(ctx, `SELECT id FROM collab.notice WHERE event_id = $1 AND user_id = $2`, eventProject, vals[1]).Scan(&rowID)
		default:
			t.Fatalf("unexpected reference table %q", table)
		}
		if lookupErr != nil {
			t.Fatalf("%s find seeded project reference: %v", table, lookupErr)
		}
		before := tableCount(table)
		_, err = pool.Exec(ctx, fmt.Sprintf(`UPDATE collab.%s SET workspace_id = $1 WHERE id = $2`, table), workspaceB, rowID)
		assertPgError(t, err, "23503", "")
		if after := tableCount(table); after != before {
			t.Errorf("%s workspace-only update left residue: before=%d after=%d", table, before, after)
		}
		var gotWorkspace, gotProject, gotEventID uuid.UUID
		var gotScope string
		if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT workspace_id, project_id, scope_kind, event_id FROM collab.%s WHERE id = $1`, table), rowID).Scan(&gotWorkspace, &gotProject, &gotScope, &gotEventID); err != nil {
			t.Fatalf("%s read row after rejected workspace update: %v", table, err)
		}
		if gotWorkspace != workspaceA || gotProject != projectA1 || gotScope != "project" || gotEventID != eventProject {
			t.Errorf("%s rejected workspace update changed row: workspace=%s project=%s kind=%s event=%s", table, gotWorkspace, gotProject, gotScope, gotEventID)
		}
	}

	// Updating event_id or changing scope into a nested project is validated
	// the same way, and a rejected update leaves the original row untouched.
	cols, vals := referenceExtras("outbox", eventTenant)
	if err := insertCollabRow(ctx, pool, "outbox", tenantScope.scope, 1, cols, vals); err != nil {
		t.Fatalf("seed updatable outbox: %v", err)
	}
	var outboxID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM collab.outbox WHERE event_id = $1 AND destination = $2`, eventTenant, vals[1]).Scan(&outboxID); err != nil {
		t.Fatalf("find seeded outbox: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE collab.outbox SET event_id = $1 WHERE id = $2`, eventTenantB, outboxID)
	assertPgError(t, err, "23503", "")
	_, err = pool.Exec(ctx, `UPDATE collab.outbox SET scope_kind = 'project', workspace_id = $1, project_id = $2, scope_key = $2 WHERE id = $3`, workspaceA, projectA2, outboxID)
	assertPgError(t, err, "23503", "")
	var gotEvent uuid.UUID
	var gotScope string
	if err := pool.QueryRow(ctx, `SELECT event_id, scope_kind FROM collab.outbox WHERE id = $1`, outboxID).Scan(&gotEvent, &gotScope); err != nil {
		t.Fatalf("read outbox after rejected updates: %v", err)
	}
	if gotEvent != eventTenant || gotScope != "tenant" {
		t.Errorf("rejected update changed row: event=%s scope=%s", gotEvent, gotScope)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET event_id = $1 WHERE id = $2`, eventProject, outboxID); err != nil {
		t.Errorf("tenant outbox should be able to reference project event: %v", err)
	}
}

func TestV01StrictObjectCreationPreservesExistingObjects(t *testing.T) {
	const policyDDL = `
CREATE TABLE collab.policy (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    rev BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    updated_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    action TEXT NOT NULL,
    subject_kind TEXT NOT NULL,
    subject_id UUID NOT NULL,
    effect TEXT NOT NULL,
    CONSTRAINT policy_pkey PRIMARY KEY (id),
    CONSTRAINT policy_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT policy_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT policy_rev_check CHECK (rev >= 1),
    CONSTRAINT policy_effect_check CHECK (effect IN ('allow', 'deny')),
    CONSTRAINT policy_non_empty_check CHECK (btrim(action) <> '' AND btrim(subject_kind) <> '')
);`
	const ledgerDDL = `
CREATE TABLE collab.schema_version (
    version TEXT PRIMARY KEY,
    checksum TEXT NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);`

	t.Run("compatible policy table with data blocks up and is not dropped by down", func(t *testing.T) {
		pool, ctx := newCollabTestPool(t)
		if _, err := pool.Exec(ctx, "CREATE SCHEMA collab"); err != nil {
			t.Fatalf("create collab schema: %v", err)
		}
		if _, err := pool.Exec(ctx, ledgerDDL); err != nil {
			t.Fatalf("create ledger: %v", err)
		}
		if _, err := pool.Exec(ctx, policyDDL); err != nil {
			t.Fatalf("create pre-existing policy: %v", err)
		}
		existingID := uuid.New()
		tenant := uuid.New()
		actor := uuid.New()
		if _, err := pool.Exec(ctx, `
			INSERT INTO collab.policy (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
				rev, created_by, updated_by, created_at, updated_at,
				action, subject_kind, subject_id, effect
			) VALUES ($1,$2,'tenant',NULL,NULL,$2,1,$3,$3,$4,$4,'read','user',$5,'allow')
		`, existingID, tenant, actor, testNow, uuid.New()); err != nil {
			t.Fatalf("seed pre-existing policy row: %v", err)
		}

		policyDefinition := func() string {
			t.Helper()
			var columns, constraints string
			if err := pool.QueryRow(ctx, `
				SELECT COALESCE(string_agg(column_name || ':' || data_type || ':' || is_nullable, ',' ORDER BY ordinal_position), '')
				FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'policy'
			`).Scan(&columns); err != nil {
				t.Fatalf("read policy columns: %v", err)
			}
			if err := pool.QueryRow(ctx, `
				SELECT COALESCE(string_agg(conname || ':' || contype::text || ':' || pg_get_constraintdef(oid), ',' ORDER BY conname), '')
				FROM pg_constraint WHERE conrelid = 'collab.policy'::regclass
			`).Scan(&constraints); err != nil {
				t.Fatalf("read policy constraints: %v", err)
			}
			return columns + "|" + constraints
		}
		rowSnapshot := func() string {
			t.Helper()
			var snapshot string
			if err := pool.QueryRow(ctx, `
				SELECT id::text || '|' || tenant_id::text || '|' || action || '|' || effect
				FROM collab.policy WHERE id = $1
			`, existingID).Scan(&snapshot); err != nil {
				t.Fatalf("read pre-existing policy row: %v", err)
			}
			return snapshot
		}
		definitionBefore := policyDefinition()
		rowBefore := rowSnapshot()

		if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "policy") {
			t.Fatalf("Run(up) with pre-existing policy error = %v, want policy conflict", err)
		}
		var ledgerRows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
			t.Fatalf("count ledger after conflict: %v", err)
		}
		if ledgerRows != 0 {
			t.Errorf("ledger rows after conflict = %d, want 0", ledgerRows)
		}
		if definitionBefore != policyDefinition() {
			t.Error("policy table definition changed after conflict")
		}
		if rowBefore != rowSnapshot() {
			t.Error("pre-existing policy row changed after conflict")
		}
		var extraTables int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM information_schema.tables
			WHERE table_schema = 'collab' AND table_name NOT IN ('schema_version', 'policy')
		`).Scan(&extraTables); err != nil {
			t.Fatalf("count tables after conflict: %v", err)
		}
		if extraTables != 0 {
			t.Errorf("tables created despite conflict = %d, want 0", extraTables)
		}

		result, err := Run(ctx, pool, Options{Direction: Down})
		if err != nil {
			t.Fatalf("Run(down) with empty ledger error = %v", err)
		}
		if len(result.RolledBack) != 0 {
			t.Errorf("Run(down) rolled back = %v, want none", result.RolledBack)
		}
		if definitionBefore != policyDefinition() || rowBefore != rowSnapshot() {
			t.Error("down with empty ledger touched pre-existing policy")
		}
	})

	t.Run("pre-existing function blocks up and keeps its definition", func(t *testing.T) {
		pool, ctx := newCollabTestPool(t)
		if _, err := pool.Exec(ctx, "CREATE SCHEMA collab"); err != nil {
			t.Fatalf("create collab schema: %v", err)
		}
		if _, err := pool.Exec(ctx, ledgerDDL); err != nil {
			t.Fatalf("create ledger: %v", err)
		}
		if _, err := pool.Exec(ctx, `CREATE FUNCTION collab.event_append_only() RETURNS integer LANGUAGE sql AS 'SELECT 42'`); err != nil {
			t.Fatalf("create pre-existing function: %v", err)
		}
		var definitionBefore string
		if err := pool.QueryRow(ctx, `SELECT pg_get_functiondef('collab.event_append_only()'::regprocedure)`).Scan(&definitionBefore); err != nil {
			t.Fatalf("read function definition: %v", err)
		}
		if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(err.Error(), "event_append_only") {
			t.Fatalf("Run(up) with pre-existing function error = %v, want function conflict", err)
		}
		var definitionAfter string
		if err := pool.QueryRow(ctx, `SELECT pg_get_functiondef('collab.event_append_only()'::regprocedure)`).Scan(&definitionAfter); err != nil {
			t.Fatalf("re-read function definition: %v", err)
		}
		if definitionAfter != definitionBefore {
			t.Error("pre-existing function definition changed after conflict")
		}
		var ledgerRows, baseTables int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
			t.Fatalf("count ledger after function conflict: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM information_schema.tables
			WHERE table_schema = 'collab' AND table_name <> 'schema_version'
		`).Scan(&baseTables); err != nil {
			t.Fatalf("count tables after function conflict: %v", err)
		}
		if ledgerRows != 0 || baseTables != 0 {
			t.Errorf("after function conflict ledgerRows=%d baseTables=%d, want 0/0", ledgerRows, baseTables)
		}
	})

	t.Run("foreign schema without ledger is not adopted", func(t *testing.T) {
		pool, ctx := newCollabTestPool(t)
		if _, err := pool.Exec(ctx, "CREATE SCHEMA collab"); err != nil {
			t.Fatalf("create collab schema: %v", err)
		}
		if _, err := pool.Exec(ctx, policyDDL); err != nil {
			t.Fatalf("create foreign policy: %v", err)
		}
		if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(err.Error(), "refusing to adopt") {
			t.Fatalf("Run(up) with foreign schema error = %v, want refusing to adopt", err)
		}
		var ledgerExists, policyExists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('collab.schema_version') IS NOT NULL`).Scan(&ledgerExists); err != nil {
			t.Fatalf("check ledger after refused adopt: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT to_regclass('collab.policy') IS NOT NULL`).Scan(&policyExists); err != nil {
			t.Fatalf("check policy after refused adopt: %v", err)
		}
		if ledgerExists || !policyExists {
			t.Errorf("foreign schema state ledgerExists=%v policyExists=%v, want false/true", ledgerExists, policyExists)
		}
	})
}

func testConcurrentIndexFS() fstest.MapFS {
	return fstest.MapFS{
		"v01/0001_test_table.up.sql": {Data: []byte(`
CREATE TABLE collab.index_test (
    id UUID PRIMARY KEY,
    value INTEGER NOT NULL,
    value2 INTEGER NOT NULL
);`)},
		"v01/0001_test_table.down.sql":      {Data: []byte("DROP TABLE collab.index_test;")},
		"v01/0002_test_value_idx.up.sql":    {Data: []byte("-- single statement\nCREATE UNIQUE INDEX CONCURRENTLY index_test_value_idx ON collab.index_test (value);")},
		"v01/0002_test_value_idx.down.sql":  {Data: []byte("DROP INDEX CONCURRENTLY IF EXISTS collab.index_test_value_idx;")},
		"v01/0003_test_value2_idx.up.sql":   {Data: []byte("-- single statement\nCREATE UNIQUE INDEX CONCURRENTLY index_test_value2_idx ON collab.index_test (value2);")},
		"v01/0003_test_value2_idx.down.sql": {Data: []byte("DROP INDEX CONCURRENTLY IF EXISTS collab.index_test_value2_idx;")},
	}
}

func TestV01ConcurrentIndexFailureCleanupAndRetry(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	fsys := testConcurrentIndexFS()
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0001_test_table", FS: fsys}); err != nil {
		t.Fatalf("apply base table migration: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.index_test (id, value, value2)
		VALUES ($1, 1, 10), ($2, 1, 20)
	`, uuid.New(), uuid.New()); err != nil {
		t.Fatalf("seed duplicate values: %v", err)
	}

	// A failed concurrent unique build leaves an INVALID index. The runner
	// cleans its own invalid leftover and does not record the version.
	if _, err := Run(ctx, pool, Options{Direction: Up, FS: fsys}); err == nil {
		t.Fatal("Run(up) with duplicate values must fail")
	}
	var ledgerRows, relationCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger after failed index: %v", err)
	}
	if ledgerRows != 1 {
		t.Errorf("ledger rows after failed index = %d, want 1", ledgerRows)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname = 'index_test_value_idx'`).Scan(&relationCount); err != nil {
		t.Fatalf("check index relation after failed build: %v", err)
	}
	if relationCount != 0 {
		t.Errorf("index relation after failed build = %d, want 0 (invalid leftover cleaned)", relationCount)
	}

	// Clean the duplicate and leave an invalid index from an interrupted
	// concurrent build for the next migration; retry must clean it first.
	if _, err := pool.Exec(ctx, `DELETE FROM collab.index_test WHERE value = 1 AND value2 = 20`); err != nil {
		t.Fatalf("delete duplicate row: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.index_test (id, value, value2) VALUES ($1, 2, 10)`, uuid.New()); err != nil {
		t.Fatalf("seed second duplicate value2: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE UNIQUE INDEX CONCURRENTLY index_test_value2_idx ON collab.index_test (value2)`); err == nil {
		t.Fatal("direct duplicate unique index build must fail")
	}
	var invalidLeftover bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_class c
			JOIN pg_index i ON i.indexrelid = c.oid
			WHERE c.relname = 'index_test_value2_idx' AND NOT i.indisvalid
		)
	`).Scan(&invalidLeftover); err != nil {
		t.Fatalf("check invalid leftover: %v", err)
	}
	if !invalidLeftover {
		t.Fatal("expected an INVALID index leftover before retry")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM collab.index_test WHERE value = 2 AND value2 = 10`); err != nil {
		t.Fatalf("delete second duplicate row: %v", err)
	}

	result, err := Run(ctx, pool, Options{Direction: Up, FS: fsys})
	if err != nil {
		t.Fatalf("retry Run(up) error = %v", err)
	}
	if len(result.Applied) != 2 || result.Applied[0] != "v01.0002_test_value_idx" || result.Applied[1] != "v01.0003_test_value2_idx" {
		t.Fatalf("retry applied = %v, want both index migrations", result.Applied)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger after retry: %v", err)
	}
	if ledgerRows != 3 {
		t.Errorf("ledger rows after retry = %d, want 3", ledgerRows)
	}
	var validIndexes int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_class c
		JOIN pg_index i ON i.indexrelid = c.oid
		WHERE c.relname IN ('index_test_value_idx', 'index_test_value2_idx') AND i.indisvalid
	`).Scan(&validIndexes); err != nil {
		t.Fatalf("count valid indexes after retry: %v", err)
	}
	if validIndexes != 2 {
		t.Errorf("valid indexes after retry = %d, want 2", validIndexes)
	}

	down, err := Run(ctx, pool, Options{Direction: Down, FS: fsys})
	if err != nil {
		t.Fatalf("Run(down) custom plan error = %v", err)
	}
	if len(down.RolledBack) != 3 || down.RolledBack[0] != "v01.0003_test_value2_idx" || down.RolledBack[2] != "v01.0001_test_table" {
		t.Errorf("down rolled back = %v, want all three in reverse order", down.RolledBack)
	}
}

func TestV01ConcurrentIndexConflictsPreserveExistingObjects(t *testing.T) {
	t.Run("valid same-name index with missing ledger row", func(t *testing.T) {
		pool, ctx := newCollabTestPool(t)
		fsys := testConcurrentIndexFS()
		if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0001_test_table", FS: fsys}); err != nil {
			t.Fatalf("apply base table migration: %v", err)
		}
		// Model a process exit after CREATE INDEX CONCURRENTLY succeeded but
		// before recordLedger committed: the expected index is valid and the
		// ledger row is absent. The runner must neither adopt nor drop it by
		// name, so the first and every later rerun report the name conflict
		// until an operator reconciles ledger and index ownership manually.
		if _, err := pool.Exec(ctx, `CREATE UNIQUE INDEX CONCURRENTLY index_test_value_idx ON collab.index_test (value)`); err != nil {
			t.Fatalf("create pre-existing valid index: %v", err)
		}
		var definitionBefore string
		if err := pool.QueryRow(ctx, `SELECT pg_get_indexdef('collab.index_test_value_idx'::regclass)`).Scan(&definitionBefore); err != nil {
			t.Fatalf("read existing index definition: %v", err)
		}
		for attempt := 1; attempt <= 2; attempt++ {
			_, err := Run(ctx, pool, Options{Direction: Up, FS: fsys})
			if err == nil {
				t.Fatalf("Run(up) attempt %d with pre-existing same-name index must fail", attempt)
			}
			if !strings.Contains(err.Error(), "index_test_value_idx") || !strings.Contains(strings.ToLower(err.Error()), "already exists") {
				t.Errorf("Run(up) attempt %d error = %v, want name conflict for index_test_value_idx", attempt, err)
			}
			var definitionAfter string
			var ledgerRows, appliedRows int
			var indexValid bool
			if err := pool.QueryRow(ctx, `SELECT pg_get_indexdef('collab.index_test_value_idx'::regclass)`).Scan(&definitionAfter); err != nil {
				t.Fatalf("attempt %d re-read existing index definition: %v", attempt, err)
			}
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
				t.Fatalf("attempt %d count ledger after index conflict: %v", attempt, err)
			}
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version WHERE version = $1`, "v01.0002_test_value_idx").Scan(&appliedRows); err != nil {
				t.Fatalf("attempt %d count applied index migration: %v", attempt, err)
			}
			if err := pool.QueryRow(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = 'collab.index_test_value_idx'::regclass`).Scan(&indexValid); err != nil {
				t.Fatalf("attempt %d read index validity: %v", attempt, err)
			}
			if definitionAfter != definitionBefore {
				t.Errorf("attempt %d changed pre-existing index definition", attempt)
			}
			if ledgerRows != 1 || appliedRows != 0 {
				t.Errorf("attempt %d ledger rows=%d applied index rows=%d, want 1/0", attempt, ledgerRows, appliedRows)
			}
			if !indexValid {
				t.Errorf("attempt %d pre-existing valid index is no longer valid", attempt)
			}
		}
	})
	t.Run("non-index relation with same name", func(t *testing.T) {
		pool, ctx := newCollabTestPool(t)
		fsys := testConcurrentIndexFS()
		if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0001_test_table", FS: fsys}); err != nil {
			t.Fatalf("apply base table migration: %v", err)
		}
		if _, err := pool.Exec(ctx, `CREATE TABLE collab.index_test_value_idx (id INTEGER PRIMARY KEY)`); err != nil {
			t.Fatalf("create pre-existing same-name table: %v", err)
		}
		if _, err := Run(ctx, pool, Options{Direction: Up, FS: fsys}); err == nil || !strings.Contains(err.Error(), "not an index") {
			t.Fatalf("Run(up) with non-index relation error = %v, want not an index", err)
		}
		var stillExists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('collab.index_test_value_idx') IS NOT NULL`).Scan(&stillExists); err != nil {
			t.Fatalf("check existing relation: %v", err)
		}
		if !stillExists {
			t.Error("pre-existing non-index relation was removed after conflict")
		}
	})
}

// --- test helpers ---

type columnSpec struct {
	dataType string
	nullable string
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func V01TableNamesForTest() []string {
	return []string{"policy", "request_key", "import_map", "event", "outbox", "inbox_event", "projection", "relation", "notice", "org", "org_member", "binding", "nomination", "handover", "recipient", "iteration", "iteration_requirement", "release", "release_content", "sync_record", "execution_iteration_projection", "execution_release_projection", "gate", "vote"}
}

func collabTableNamesForTest() []string {
	return append(V01TableNamesForTest(), "template", "requirement", "note", "attachment", "review", "baseline", "change_req", "epic", "solution", "story", "work_link", "evidence", "merge_back", "acceptance", "split_batch", "split_node", "split_attempt", "split_receipt", "split_origin", "split_policy", "split_progress")
}

func expectedCollabColumns() map[string]map[string]columnSpec {
	common := map[string]columnSpec{
		"id":           {"uuid", "NO"},
		"tenant_id":    {"uuid", "NO"},
		"scope_kind":   {"text", "NO"},
		"workspace_id": {"uuid", "YES"},
		"project_id":   {"uuid", "YES"},
		"scope_key":    {"uuid", "NO"},
		"rev":          {"bigint", "NO"},
		"created_by":   {"uuid", "NO"},
		"updated_by":   {"uuid", "NO"},
		"created_at":   {"timestamp with time zone", "NO"},
		"updated_at":   {"timestamp with time zone", "NO"},
	}
	specific := map[string]map[string]columnSpec{
		"schema_version": {
			"version":    {"text", "NO"},
			"checksum":   {"text", "NO"},
			"applied_at": {"timestamp with time zone", "NO"},
		},
		"policy": {
			"action":       {"text", "NO"},
			"subject_kind": {"text", "NO"},
			"subject_id":   {"text", "NO"},
			"effect":       {"text", "NO"},
		},
		"request_key": {
			"actor":  {"uuid", "NO"},
			"key":    {"text", "NO"},
			"hash":   {"text", "NO"},
			"result": {"jsonb", "NO"},
		},
		"import_map": {
			"source": {"text", "NO"},
			"old_id": {"text", "NO"},
			"new_id": {"uuid", "NO"},
			"batch":  {"text", "NO"},
		},
		"event": {
			"trace_id": {"text", "NO"},
			"stream":   {"text", "NO"},
			"seq":      {"bigint", "NO"},
			"type":     {"text", "NO"},
			"actor":    {"jsonb", "NO"},
			"source":   {"text", "NO"},
			"refs":     {"jsonb", "NO"},
			"at":       {"timestamp with time zone", "NO"},
			"payload":  {"jsonb", "NO"},
		},
		"outbox": {
			"event_id":    {"uuid", "NO"},
			"destination": {"text", "NO"},
			"attempt":     {"integer", "NO"},
			"next_at":     {"timestamp with time zone", "NO"},
			"lease":       {"timestamp with time zone", "YES"},
			"status":      {"text", "NO"},
		},
		"inbox_event": {
			"consumer": {"text", "NO"},
			"event_id": {"uuid", "NO"},
		},
		"projection": {
			"source":   {"text", "NO"},
			"id_ref":   {"uuid", "NO"},
			"last_seq": {"bigint", "NO"},
			"data":     {"jsonb", "NO"},
		},
		"relation": {
			"src_kind":   {"text", "NO"},
			"src_id":     {"uuid", "NO"},
			"dst_kind":   {"text", "NO"},
			"dst_id":     {"uuid", "NO"},
			"kind":       {"text", "NO"},
			"valid_from": {"timestamp with time zone", "NO"},
			"valid_to":   {"timestamp with time zone", "YES"},
		},
		"notice": {
			"event_id": {"uuid", "NO"},
			"user_id":  {"uuid", "NO"},
			"read_at":  {"timestamp with time zone", "YES"},
		},
		"template": {
			"type":                     {"text", "NO"},
			"name":                     {"text", "NO"},
			"version":                  {"bigint", "NO"},
			"state":                    {"text", "NO"},
			"fields_json":              {"jsonb", "NO"},
			"states_json":              {"jsonb", "NO"},
			"edges_json":               {"jsonb", "NO"},
			"gates_json":               {"jsonb", "NO"},
			"acceptances_json":         {"jsonb", "NO"},
			"story_state_linkage_json": {"jsonb", "NO"},
		},
		"requirement": {
			"type":             {"text", "NO"},
			"template_id":      {"uuid", "NO"},
			"template_version": {"bigint", "NO"},
			"template_rev":     {"bigint", "NO"},
			"title":            {"text", "NO"},
			"owner":            {"uuid", "YES"},
			"priority":         {"text", "YES"},
			"values_json":      {"jsonb", "NO"},
			"roles_json":       {"jsonb", "NO"},
			"state":            {"text", "NO"},
			"handover_lock_id": {"uuid", "YES"},
			"archived_at":      {"timestamp with time zone", "YES"},
			"archived_by":      {"uuid", "YES"},
			"current_baseline": {"uuid", "YES"},
		},
		"baseline": {
			"requirement_id":       {"uuid", "NO"},
			"no":                   {"bigint", "YES"},
			"state":                {"text", "NO"},
			"title":                {"text", "NO"},
			"snapshot":             {"jsonb", "NO"},
			"target":               {"text", "NO"},
			"proof":                {"jsonb", "NO"},
			"acceptance_refs_json": {"jsonb", "NO"},
			"source_change_id":     {"uuid", "YES"},
			"source_baseline_id":   {"uuid", "YES"},
			"confirmed_by":         {"uuid", "YES"},
			"confirmed_at":         {"timestamp with time zone", "YES"},
		},
		"change_req": {
			"requirement_id": {"uuid", "NO"},
			"from_id":        {"uuid", "NO"},
			"to_id":          {"uuid", "YES"},
			"kind":           {"text", "NO"},
			"reason":         {"text", "NO"},
			"delta":          {"jsonb", "NO"},
			"impact":         {"jsonb", "NO"},
			"state":          {"text", "NO"},
			"decided_by":     {"uuid", "YES"},
			"decided_at":     {"timestamp with time zone", "YES"},
			"decision_proof": {"jsonb", "NO"},
			"archived_at":    {"timestamp with time zone", "YES"},
			"archived_by":    {"uuid", "YES"},
		},
		"note": {
			"requirement_id": {"uuid", "NO"},
			"kind":           {"text", "NO"},
			"body":           {"text", "NO"},
			"file_refs_json": {"jsonb", "NO"},
			"archived_at":    {"timestamp with time zone", "YES"},
			"archived_by":    {"uuid", "YES"},
		},
		"attachment": {
			"requirement_id": {"uuid", "NO"},
			"note_id":        {"uuid", "YES"},
			"filename":       {"text", "NO"},
			"content_type":   {"text", "NO"},
			"size_bytes":     {"bigint", "NO"},
			"sha256":         {"text", "NO"},
			"content":        {"bytea", "NO"},
		},
		"review": {
			"requirement_id": {"uuid", "NO"},
			"result":         {"text", "NO"},
			"opinion":        {"text", "NO"},
			"reviewer_id":    {"uuid", "NO"},
			"reviewer_type":  {"text", "NO"},
		},
		"org": {
			"name":  {"text", "NO"},
			"state": {"text", "NO"},
		},
		"org_member": {
			"org_id":     {"uuid", "NO"},
			"user_id":    {"uuid", "NO"},
			"role":       {"text", "NO"},
			"rank":       {"integer", "NO"},
			"is_primary": {"boolean", "NO"},
		},
		"binding": {
			"org_id": {"uuid", "NO"},
			"role":   {"text", "NO"},
			"mode":   {"text", "NO"},
			"state":  {"text", "NO"},
		},
		"nomination": {
			"req_id":   {"uuid", "NO"},
			"role":     {"text", "NO"},
			"user_id":  {"uuid", "NO"},
			"state":    {"text", "NO"},
			"position": {"integer", "NO"},
		},
		"handover": {
			"created_by_kind":  {"text", "NO"},
			"subject_kind":     {"text", "NO"},
			"subject_id":       {"uuid", "NO"},
			"from_state":       {"text", "NO"},
			"to_state":         {"text", "NO"},
			"status":           {"text", "NO"},
			"comment":          {"text", "NO"},
			"candidate_json":   {"jsonb", "NO"},
			"close_reason":     {"text", "NO"},
			"accepted_at":      {"timestamp with time zone", "YES"},
			"closed_at":        {"timestamp with time zone", "YES"},
			"remind_count":     {"integer", "NO"},
			"last_reminded_at": {"timestamp with time zone", "YES"},
		},
		"recipient": {
			"handover_id": {"uuid", "NO"},
			"kind":        {"text", "NO"},
			"id_ref":      {"uuid", "NO"},
			"decision":    {"text", "NO"},
			"reason":      {"text", "NO"},
			"decided_at":  {"timestamp with time zone", "YES"},
			"position":    {"integer", "NO"},
		},
		"sync_record": {
			"event_id":        {"uuid", "NO"},
			"object_type":     {"text", "NO"},
			"object_id":       {"uuid", "NO"},
			"event_type":      {"text", "NO"},
			"source_version":  {"bigint", "NO"},
			"status":          {"text", "NO"},
			"attempt":         {"integer", "NO"},
			"attempt_offset":  {"integer", "NO"},
			"last_error":      {"text", "YES"},
			"blocked_on":      {"uuid", "YES"},
			"retry_reason":    {"text", "YES"},
			"retried_by":      {"uuid", "YES"},
			"retried_at":      {"timestamp with time zone", "YES"},
			"scheduled_at":    {"timestamp with time zone", "NO"},
			"last_attempt_at": {"timestamp with time zone", "YES"},
			"synced_at":       {"timestamp with time zone", "YES"},
		},
		"execution_iteration_projection": {
			"name":                    {"text", "NO"},
			"goal":                    {"text", "NO"},
			"requirement_ids":         {"jsonb", "NO"},
			"start_at":                {"timestamp with time zone", "NO"},
			"end_at":                  {"timestamp with time zone", "NO"},
			"state":                   {"text", "NO"},
			"source_version":          {"bigint", "NO"},
			"source_updated_at":       {"timestamp with time zone", "NO"},
			"archived_at":             {"timestamp with time zone", "YES"},
			"sync_status":             {"text", "NO"},
			"applied_source_version":  {"bigint", "NO"},
			"applied_seq":             {"bigint", "NO"},
			"observed_source_version": {"bigint", "NO"},
			"stale_reason":            {"text", "YES"},
			"pending_event_id":        {"uuid", "YES"},
			"local":                   {"jsonb", "NO"},
		},
		"execution_release_projection": {
			"number":                  {"text", "NO"},
			"name":                    {"text", "NO"},
			"kind":                    {"text", "NO"},
			"parent_id":               {"uuid", "YES"},
			"main_branch":             {"text", "NO"},
			"target_branch":           {"text", "NO"},
			"must_merge":              {"boolean", "NO"},
			"content":                 {"jsonb", "NO"},
			"state":                   {"text", "NO"},
			"published_at":            {"timestamp with time zone", "YES"},
			"closed_at":               {"timestamp with time zone", "YES"},
			"source_version":          {"bigint", "NO"},
			"source_updated_at":       {"timestamp with time zone", "NO"},
			"archived_at":             {"timestamp with time zone", "YES"},
			"sync_status":             {"text", "NO"},
			"applied_source_version":  {"bigint", "NO"},
			"applied_seq":             {"bigint", "NO"},
			"observed_source_version": {"bigint", "NO"},
			"stale_reason":            {"text", "YES"},
			"pending_event_id":        {"uuid", "YES"},
			"local":                   {"jsonb", "NO"},
		},
		"iteration": {
			"name":           {"text", "NO"},
			"goal":           {"text", "NO"},
			"start_at":       {"timestamp with time zone", "NO"},
			"end_at":         {"timestamp with time zone", "NO"},
			"state":          {"text", "NO"},
			"source_version": {"bigint", "NO"},
			"sync_status":    {"text", "NO"},
			"sync_event_id":  {"uuid", "YES"},
			"synced_at":      {"timestamp with time zone", "YES"},
			"archived_at":    {"timestamp with time zone", "YES"},
		},
		"iteration_requirement": {
			"iteration_id":   {"uuid", "NO"},
			"requirement_id": {"uuid", "NO"},
			"position":       {"integer", "NO"},
		},
		"release": {
			"number":            {"text", "NO"},
			"name":              {"text", "NO"},
			"kind":              {"text", "NO"},
			"parent_id":         {"uuid", "YES"},
			"main_branch":       {"text", "NO"},
			"target_branch":     {"text", "NO"},
			"must_merge":        {"boolean", "NO"},
			"state":             {"text", "NO"},
			"published_at":      {"timestamp with time zone", "YES"},
			"closed_at":         {"timestamp with time zone", "YES"},
			"merge_back_status": {"text", "NO"},
			"source_version":    {"bigint", "NO"},
			"sync_status":       {"text", "NO"},
			"sync_event_id":     {"uuid", "YES"},
			"synced_at":         {"timestamp with time zone", "YES"},
			"archived_at":       {"timestamp with time zone", "YES"},
		},
		"release_content": {
			"release_id": {"uuid", "NO"},
			"kind":       {"text", "NO"},
			"ref_id":     {"uuid", "NO"},
			"position":   {"integer", "NO"},
		},
		"epic": {
			"code":           {"text", "NO"},
			"title":          {"text", "NO"},
			"state":          {"text", "NO"},
			"baseline_id":    {"uuid", "NO"},
			"requirement_id": {"uuid", "NO"},
			"owner_id":       {"uuid", "YES"},
			"followers_json": {"jsonb", "NO"},
			"progress":       {"integer", "NO"},
			"archived_at":    {"timestamp with time zone", "YES"},
			"archived_by":    {"uuid", "YES"},
		},
		"solution": {
			"epic_id":           {"uuid", "NO"},
			"type":              {"text", "NO"},
			"no":                {"text", "NO"},
			"tag":               {"text", "NO"},
			"reason":            {"text", "NO"},
			"file_id":           {"uuid", "YES"},
			"active":            {"boolean", "NO"},
			"activated_by":      {"uuid", "YES"},
			"activated_at":      {"timestamp with time zone", "YES"},
			"activation_reason": {"text", "NO"},
			"archived_at":       {"timestamp with time zone", "YES"},
			"archived_by":       {"uuid", "YES"},
		},
		"story": {
			"epic_id":                {"uuid", "NO"},
			"type":                   {"text", "NO"},
			"title":                  {"text", "NO"},
			"state":                  {"text", "NO"},
			"owner_type":             {"text", "YES"},
			"owner_id":               {"uuid", "YES"},
			"followers_json":         {"jsonb", "NO"},
			"solution_refs_json":     {"jsonb", "NO"},
			"baseline_id":            {"uuid", "YES"},
			"progress":               {"integer", "NO"},
			"archived_at":            {"timestamp with time zone", "YES"},
			"archived_by":            {"uuid", "YES"},
			"description":            {"text", "NO"},
			"criteria_json":          {"jsonb", "NO"},
			"custom_json":            {"jsonb", "NO"},
			"state_linkage_json":     {"jsonb", "NO"},
			"dispatch_assignee_type": {"text", "YES"},
			"dispatch_assignee_id":   {"uuid", "YES"},
			"dispatch_stage":         {"text", "NO"},
			"dispatched_by":          {"uuid", "YES"},
			"dispatched_at":          {"timestamp with time zone", "YES"},
		},
		"work_link": {
			"story_id":     {"uuid", "NO"},
			"issue_id":     {"uuid", "YES"},
			"iteration_id": {"uuid", "YES"},
			"release_id":   {"uuid", "YES"},
			"is_primary":   {"boolean", "NO"},
		},
		"gate": {
			"subject_kind":            {"text", "NO"},
			"subject_id":              {"uuid", "NO"},
			"stage":                   {"text", "NO"},
			"round":                   {"integer", "NO"},
			"template_id":             {"uuid", "NO"},
			"template_version":        {"bigint", "NO"},
			"template_rev":            {"bigint", "NO"},
			"status":                  {"text", "NO"},
			"source":                  {"text", "NO"},
			"basis":                   {"text", "NO"},
			"created_by_kind":         {"text", "NO"},
			"submitted_by_user":       {"uuid", "YES"},
			"snapshot":                {"jsonb", "NO"},
			"roster":                  {"jsonb", "NO"},
			"proof":                   {"jsonb", "NO"},
			"return_to":               {"text", "NO"},
			"returned_stage":          {"text", "NO"},
			"next_executable_stage":   {"text", "NO"},
			"outcome_reason":          {"text", "NO"},
			"decided_by":              {"uuid", "YES"},
			"decided_at":              {"timestamp with time zone", "YES"},
			"previous_gate_id":        {"uuid", "YES"},
			"actual_executor_user_id": {"uuid", "YES"},
		},
		"vote": {
			"gate_id":              {"uuid", "NO"},
			"user_id":              {"uuid", "NO"},
			"round":                {"integer", "NO"},
			"result":               {"text", "NO"},
			"reason":               {"text", "NO"},
			"proof":                {"jsonb", "NO"},
			"separation_of_duties": {"boolean", "NO"},
			"sod_override":         {"boolean", "NO"},
			"sod_override_basis":   {"text", "NO"},
		},
		"evidence": {
			"story_id":      {"uuid", "NO"},
			"link_id":       {"uuid", "YES"},
			"issue_id":      {"uuid", "YES"},
			"run_id":        {"uuid", "YES"},
			"pr_id":         {"uuid", "YES"},
			"test_ref":      {"text", "NO"},
			"delivery_note": {"text", "NO"},
			"dedupe_key":    {"text", "NO"},
		},
		"merge_back": {
			"release_id":    {"uuid", "NO"},
			"source_branch": {"text", "NO"},
			"target_branch": {"text", "NO"},
			"commit_sha":    {"text", "YES"},
			"pr_id":         {"uuid", "YES"},
			"status":        {"text", "NO"},
			"proof_json":    {"jsonb", "YES"},
		},
		"split_batch": {
			"actor":            {"uuid", "NO"},
			"source_kind":      {"text", "NO"},
			"source_id":        {"uuid", "NO"},
			"source_rev":       {"bigint", "NO"},
			"baseline_id":      {"uuid", "NO"},
			"template_rev":     {"bigint", "NO"},
			"snapshot_hash":    {"text", "NO"},
			"steps":            {"jsonb", "NO"},
			"status":           {"text", "NO"},
			"tree_hash":        {"text", "NO"},
			"include_children": {"boolean", "NO"},
			"confirmed_by":     {"uuid", "YES"},
			"confirmed_at":     {"timestamp with time zone", "YES"},
			"result":           {"jsonb", "YES"},
			"executor":         {"text", "NO"},
			"generation":       {"bigint", "NO"},
		},
		"split_node": {
			"batch_id":        {"uuid", "NO"},
			"local_id":        {"text", "NO"},
			"parent_local_id": {"text", "YES"},
			"kind":            {"text", "NO"},
			"fields":          {"jsonb", "NO"},
			"reason":          {"text", "NO"},
			"origin":          {"text", "NO"},
			"attempt_id":      {"uuid", "YES"},
			"edited":          {"boolean", "NO"},
			"original_fields": {"jsonb", "NO"},
			"diff":            {"jsonb", "NO"},
			"target_id":       {"uuid", "YES"},
		},
		"split_attempt": {
			"batch_id":        {"uuid", "NO"},
			"step":            {"text", "NO"},
			"attempt":         {"integer", "NO"},
			"agent_id":        {"uuid", "NO"},
			"task_id":         {"uuid", "YES"},
			"run_id":          {"uuid", "YES"},
			"input_hash":      {"text", "NO"},
			"output_hash":     {"text", "NO"},
			"status":          {"text", "NO"},
			"deadline":        {"timestamp with time zone", "NO"},
			"error_code":      {"text", "NO"},
			"executor":        {"text", "NO"},
			"profile_id":      {"text", "YES"},
			"generation":      {"bigint", "NO"},
			"model":           {"text", "NO"},
			"template_digest": {"text", "NO"},
			"policy_rev":      {"bigint", "NO"},
			"call_id":         {"uuid", "YES"},
		},
		"split_receipt": {
			"actor":        {"uuid", "NO"},
			"operation":    {"text", "NO"},
			"key":          {"text", "NO"},
			"request_hash": {"text", "NO"},
			"batch_id":     {"uuid", "YES"},
			"response":     {"jsonb", "NO"},
		},
		"split_origin": {
			"parent_kind": {"text", "NO"},
			"parent_id":   {"uuid", "NO"},
			"baseline_id": {"uuid", "NO"},
			"kind":        {"text", "NO"},
			"fingerprint": {"text", "NO"},
			"target_id":   {"uuid", "NO"},
			"batch_id":    {"uuid", "NO"},
			"local_id":    {"text", "NO"},
		},
		"split_policy": {
			"template_id": {"uuid", "NO"},
			"config":      {"jsonb", "NO"},
		},
		"split_progress": {
			"kind":         {"text", "NO"},
			"subject_id":   {"uuid", "NO"},
			"baseline_id":  {"uuid", "NO"},
			"value":        {"text", "NO"},
			"source_event": {"uuid", "YES"},
			"policy_rev":   {"bigint", "NO"},
		},
		"split_llm_config": {
			"name":       {"text", "NO"},
			"enabled":    {"boolean", "NO"},
			"generation": {"bigint", "NO"},
			"digest":     {"text", "NO"},
			"rev":        {"bigint", "NO"},
			"created_at": {"timestamp with time zone", "NO"},
			"updated_at": {"timestamp with time zone", "NO"},
		},
		"acceptance": {
			"subject_kind":           {"text", "NO"},
			"subject_id":             {"uuid", "NO"},
			"key":                    {"text", "NO"},
			"name":                   {"text", "NO"},
			"kind":                   {"text", "NO"},
			"round":                  {"integer", "NO"},
			"template_id":            {"uuid", "NO"},
			"template_version":       {"bigint", "NO"},
			"template_rev":           {"bigint", "NO"},
			"status":                 {"text", "NO"},
			"source":                 {"text", "NO"},
			"assignee":               {"uuid", "YES"},
			"assignees":              {"jsonb", "NO"},
			"roles":                  {"jsonb", "NO"},
			"criteria":               {"text", "NO"},
			"evidence_required":      {"boolean", "NO"},
			"proof":                  {"jsonb", "NO"},
			"return_to":              {"text", "NO"},
			"reason":                 {"text", "NO"},
			"decided_by":             {"uuid", "YES"},
			"decided_at":             {"timestamp with time zone", "YES"},
			"baseline_id":            {"uuid", "YES"},
			"baseline_no":            {"bigint", "YES"},
			"previous_acceptance_id": {"uuid", "YES"},
			"created_by_kind":        {"text", "NO"},
		},
	}
	out := map[string]map[string]columnSpec{
		"schema_version":   specific["schema_version"],
		"split_llm_config": specific["split_llm_config"],
	}
	for _, table := range collabTableNamesForTest() {
		cols := map[string]columnSpec{}
		for name, spec := range common {
			cols[name] = spec
		}
		for name, spec := range specific[table] {
			cols[name] = spec
		}
		out[table] = cols
	}
	return out
}

func loadCollabColumns(ctx context.Context, pool *pgxpool.Pool) (map[string]map[string]columnSpec, error) {
	rows, err := pool.Query(ctx, `SELECT table_name, column_name, data_type, is_nullable FROM information_schema.columns WHERE table_schema = 'collab'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]columnSpec{}
	for rows.Next() {
		var table, column, dataType, nullable string
		if err := rows.Scan(&table, &column, &dataType, &nullable); err != nil {
			return nil, err
		}
		if out[table] == nil {
			out[table] = map[string]columnSpec{}
		}
		out[table][column] = columnSpec{dataType: dataType, nullable: nullable}
	}
	return out, rows.Err()
}

func assertPgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL error SQLSTATE %s, got nil", code)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != code {
		t.Fatalf("SQLSTATE = %s, want %s (message: %s)", pgErr.Code, code, pgErr.Message)
	}
	if constraint != "" && pgErr.ConstraintName != constraint {
		t.Errorf("constraint = %q, want %q (message: %s)", pgErr.ConstraintName, constraint, pgErr.Message)
	}
}

// Small local scope mirror so the integration test does not depend on the
// shared package's Go types when constructing intentionally malformed rows.
type testScope struct {
	Kind        string
	TenantID    uuid.UUID
	WorkspaceID *uuid.UUID
	ProjectID   *uuid.UUID
	ScopeKey    uuid.UUID
}

type scopeForTest struct {
	scope testScope
}

func sharedTenantScope(tenant uuid.UUID) (scopeForTest, error) {
	return scopeForTest{scope: testScope{Kind: "tenant", TenantID: tenant, ScopeKey: tenant}}, nil
}

func sharedWorkspaceScope(tenant, workspace uuid.UUID) (scopeForTest, error) {
	return scopeForTest{scope: testScope{Kind: "workspace", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: workspace}}, nil
}

func sharedProjectScope(tenant, workspace, project uuid.UUID) (scopeForTest, error) {
	return scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &project, ScopeKey: project}}, nil
}

var commonInsertColumns = []string{
	"id", "tenant_id", "scope_kind", "workspace_id", "project_id", "scope_key",
	"rev", "created_by", "updated_by", "created_at", "updated_at",
}

func insertCollabRow(ctx context.Context, pool *pgxpool.Pool, table string, scope testScope, rev int64, extraCols []string, extraVals []any) error {
	if len(extraCols) != len(extraVals) {
		return fmt.Errorf("extra columns/values mismatch")
	}
	cols := append(append([]string{}, commonInsertColumns...), extraCols...)
	actor := uuid.New()
	vals := []any{
		uuid.New(), scope.TenantID, scope.Kind, uuidOrNil(scope.WorkspaceID), uuidOrNil(scope.ProjectID), scope.ScopeKey,
		rev, actor, actor, testNow, testNow,
	}
	vals = append(vals, extraVals...)
	placeholders := make([]string, len(cols))
	for i := range cols {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf("INSERT INTO collab.%s (%s) VALUES (%s)", table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	_, err := pool.Exec(ctx, query, vals...)
	return err
}

func uuidOrNil(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return *id
}

func defaultExtras(table string) ([]string, []any) {
	key := uuid.NewString()
	switch table {
	case "policy":
		return []string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "user", uuid.NewString(), "allow"}
	case "request_key":
		return []string{"actor", "key", "hash", "result"},
			[]any{uuid.New(), "key-" + key, "hash-" + key, map[string]any{"ok": true}}
	case "import_map":
		return []string{"source", "old_id", "new_id", "batch"},
			[]any{"legacy-" + key, "old-" + key, uuid.New(), "batch-" + key}
	case "event":
		return []string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"stream-" + key, int64(1), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}
	case "outbox":
		return []string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{uuid.New(), "dest-" + key, 0, testNow.Add(time.Minute), nil, "pending"}
	case "inbox_event":
		return []string{"consumer", "event_id"},
			[]any{"consumer-" + key, uuid.New()}
	case "projection":
		return []string{"source", "id_ref", "last_seq", "data"},
			[]any{"source-" + key, uuid.New(), int64(0), map[string]any{}}
	case "relation":
		return []string{"src_kind", "src_id", "dst_kind", "dst_id", "kind", "valid_from", "valid_to"},
			[]any{"requirement", uuid.New(), "baseline", uuid.New(), "has-" + key, testNow, nil}
	case "notice":
		return []string{"event_id", "user_id", "read_at"},
			[]any{uuid.New(), uuid.New(), nil}
	case "org":
		return []string{"name", "state"},
			[]any{"org-" + key, "active"}
	case "org_member":
		return []string{"org_id", "user_id", "role", "rank", "is_primary"},
			[]any{uuid.New(), uuid.New(), "role-" + key, 0, false}
	case "binding":
		return []string{"org_id", "role", "mode", "state"},
			[]any{uuid.New(), "role-" + key, "all", "active"}
	case "nomination":
		return []string{"req_id", "role", "user_id", "state", "position"},
			[]any{uuid.New(), "role-" + key, uuid.New(), "active", 0}
	case "handover":
		return []string{"created_by_kind", "subject_kind", "subject_id", "from_state", "to_state", "status", "comment", "candidate_json", "close_reason", "remind_count"},
			[]any{"user", "requirement", uuid.New(), "draft", "review", "pending", "", map[string]any{}, "", 0}
	case "recipient":
		return []string{"handover_id", "kind", "id_ref", "decision", "reason", "position"},
			[]any{uuid.New(), "user", uuid.New(), "pending", "", 0}
	case "iteration":
		return []string{"name", "goal", "start_at", "end_at", "state", "source_version", "sync_status"},
			[]any{"iter-" + key, "", testNow, testNow.Add(21 * 24 * time.Hour), "plan", int64(1), "pending"}
	case "iteration_requirement":
		return []string{"iteration_id", "requirement_id", "position"},
			[]any{uuid.New(), uuid.New(), 0}
	case "release":
		return []string{"number", "name", "kind", "parent_id", "main_branch", "target_branch", "must_merge", "state", "merge_back_status", "source_version", "sync_status"},
			[]any{"rel-" + key, "", "major", nil, "main", "release/" + key, false, "plan", "pending", int64(1), "pending"}
	case "release_content":
		return []string{"release_id", "kind", "ref_id", "position"},
			[]any{uuid.New(), "baseline", uuid.New(), 0}
	case "sync_record":
		return []string{"event_id", "object_type", "object_id", "event_type", "source_version", "status", "attempt"},
			[]any{uuid.New(), "iteration", uuid.New(), "planning.iteration.changed", int64(1), "pending", 0}
	case "execution_iteration_projection":
		return []string{"name", "goal", "requirement_ids", "start_at", "end_at", "state", "source_version", "source_updated_at", "sync_status", "applied_source_version", "applied_seq", "observed_source_version"},
			[]any{"iter-proj-" + key, "", []string{}, testNow, testNow.Add(24 * time.Hour), "plan", int64(1), testNow, "pending", int64(0), int64(0), int64(0)}
	case "gate":
		return []string{"subject_kind", "subject_id", "stage", "round", "template_id", "template_version", "template_rev", "status", "source", "basis", "created_by_kind", "snapshot", "roster", "proof", "return_to", "returned_stage", "next_executable_stage", "outcome_reason"},
			[]any{"requirement", uuid.New(), "s1", 1, uuid.New(), int64(1), int64(1), "pending", "votes", "", "user", map[string]any{}, map[string]any{}, map[string]any{}, "", "", "", ""}
	case "vote":
		return []string{"gate_id", "user_id", "round", "result", "reason", "proof", "separation_of_duties", "sod_override"},
			[]any{uuid.New(), uuid.New(), 1, "pass", "", map[string]any{}, true, false}
	case "execution_release_projection":
		return []string{"number", "name", "kind", "parent_id", "main_branch", "target_branch", "must_merge", "content", "state", "source_version", "source_updated_at", "sync_status", "applied_source_version", "applied_seq", "observed_source_version"},
			[]any{"proj-" + key, "", "major", nil, "main", "release/" + key, false, []any{}, "plan", int64(1), testNow, "pending", int64(0), int64(0), int64(0)}
	case "merge_back":
		return []string{"release_id", "source_branch", "target_branch", "commit_sha", "pr_id", "status", "proof_json"},
			[]any{uuid.New(), "feature/" + key, "main", nil, nil, "pending", nil}
	case "acceptance":
		return []string{"subject_kind", "subject_id", "key", "name", "kind", "round", "template_id", "template_version", "template_rev", "status", "source", "assignees", "roles", "criteria", "evidence_required", "proof", "return_to", "reason", "created_by_kind"},
			[]any{"requirement", uuid.New(), "stage_review_" + key[:8], "Stage acceptance", "stage_acceptance", 1, uuid.New(), int64(1), int64(1), "pending", "configured_role", []any{}, []any{}, "Criteria verified", true, map[string]any{}, "resubmit", "", "user"}
	default:
		panic("unknown table " + table)
	}
}

func eventReferenceTrigger(table string) string {
	switch table {
	case "outbox":
		return "outbox_event_reference_check"
	case "inbox_event":
		return "inbox_event_event_reference_check"
	case "notice":
		return "notice_event_reference_check"
	default:
		return ""
	}
}

func referenceExtras(table string, eventID uuid.UUID) ([]string, []any) {
	key := uuid.NewString()
	switch table {
	case "outbox":
		return []string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{eventID, "dest-" + key, 0, testNow.Add(time.Minute), nil, "pending"}
	case "inbox_event":
		return []string{"consumer", "event_id"},
			[]any{"consumer-" + key, eventID}
	case "notice":
		return []string{"event_id", "user_id", "read_at"},
			[]any{eventID, uuid.New(), nil}
	default:
		panic("table has no event reference: " + table)
	}
}

func setEventID(cols []string, vals []any, eventID uuid.UUID) []any {
	out := append([]any(nil), vals...)
	for i, col := range cols {
		if col == "event_id" {
			out[i] = eventID
		}
	}
	return out
}

func insertTestEvent(ctx context.Context, pool *pgxpool.Pool, scope testScope) (uuid.UUID, error) {
	id := uuid.New()
	actor := uuid.New()
	cols := append(append([]string{}, commonInsertColumns...),
		"stream", "seq", "type", "actor", "source", "refs", "at", "payload")
	vals := []any{
		id, scope.TenantID, scope.Kind, uuidOrNil(scope.WorkspaceID), uuidOrNil(scope.ProjectID), scope.ScopeKey,
		int64(1), actor, actor, testNow, testNow,
		"stream-" + uuid.NewString(), int64(1), "created", map[string]any{"kind": "agent"}, "api",
		map[string]any{}, testNow, map[string]any{},
	}
	placeholders := make([]string, len(cols))
	for i := range cols {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf("INSERT INTO collab.event (%s) VALUES (%s)", strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	if _, err := pool.Exec(ctx, query, vals...); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

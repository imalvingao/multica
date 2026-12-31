package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

type splitB8LatencyStats struct {
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
	P50MS    float64 `json:"p50_ms"`
	P95MS    float64 `json:"p95_ms"`
	P99MS    float64 `json:"p99_ms"`
	MaxMS    float64 `json:"max_ms"`
}

type splitB8StateChangeRecord struct {
	Seq             int     `json:"seq"`
	State           string  `json:"state"`
	ExpectedProject string  `json:"expected_projection"`
	RequestStartAt  string  `json:"request_start_at"`
	CommitAt        string  `json:"commit_at"`
	VisibleAt       string  `json:"visible_at"`
	Visible         bool    `json:"visible"`
	VisibleLatency  float64 `json:"visible_latency_ms"`
}

type splitB8BenchmarkRecord struct {
	Benchmark    string              `json:"benchmark"`
	GeneratedAt  string              `json:"generated_at"`
	Environment  map[string]string   `json:"environment"`
	Workload     map[string]any      `json:"workload"`
	Thresholds   map[string]float64  `json:"thresholds"`
	Detail       splitB8LatencyStats `json:"detail"`
	List         splitB8LatencyStats `json:"list"`
	Combined     splitB8LatencyStats `json:"combined"`
	StateChanges struct {
		Total   int                        `json:"total"`
		Errors  int                        `json:"errors"`
		P50MS   float64                    `json:"p50_visible_ms"`
		P95MS   float64                    `json:"p95_visible_ms"`
		P99MS   float64                    `json:"p99_visible_ms"`
		MaxMS   float64                    `json:"max_visible_ms"`
		Records []splitB8StateChangeRecord `json:"records"`
	} `json:"state_changes"`
	Checks map[string]bool `json:"checks"`
	Passed bool            `json:"passed"`
}

func splitB8Percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func splitB8Stats(durations []float64, errors int) splitB8LatencyStats {
	sorted := append([]float64(nil), durations...)
	sort.Float64s(sorted)
	out := splitB8LatencyStats{Requests: len(durations), Errors: errors}
	if len(sorted) > 0 {
		out.P50MS = math.Round(splitB8Percentile(sorted, 50)*100) / 100
		out.P95MS = math.Round(splitB8Percentile(sorted, 95)*100) / 100
		out.P99MS = math.Round(splitB8Percentile(sorted, 99)*100) / 100
		out.MaxMS = math.Round(sorted[len(sorted)-1]*100) / 100
	}
	return out
}

func splitB8BenchmarkRequest(router http.Handler, tenantID, method, path string, body []byte, headers map[string]string) (int, []byte, time.Duration) {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, collabv1.APIPrefix+path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", tenantID)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	start := time.Now()
	router.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes(), time.Since(start)
}

// TestCollabSplitB8LoadBenchmark records the §3.6 benchmark: 1000 stories, 20
// concurrent workers issuing 500 detail/list requests, and 100 state changes
// with commit and projection-visible timestamps. It is gated because the full
// run intentionally creates a large fixture; set RUN_SPLIT_B8_BENCHMARK=1 and
// optionally SPLIT_B8_BENCHMARK_RECORD to write the JSON record.
func TestCollabSplitB8LoadBenchmark(t *testing.T) {
	if os.Getenv("RUN_SPLIT_B8_BENCHMARK") != "1" {
		t.Skip("set RUN_SPLIT_B8_BENCHMARK=1 to run the split B8 load benchmark")
	}
	env := newCollabStoryIntegrationEnv(t, nil)
	env.makeSplitEligible(t)
	env.cleanupSplitRows(t)
	ctx := context.Background()

	// 1000 stories under one epic: the existing fixture story plus 999 seeded
	// rows. All start done so every alternating state change moves the epic and
	// requirement split_progress projection.
	const storyTotal = 1000
	const concurrency = 20
	const detailRequests = 250
	const listRequests = 250
	const stateChangeTotal = 100
	if _, err := testPool.Exec(ctx, `INSERT INTO collab.story (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		epic_id, type, title, state, baseline_id, description, criteria_json, state_linkage_json
	) SELECT gen_random_uuid(), $1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, 1,
		$4::uuid, $4::uuid, now(), now(),
		$5::uuid, 'user_story', 'B8 load story ' || gs, 'done', $6::uuid, '', '[]'::jsonb, '{"in_development":"active"}'::jsonb
	FROM generate_series(1, 999) gs`,
		env.tenantID, env.workspaceID, env.projectID, testUserID, env.epicID, env.baselineID); err != nil {
		t.Fatalf("seed benchmark stories: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE collab.story SET state = 'done', state_linkage_json = '{"in_development":"active"}'::jsonb
		WHERE id = $1::uuid AND tenant_id = $2::uuid`, env.storyID, env.tenantID); err != nil {
		t.Fatalf("prepare benchmark story: %v", err)
	}
	if got := env.count(`SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid AND epic_id = $2::uuid`, env.tenantID, env.epicID); got != storyTotal {
		t.Fatalf("seeded stories = %d, want %d", got, storyTotal)
	}

	// 500 detail/list requests over 20 concurrent workers: 250 story detail
	// requests and 250 story list requests filtered to the 1000-story epic.
	type benchJob struct {
		kind string
		path string
	}
	jobs := make([]benchJob, 0, detailRequests+listRequests)
	for i := 0; i < detailRequests; i++ {
		jobs = append(jobs, benchJob{kind: "detail", path: "/stories/" + env.storyID})
	}
	for i := 0; i < listRequests; i++ {
		jobs = append(jobs, benchJob{kind: "list", path: "/stories?epic=" + env.epicID + "&limit=100"})
	}
	// Also exercise split batch detail for the first 10 detail jobs? Keep the
	// recorded 500 as detail/list contract requests; split batch detail stays
	// in the recovery e2e test.
	detailLatencies := make([]float64, 0, detailRequests)
	listLatencies := make([]float64, 0, listRequests)
	var mu sync.Mutex
	var detailErrors, listErrors int
	jobCh := make(chan benchJob)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				status, body, elapsed := splitB8BenchmarkRequest(env.router, env.tenantID, http.MethodGet, job.path, nil, nil)
				ms := float64(elapsed.Microseconds()) / 1000.0
				mu.Lock()
				if status != http.StatusOK {
					if job.kind == "detail" {
						detailErrors++
					} else {
						listErrors++
					}
					t.Logf("benchmark %s request failed status=%d body=%s", job.kind, status, string(body))
				} else if job.kind == "detail" {
					detailLatencies = append(detailLatencies, ms)
				} else {
					listLatencies = append(listLatencies, ms)
				}
				mu.Unlock()
			}
		}()
	}
	for _, job := range jobs {
		jobCh <- job
	}
	close(jobCh)
	wg.Wait()
	if len(detailLatencies)+detailErrors != detailRequests || len(listLatencies)+listErrors != listRequests {
		t.Fatalf("detail=%d/%d list=%d/%d", len(detailLatencies), detailRequests, len(listLatencies), listRequests)
	}

	// 100 state changes: PATCH story state through the real route, record the
	// commit timestamp after the response, then poll the split trace projection
	// until the requirement split_progress matches the expected value.
	record := splitB8BenchmarkRecord{
		Benchmark:   "split.v1 B8 load benchmark",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Environment: map[string]string{
			"go":       runtime.Version(),
			"os":       runtime.GOOS + "/" + runtime.GOARCH,
			"database": "PostgreSQL 16 (isolated test database)",
		},
		Workload: map[string]any{
			"stories":                    storyTotal,
			"concurrency":                concurrency,
			"detail_requests":            detailRequests,
			"list_requests":              listRequests,
			"state_changes":              stateChangeTotal,
			"detail_endpoint":            "GET /api/collab/v1/stories/{id}",
			"list_endpoint":              "GET /api/collab/v1/stories?epic={epicID}&limit=100",
			"projection_endpoint":        "GET /api/collab/v1/split/trace?kind=requirement&id={requirementID}&limit=1",
			"commit_time_basis":          "request_start_upper_bound",
			"visible_latency_definition": "visible_at - request_start_at (conservative upper bound on commit-to-visible latency)",
		},
		Thresholds: map[string]float64{
			"detail_p95_ms":            2000,
			"list_p95_ms":              2000,
			"commit_to_visible_p95_ms": 30000,
			"commit_to_visible_max_ms": 30000,
		},
		Checks: map[string]bool{},
	}
	record.Detail = splitB8Stats(detailLatencies, detailErrors)
	record.List = splitB8Stats(listLatencies, listErrors)
	combined := append(append([]float64{}, detailLatencies...), listLatencies...)
	record.Combined = splitB8Stats(combined, detailErrors+listErrors)

	record.StateChanges.Total = stateChangeTotal
	record.StateChanges.Records = make([]splitB8StateChangeRecord, 0, stateChangeTotal)
	visibleLatencies := make([]float64, 0, stateChangeTotal)
	rev := int64(1)
stateLoop:
	for i := 1; i <= stateChangeTotal; i++ {
		targetState := "done"
		expectedProjection := collabv1.SplitProgressDone
		if i%2 == 1 {
			targetState = "in_development"
			expectedProjection = collabv1.SplitProgressInProgress
		}
		body, _ := json.Marshal(map[string]any{"state": targetState})
		headers := map[string]string{
			collabv1.HeaderIdempotencyKey: uuid.NewString(),
			"If-Match":                    `"` + strconv.FormatInt(rev, 10) + `"`,
		}
		// Measure from request initiation: this is a conservative upper bound
		// on the actual commit time (the server commits no earlier than the
		// request starts), independent of response handling overhead.
		requestStart := time.Now().UTC()
		status, respBody, _ := splitB8BenchmarkRequest(env.router, env.tenantID, http.MethodPatch, "/stories/"+env.storyID, body, headers)
		commitObservedAt := time.Now().UTC()
		if status != http.StatusOK {
			record.StateChanges.Errors++
			t.Fatalf("state change %d PATCH status=%d body=%s", i, status, string(respBody))
		}
		rev++
		deadline := requestStart.Add(30 * time.Second)
		var visibleAt time.Time
		visible := false
		for {
			traceStatus, traceBody, _ := splitB8BenchmarkRequest(env.router, env.tenantID, http.MethodGet,
				"/split/trace?kind=requirement&id="+env.requirementID+"&limit=1", nil, nil)
			now := time.Now().UTC()
			if traceStatus == http.StatusOK {
				var envelope struct {
					Data struct {
						Progress struct {
							Value string `json:"value"`
						} `json:"progress"`
					} `json:"data"`
				}
				if err := json.Unmarshal(traceBody, &envelope); err == nil && envelope.Data.Progress.Value == expectedProjection {
					visibleAt = now
					visible = !visibleAt.After(deadline)
					break
				}
			}
			if !now.Before(deadline) {
				visibleAt = now
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		latencyMS := float64(visibleAt.Sub(requestStart).Microseconds()) / 1000.0
		if !visible {
			record.StateChanges.Errors++
			t.Logf("state change %d projection %q not visible within 30s (latency %.2fms)", i, expectedProjection, latencyMS)
		}
		visibleLatencies = append(visibleLatencies, latencyMS)
		visibleAtRecord := ""
		if visible {
			visibleAtRecord = visibleAt.Format(time.RFC3339Nano)
		}
		record.StateChanges.Records = append(record.StateChanges.Records, splitB8StateChangeRecord{
			Seq:             i,
			State:           targetState,
			ExpectedProject: expectedProjection,
			RequestStartAt:  requestStart.Format(time.RFC3339Nano),
			CommitAt:        commitObservedAt.Format(time.RFC3339Nano),
			VisibleAt:       visibleAtRecord,
			Visible:         visible,
			VisibleLatency:  math.Round(latencyMS*100) / 100,
		})
		if !visible {
			break stateLoop
		}
	}
	stateStats := splitB8Stats(visibleLatencies, record.StateChanges.Errors)
	record.StateChanges.P50MS = stateStats.P50MS
	record.StateChanges.P95MS = stateStats.P95MS
	record.StateChanges.P99MS = stateStats.P99MS
	record.StateChanges.MaxMS = stateStats.MaxMS
	allStateChangesRecorded := len(record.StateChanges.Records) == stateChangeTotal
	record.Checks["detail_p95_within_2s"] = record.Detail.P95MS <= 2000 && record.Detail.Errors == 0 && record.Detail.Requests == detailRequests
	record.Checks["list_p95_within_2s"] = record.List.P95MS <= 2000 && record.List.Errors == 0 && record.List.Requests == listRequests
	record.Checks["commit_to_visible_p95_within_30s"] = record.StateChanges.P95MS <= 30000 && record.StateChanges.Errors == 0 && allStateChangesRecorded
	record.Checks["commit_to_visible_max_within_30s"] = record.StateChanges.MaxMS <= 30000 && record.StateChanges.Errors == 0 && allStateChangesRecorded
	record.Passed = true
	for _, passed := range record.Checks {
		if !passed {
			record.Passed = false
		}
	}

	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal benchmark record: %v", err)
	}
	if path := os.Getenv("SPLIT_B8_BENCHMARK_RECORD"); path != "" {
		if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
			t.Fatalf("write benchmark record %s: %v", path, err)
		}
	}
	t.Logf("split B8 benchmark detail=%+v list=%+v combined=%+v state_visible p50=%.2fms p95=%.2fms max=%.2fms passed=%v",
		record.Detail, record.List, record.Combined, record.StateChanges.P50MS, record.StateChanges.P95MS, record.StateChanges.MaxMS, record.Passed)
	if !record.Passed {
		t.Fatalf("benchmark threshold failure: %s", fmt.Sprintf("%s", raw))
	}
}

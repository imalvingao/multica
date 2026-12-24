package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func startOutcomeTestServer(t *testing.T, response string, wantCapability *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantCapability != nil {
			var body struct {
				Capabilities []string `json:"capabilities"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			found := false
			for _, c := range body.Capabilities {
				if c == *wantCapability {
					found = true
				}
			}
			if !found {
				t.Errorf("request capabilities = %v, want %q", body.Capabilities, *wantCapability)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
}

func TestStartTaskProgressPolicyNegotiation(t *testing.T) {
	progressCap := protocol.DaemonCapabilityProgressCheckpointV1
	offer := []string{progressCap, protocol.DaemonCapabilityTaskSupplementV1}
	grace := 15 * time.Minute
	tests := []struct {
		name        string
		response    string
		offer       []string
		wantPolicy  *progressguard.Policy
		wantInvalid string
		wantSupp    bool
	}{
		{
			name:       "new server echoes valid policy",
			response:   `{"supplement_capability":"task-supplement-v1","progress_policy_capability":"progress-checkpoint-v1","progress_policy":{"grace_seconds":900,"max_strikes":3,"max_checkpoint_extensions":1}}`,
			offer:      offer,
			wantPolicy: &progressguard.Policy{Grace: grace, MaxStrikes: 3, MaxCheckpointExtensions: 1},
			wantSupp:   true,
		},
		{
			name:       "old server without policy uses local fallback",
			response:   `{"id":"task-1","status":"running"}`,
			offer:      offer,
			wantPolicy: nil,
		},
		{
			name:        "missing policy with capability is invalid",
			response:    `{"progress_policy_capability":"progress-checkpoint-v1"}`,
			offer:       offer,
			wantInvalid: "missing_progress_policy",
		},
		{
			name:        "null policy is invalid",
			response:    `{"progress_policy_capability":"progress-checkpoint-v1","progress_policy":null}`,
			offer:       offer,
			wantInvalid: "missing_progress_policy",
		},
		{
			name:        "malformed policy is invalid",
			response:    `{"progress_policy_capability":"progress-checkpoint-v1","progress_policy":{"grace_seconds":"900"}}`,
			offer:       offer,
			wantInvalid: "malformed_progress_policy",
		},
		{
			name:        "unsupported strikes rejected",
			response:    `{"progress_policy_capability":"progress-checkpoint-v1","progress_policy":{"grace_seconds":900,"max_strikes":2,"max_checkpoint_extensions":1}}`,
			offer:       offer,
			wantInvalid: "invalid_progress_policy",
		},
		{
			name:        "extensions above cap rejected",
			response:    `{"progress_policy_capability":"progress-checkpoint-v1","progress_policy":{"grace_seconds":900,"max_strikes":3,"max_checkpoint_extensions":3}}`,
			offer:       offer,
			wantInvalid: "invalid_progress_policy",
		},
		{
			name:        "capability mismatch is rejected",
			response:    `{"progress_policy_capability":"other-v2","progress_policy":{"grace_seconds":900,"max_strikes":3,"max_checkpoint_extensions":1}}`,
			offer:       offer,
			wantInvalid: "progress_policy_capability_mismatch",
		},
		{
			name:       "policy ignored when daemon did not offer capability",
			response:   `{"progress_policy_capability":"progress-checkpoint-v1","progress_policy":{"grace_seconds":900,"max_strikes":3,"max_checkpoint_extensions":1}}`,
			offer:      []string{protocol.DaemonCapabilityTaskSupplementV1},
			wantPolicy: nil,
		},
		{
			name:       "legacy start without capability ignores policy",
			response:   `{"progress_policy_capability":"progress-checkpoint-v1","progress_policy":{"grace_seconds":900,"max_strikes":3,"max_checkpoint_extensions":1}}`,
			offer:      nil,
			wantPolicy: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var wantCap *string
			for _, c := range tt.offer {
				if c == progressCap {
					wantCap = &progressCap
					break
				}
			}
			srv := startOutcomeTestServer(t, tt.response, wantCap)
			defer srv.Close()
			outcome, err := NewClient(srv.URL).StartTaskWithOutcome(context.Background(), Task{ID: "task-1"}, tt.offer...)
			if err != nil {
				t.Fatalf("StartTaskWithOutcome: %v", err)
			}
			if outcome.SupplementNegotiated != tt.wantSupp {
				t.Fatalf("supplement negotiated = %v, want %v", outcome.SupplementNegotiated, tt.wantSupp)
			}
			if outcome.ProgressPolicyInvalidReason != tt.wantInvalid {
				t.Fatalf("invalid reason = %q, want %q", outcome.ProgressPolicyInvalidReason, tt.wantInvalid)
			}
			if tt.wantPolicy == nil {
				if outcome.ProgressPolicy != nil {
					t.Fatalf("policy = %+v, want nil fallback", outcome.ProgressPolicy)
				}
				return
			}
			if outcome.ProgressPolicy == nil || *outcome.ProgressPolicy != *tt.wantPolicy {
				t.Fatalf("policy = %+v, want %+v", outcome.ProgressPolicy, tt.wantPolicy)
			}
		})
	}
}

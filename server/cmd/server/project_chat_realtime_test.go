package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Every kind of chat content passes the same check, a restricted tool call
// included, and only a private project's conversation can fail it.
func TestProjectChatContentFollowsProjectAccess(t *testing.T) {
	content := map[string]events.Event{
		"reply":   {Type: protocol.EventChatDone, Payload: protocol.ChatDonePayload{Content: "secret"}},
		"message": {Type: protocol.EventChatMessage, Payload: map[string]any{"content": "secret"}},
		"stream":  {Type: protocol.EventTaskMessage, Payload: protocol.TaskMessagePayload{Type: "text", Content: "secret"}},
		"tool": {Type: protocol.EventTaskMessage, ToolDetailsRestricted: true,
			Payload: protocol.TaskMessagePayload{Type: "tool_use", Tool: "Bash", Input: map[string]any{"command": "secret"}}},
	}
	for _, tc := range []struct {
		name, session, owner string
		audienceDown, want   bool
	}{
		{name: "project member", session: ppProjectChat, owner: ppMember, want: true},
		{name: "removed from the private project", session: ppProjectChat, owner: ppPlain},
		{name: "workspace-visible project", session: ppPublicProjectChat, owner: ppPlain, want: true},
		{name: "ordinary chat", session: ppOrdinaryChat, owner: ppPlain, want: true},
		{name: "deleted session", session: ppDeletedChat, owner: ppPlain, want: true},
		{name: "session lookup fails", session: ppBrokenChat, owner: ppMember},
		{name: "audience lookup fails", session: ppProjectChat, owner: ppMember, audienceDown: true},
	} {
		for kind, e := range content {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				bus := events.New()
				fb := &fakeBroadcaster{}
				registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{fail: tc.audienceDown}))
				e.WorkspaceID, e.ChatSessionID, e.ChatSessionOwnerID = ppWorkspace, tc.session, tc.owner
				bus.Publish(e)
				if len(fb.workspaceCalls) != 0 || len(fb.userCalls) != 0 {
					t.Fatalf("chat content left the owner's scope: %+v", fb)
				}
				got := privateAudienceScopes(fb)
				if !tc.want {
					if len(got) != 0 {
						t.Fatalf("delivered to %v, want nobody", got)
					}
					return
				}
				if len(got) != 1 || got[0] != realtime.WorkspaceMemberScopeID(ppWorkspace, tc.owner) {
					t.Fatalf("delivered to %v, want only the owner", got)
				}
			})
		}
	}
}

// Two members each run their own conversation of one private project. One is
// removed through the real API while both runs are going: the removed
// member's socket is closed with a revocation notice, their stream and reply
// stop on the socket and over REST, while the other member and the removed
// member's ordinary chat on a fresh connection are unaffected.
func TestProjectChatRealtimeStopsAtProjectRemoval(t *testing.T) {
	ctx := context.Background()
	fx := workspaceFixture(t)
	removedID := fx.User(t, "Removed project member", "project-chat-removed@example.test")
	stayingID := fx.User(t, "Staying project member", "project-chat-staying@example.test")
	fx.Member(t, testWorkspaceID, removedID, "member")
	fx.Member(t, testWorkspaceID, stayingID, "member")
	var agentID, runtimeID string
	fx.QueryRow(t, `SELECT id, runtime_id FROM agent WHERE workspace_id=$1 AND name='Integration Test Agent'`, testWorkspaceID).Scan(&agentID, &runtimeID)
	projectID := fx.Insert(t, "project", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "Private project", "visibility": "private",
		"creator_type": "member", "creator_id": testUserID,
	})
	for _, id := range []string{testUserID, removedID, stayingID} {
		fx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id, added_by) VALUES ($1, $2, $3, $4)`,
			projectID, testWorkspaceID, id, testUserID)
	}

	hub := realtime.NewHub()
	go hub.Run()
	bus := events.New()
	registerListeners(bus, hub, newPrivateProjectAudience(db.New(testPool)))
	router, h := NewRouterWithOptions(testPool, hub, bus, analytics.NoopClient{}, nil, RouterOptions{})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	removed, removedToken := realtimeMembershipConn(t, server, removedID, testWorkspaceID)
	staying, stayingToken := realtimeMembershipConn(t, server, stayingID, testWorkspaceID)

	startRun := func(owner string, project bool) string {
		cols := testutil.Cols{"workspace_id": testWorkspaceID, "agent_id": agentID, "creator_id": owner, "title": "Chat", "status": "active"}
		if project {
			cols["project_id"], cols["is_project_main"] = projectID, true
		}
		session := fx.Insert(t, "chat_session", cols)
		taskCols := testutil.Cols{
			"agent_id": agentID, "runtime_id": runtimeID, "chat_session_id": session, "status": "running",
			"originator_user_id": owner, "accountable_user_id": owner, "dispatched_at": testutil.Raw("now()"), "started_at": testutil.Raw("now()"),
		}
		if project {
			taskCols["project_id"] = projectID
		}
		return fx.Insert(t, "agent_task_queue", taskCols)
	}
	seq := 0
	stream := func(task, text string) {
		seq++
		report := testutil.JSONRequest(http.MethodPost, "/api/daemon/tasks/"+task+"/messages",
			map[string]any{"messages": []any{map[string]any{"seq": seq, "type": "text", "content": text}}})
		report = testutil.WithURLParams(report, "taskId", task)
		report.Header.Set("X-User-ID", testUserID)
		testutil.Call(t, h.ReportTaskMessages, report).Want(http.StatusOK)
	}
	finish := func(task, text string) {
		result, _ := json.Marshal(map[string]string{"output": text})
		if _, err := h.TaskService.CompleteTask(ctx, util.MustParseUUID(task), result, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	readStatus := func(token, task string) int {
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/tasks/"+task+"/messages", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// readUntilClosed reads conn until the server closes it and returns every
	// frame delivered before the close alongside the close error.
	readUntilClosed := func(conn *websocket.Conn) ([]chatPrivacyFrame, error) {
		t.Helper()
		var frames []chatPrivacyFrame
		for {
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return frames, err
			}
			var f chatPrivacyFrame
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatalf("decode frame %s: %v", raw, err)
			}
			f.raw = string(raw)
			frames = append(frames, f)
		}
	}
	raw := func(frames []chatPrivacyFrame) string {
		var b strings.Builder
		for _, f := range frames {
			b.WriteString(f.raw + "\n")
		}
		return b.String()
	}
	sentinel := func() {
		bus.Publish(events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, Payload: map[string]string{}})
	}

	removedRun, stayingRun, ordinaryRun := startRun(removedID, true), startRun(stayingID, true), startRun(removedID, false)
	// Before removal the member is authorized: their socket receives the
	// project stream and their transcript read succeeds.
	stream(removedRun, "before-removal")
	if got := readStatus(removedToken, removedRun); got != http.StatusOK {
		t.Fatalf("member's transcript read before removal: %d", got)
	}
	sentinel()
	removedBeforeFrames := readChatPrivacyFrames(t, removed, protocol.EventIssueUpdated)
	removedBefore := raw(removedBeforeFrames)
	if !strings.Contains(removedBefore, "before-removal") {
		t.Errorf("removed member did not receive pre-removal project content: %s", removedBefore)
	}
	// Drain the remaining member's pre-removal marker so later assertions
	// observe only post-removal frames.
	readChatPrivacyFrames(t, staying, protocol.EventIssueUpdated)

	// Mint live task tokens so removal's revocation is observable alongside
	// the run's stopped state.
	mintTaskToken := func(task, user string) string {
		hash := "project-chat-removal-" + task + "-" + user
		fx.Insert(t, "task_token", testutil.Cols{
			"token_hash": hash, "task_id": task, "agent_id": agentID,
			"workspace_id": testWorkspaceID, "user_id": user,
			"expires_at": testutil.Raw("now() + interval '1 hour'"),
		})
		return hash
	}
	removedTaskToken := mintTaskToken(removedRun, removedID)
	stayingTaskToken := mintTaskToken(stayingRun, stayingID)
	ordinaryTaskToken := mintTaskToken(ordinaryRun, removedID)

	chatPrivacyRequest(t, server, testToken, http.MethodDelete, "/api/projects/"+projectID+"/members/"+removedID, nil, nil)
	if fx.Count(t, `SELECT count(*) FROM project_member WHERE project_id=$1 AND user_id=$2`, projectID, removedID) != 0 {
		t.Fatal("project membership was not removed")
	}
	if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND stopped_reason='project_access_revoked'`, removedRun) != 1 {
		t.Error("removed member's project run was not stopped for project access")
	}
	if fx.Count(t, `SELECT count(*) FROM task_token WHERE token_hash=$1 AND revoked_at IS NOT NULL`, removedTaskToken) != 1 {
		t.Error("removed member's project task token was not revoked")
	}
	for _, tc := range []struct {
		name, task, token string
	}{
		{"remaining project run", stayingRun, stayingTaskToken},
		{"ordinary run", ordinaryRun, ordinaryTaskToken},
	} {
		if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND COALESCE(stopped_reason,'')=''`, tc.task) != 1 {
			t.Errorf("%s was stopped by another member's project removal", tc.name)
		}
		if fx.Count(t, `SELECT count(*) FROM task_token WHERE token_hash=$1 AND revoked_at IS NULL`, tc.token) != 1 {
			t.Errorf("%s task token was revoked by another member's project removal", tc.name)
		}
	}

	// The DELETE handler disconnects the removed user's socket: the client
	// receives the revocation notice and then a normal close, after which no
	// frame carries post-removal project content.
	removedClosedFrames, closeErr := readUntilClosed(removed)
	var closeCode *websocket.CloseError
	if !errors.As(closeErr, &closeCode) || closeCode.Code != websocket.CloseNormalClosure {
		t.Fatalf("removed member's socket was not closed normally after removal: %v", closeErr)
	}
	sawRevocationNotice := false
	for _, f := range removedClosedFrames {
		if f.Type == protocol.EventProjectAccessRevoked {
			sawRevocationNotice = true
		}
	}
	if !sawRevocationNotice {
		t.Errorf("removed member's socket closed without %s notice: %s", protocol.EventProjectAccessRevoked, raw(removedClosedFrames))
	}
	removedOldFrames := append(removedBeforeFrames, removedClosedFrames...)
	removedOldGot := raw(removedOldFrames)
	for _, secret := range []string{"revoked-stream", "revoked-reply"} {
		if strings.Contains(removedOldGot, secret) {
			t.Errorf("removed member received %q on the old socket: %s", secret, removedOldGot)
		}
	}

	// Re-authenticate on a fresh connection. The removed user is still a
	// workspace member, so ordinary chat must work there, while the removed
	// project's post-revocation content must not reach either connection.
	removedNew, removedNewToken := realtimeMembershipConn(t, server, removedID, testWorkspaceID)

	stream(removedRun, "revoked-stream")
	finish(removedRun, "revoked-reply")
	stream(stayingRun, "staying-stream")
	finish(stayingRun, "staying-reply")
	stream(ordinaryRun, "ordinary-stream")
	finish(ordinaryRun, "ordinary-reply")
	for _, tc := range []struct {
		name, task string
	}{
		{"removed project run", removedRun},
		{"remaining project run", stayingRun},
		{"ordinary run", ordinaryRun},
	} {
		if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'`, tc.task) != 1 {
			t.Errorf("%s must complete for this test to mean anything", tc.name)
		}
	}

	sentinel()
	removedGot := raw(readChatPrivacyFrames(t, removedNew, protocol.EventIssueUpdated))
	stayingGot := raw(readChatPrivacyFrames(t, staying, protocol.EventIssueUpdated))
	for _, want := range []string{"ordinary-stream", "ordinary-reply"} {
		if !strings.Contains(removedGot, want) {
			t.Errorf("removed member lost %q on the re-authenticated connection: %s", want, removedGot)
		}
	}
	for _, secret := range []string{"revoked-stream", "revoked-reply"} {
		if strings.Contains(removedGot, secret) {
			t.Errorf("removed member still received %q: %s", secret, removedGot)
		}
		if strings.Contains(stayingGot, secret) {
			t.Errorf("remaining member received %q: %s", secret, stayingGot)
		}
	}
	for _, want := range []string{"staying-stream", "staying-reply"} {
		if !strings.Contains(stayingGot, want) {
			t.Errorf("remaining member lost %q: %s", want, stayingGot)
		}
	}
	for _, tc := range []struct {
		name, token, task string
		want              int
	}{
		{"removed member, project run", removedToken, removedRun, http.StatusNotFound},
		{"removed member, project run (re-authenticated token)", removedNewToken, removedRun, http.StatusNotFound},
		{"removed member, ordinary run", removedToken, ordinaryRun, http.StatusOK},
		{"removed member, ordinary run (re-authenticated token)", removedNewToken, ordinaryRun, http.StatusOK},
		{"remaining member, project run", stayingToken, stayingRun, http.StatusOK},
	} {
		if got := readStatus(tc.token, tc.task); got != tc.want {
			t.Errorf("%s: transcript read = %d, want %d", tc.name, got, tc.want)
		}
	}
}

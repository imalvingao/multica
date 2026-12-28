package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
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

	raw := func(frames []chatPrivacyFrame) string {
		var b strings.Builder
		for _, f := range frames {
			b.WriteString(f.raw + "\n")
		}
		return b.String()
	}
	frameTypes := func(frames []chatPrivacyFrame) string {
		types := make([]string, len(frames))
		for i, f := range frames {
			types[i] = f.Type
		}
		return strings.Join(types, ",")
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

	// Send the DELETE while reading the old socket so the test records the
	// real order of the revocation notice, the socket close, and the response.
	type deleteOutcome struct {
		at     time.Time
		status int
		err    error
	}
	deleteDone := make(chan deleteOutcome, 1)
	go func() {
		req, err := http.NewRequest(http.MethodDelete, server.URL+"/api/projects/"+projectID+"/members/"+removedID, nil)
		if err != nil {
			deleteDone <- deleteOutcome{at: time.Now(), err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			deleteDone <- deleteOutcome{at: time.Now(), err: err}
			return
		}
		resp.Body.Close()
		deleteDone <- deleteOutcome{at: time.Now(), status: resp.StatusCode}
	}()

	// The DELETE handler disconnects the removed user's socket: the client
	// receives the revocation notice and then a normal close, after which no
	// frame carries post-removal project content.
	closed := readChatPrivacyConnUntilClosed(t, removed)
	outcome := <-deleteDone
	if outcome.err != nil || outcome.status != http.StatusNoContent {
		t.Fatalf("DELETE project member: status=%d err=%v", outcome.status, outcome.err)
	}
	var closeCode *websocket.CloseError
	if !errors.As(closed.err, &closeCode) || closeCode.Code != websocket.CloseNormalClosure {
		t.Fatalf("removed member's socket was not closed normally after removal: %v", closed.err)
	}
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

	observed := []struct {
		at   time.Time
		what string
	}{
		{outcome.at, "DELETE 204 returned"},
		{closed.closedAt, "socket closed"},
	}
	if !closed.noticeAt.IsZero() {
		observed = append(observed, struct {
			at   time.Time
			what string
		}{closed.noticeAt, "project:access_revoked notice"})
	}
	sort.Slice(observed, func(i, j int) bool { return observed[i].at.Before(observed[j].at) })
	order := make([]string, len(observed))
	for i, o := range observed {
		order[i] = o.what
	}
	t.Logf("revocation observation order: %s", strings.Join(order, " -> "))

	sawRevocationNotice := false
	lastNoticeAt := -1
	for i, f := range closed.frames {
		if f.Type == protocol.EventProjectAccessRevoked {
			sawRevocationNotice = true
			lastNoticeAt = i
		}
	}
	if !sawRevocationNotice {
		t.Errorf("removed member's socket closed without %s notice: %s", protocol.EventProjectAccessRevoked, raw(closed.frames))
	} else if lastNoticeAt != len(closed.frames)-1 {
		t.Errorf("frames arrived after %s: %s", protocol.EventProjectAccessRevoked, frameTypes(closed.frames))
	}
	if !closed.noticeAt.IsZero() && !closed.noticeAt.Before(closed.closedAt) {
		t.Errorf("notice was not observed before the socket close: notice=%v close=%v", closed.noticeAt, closed.closedAt)
	}
	removedOldFrames := append(removedBeforeFrames, closed.frames...)
	removedOldGot := raw(removedOldFrames)
	t.Logf("removed member old-socket frame types: %s", frameTypes(removedOldFrames))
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
	for _, secret := range []string{"revoked-stream", "revoked-reply", "staying-stream", "staying-reply"} {
		if strings.Contains(removedGot, secret) {
			t.Errorf("removed member still received project content %q: %s", secret, removedGot)
		}
	}
	for _, secret := range []string{"revoked-stream", "revoked-reply"} {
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
		got := readStatus(tc.token, tc.task)
		if got != tc.want {
			t.Errorf("%s: transcript read = %d, want %d", tc.name, got, tc.want)
		}
	}
	t.Logf("states: removed member row deleted, DELETE=204, run stopped_reason set, task token revoked; project/ordinary/staying transcript reads checked")
}

type closedChatPrivacyConn struct {
	frames   []chatPrivacyFrame
	noticeAt time.Time
	closedAt time.Time
	err      error
}

// readChatPrivacyConnUntilClosed reads conn until the server closes it,
// recording the first revocation notice and the close observation times.
func readChatPrivacyConnUntilClosed(t *testing.T, conn *websocket.Conn) closedChatPrivacyConn {
	t.Helper()
	var out closedChatPrivacyConn
	for {
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			out.closedAt = time.Now()
			out.err = err
			return out
		}
		var f chatPrivacyFrame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("decode frame %s: %v", raw, err)
		}
		f.raw = string(raw)
		if f.Type == protocol.EventProjectAccessRevoked && out.noticeAt.IsZero() {
			out.noticeAt = time.Now()
		}
		out.frames = append(out.frames, f)
	}
}

func chatPrivacyFrameTypes(frames []chatPrivacyFrame) string {
	types := make([]string, len(frames))
	for i, f := range frames {
		types[i] = f.Type
	}
	return strings.Join(types, ",")
}

// Removing a project member while that member's run is still reporting
// messages must close the old socket cleanly after the revocation notice,
// stop the run and revoke its task token, and leave reconnect unable to
// restore access to the project's content or transcript.
func TestProjectChatRemovalRacesWithMessages(t *testing.T) {
	ctx := context.Background()
	fx := workspaceFixture(t)
	removedID := fx.User(t, "Concurrent removed project member", "project-chat-race-removed@example.test")
	stayingID := fx.User(t, "Concurrent staying project member", "project-chat-race-staying@example.test")
	fx.Member(t, testWorkspaceID, removedID, "member")
	fx.Member(t, testWorkspaceID, stayingID, "member")
	var agentID, runtimeID string
	fx.QueryRow(t, `SELECT id, runtime_id FROM agent WHERE workspace_id=$1 AND name='Integration Test Agent'`, testWorkspaceID).Scan(&agentID, &runtimeID)
	projectID := fx.Insert(t, "project", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "Concurrent private project", "visibility": "private",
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

	startRun := func(owner string) string {
		session := fx.Insert(t, "chat_session", testutil.Cols{
			"workspace_id": testWorkspaceID, "agent_id": agentID, "creator_id": owner, "title": "Chat",
			"status": "active", "project_id": projectID, "is_project_main": true,
		})
		return fx.Insert(t, "agent_task_queue", testutil.Cols{
			"agent_id": agentID, "runtime_id": runtimeID, "chat_session_id": session, "status": "running",
			"project_id": projectID, "originator_user_id": owner, "accountable_user_id": owner,
			"dispatched_at": testutil.Raw("now()"), "started_at": testutil.Raw("now()"),
		})
	}
	removedRun, stayingRun := startRun(removedID), startRun(stayingID)
	mintTaskToken := func(task, user string) string {
		hash := "project-chat-race-" + task + "-" + user
		fx.Insert(t, "task_token", testutil.Cols{
			"token_hash": hash, "task_id": task, "agent_id": agentID,
			"workspace_id": testWorkspaceID, "user_id": user,
			"expires_at": testutil.Raw("now() + interval '1 hour'"),
		})
		return hash
	}
	removedTaskToken := mintTaskToken(removedRun, removedID)
	stayingTaskToken := mintTaskToken(stayingRun, stayingID)

	const workers = 8
	seq := workers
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

	// Report project messages concurrently with the removal API.
	start := make(chan struct{})
	type reportOutcome struct {
		marker string
		status int
	}
	outcomes := make(chan reportOutcome, workers)
	for i := 0; i < workers; i++ {
		marker := fmt.Sprintf("race-stream-%d", i)
		seqValue := i + 1
		go func() {
			<-start
			report := testutil.JSONRequest(http.MethodPost, "/api/daemon/tasks/"+removedRun+"/messages",
				map[string]any{"messages": []any{map[string]any{"seq": seqValue, "type": "text", "content": marker}}})
			report = testutil.WithURLParams(report, "taskId", removedRun)
			report.Header.Set("X-User-ID", testUserID)
			rec := httptest.NewRecorder()
			h.ReportTaskMessages(rec, report)
			outcomes <- reportOutcome{marker: marker, status: rec.Code}
		}()
	}
	close(start)
	chatPrivacyRequest(t, server, testToken, http.MethodDelete, "/api/projects/"+projectID+"/members/"+removedID, nil, nil)
	for i := 0; i < workers; i++ {
		out := <-outcomes
		if out.status != http.StatusOK {
			t.Errorf("concurrent message %s: status = %d, want 200", out.marker, out.status)
		}
	}
	if fx.Count(t, `SELECT count(*) FROM project_member WHERE project_id=$1 AND user_id=$2`, projectID, removedID) != 0 {
		t.Fatal("project membership was not removed")
	}
	if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND stopped_reason='project_access_revoked'`, removedRun) != 1 {
		t.Error("removed member's project run was not stopped for project access")
	}
	if fx.Count(t, `SELECT count(*) FROM task_token WHERE token_hash=$1 AND revoked_at IS NOT NULL`, removedTaskToken) != 1 {
		t.Error("removed member's project task token was not revoked")
	}
	if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND COALESCE(stopped_reason,'')=''`, stayingRun) != 1 ||
		fx.Count(t, `SELECT count(*) FROM task_token WHERE token_hash=$1 AND revoked_at IS NULL`, stayingTaskToken) != 1 {
		t.Error("remaining member's project run or task token was revoked")
	}

	closed := readChatPrivacyConnUntilClosed(t, removed)
	var closeCode *websocket.CloseError
	if !errors.As(closed.err, &closeCode) || closeCode.Code != websocket.CloseNormalClosure {
		t.Fatalf("removed member's socket was not closed normally: %v", closed.err)
	}
	lastNotice := -1
	for i, f := range closed.frames {
		if f.Type == protocol.EventProjectAccessRevoked {
			lastNotice = i
		}
	}
	if lastNotice < 0 {
		t.Errorf("removed member's socket closed without %s notice: %s", protocol.EventProjectAccessRevoked, chatPrivacyFrameTypes(closed.frames))
	} else if lastNotice != len(closed.frames)-1 {
		t.Errorf("frames arrived after %s: %s", protocol.EventProjectAccessRevoked, chatPrivacyFrameTypes(closed.frames))
	}
	t.Logf("concurrent removal old-socket frame types: %s", chatPrivacyFrameTypes(closed.frames))

	// Reconnecting after removal must not bring back project access.
	removedNew, removedNewToken := realtimeMembershipConn(t, server, removedID, testWorkspaceID)
	stream(removedRun, "after-reconnect-own-stream")
	finish(removedRun, "after-reconnect-own-reply")
	stream(stayingRun, "after-reconnect-staying-stream")
	finish(stayingRun, "after-reconnect-staying-reply")
	if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'`, removedRun) != 1 ||
		fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'`, stayingRun) != 1 {
		t.Fatal("runs must complete for this test to mean anything")
	}
	bus.Publish(events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, Payload: map[string]string{}})
	removedGotFrames := readChatPrivacyFrames(t, removedNew, protocol.EventIssueUpdated)
	stayingGotFrames := readChatPrivacyFrames(t, staying, protocol.EventIssueUpdated)
	raw := func(frames []chatPrivacyFrame) string {
		var b strings.Builder
		for _, f := range frames {
			b.WriteString(f.raw + "\n")
		}
		return b.String()
	}
	removedGot := raw(removedGotFrames)
	stayingGot := raw(stayingGotFrames)
	t.Logf("post-reconnect removed-socket frame types: %s", chatPrivacyFrameTypes(removedGotFrames))
	for _, secret := range []string{"race-stream-", "after-reconnect-own-", "after-reconnect-staying-"} {
		if strings.Contains(removedGot, secret) {
			t.Errorf("removed member received post-revocation project content %q after reconnect: %s", secret, removedGot)
		}
	}
	for _, want := range []string{"after-reconnect-staying-stream", "after-reconnect-staying-reply"} {
		if !strings.Contains(stayingGot, want) {
			t.Errorf("remaining member lost %q: %s", want, stayingGot)
		}
	}
	for _, secret := range []string{"after-reconnect-own-stream", "after-reconnect-own-reply"} {
		if strings.Contains(stayingGot, secret) {
			t.Errorf("remaining member received removed member's content %q: %s", secret, stayingGot)
		}
	}
	for _, tc := range []struct {
		name, token, task string
		want              int
	}{
		{"removed member old token, project run", removedToken, removedRun, http.StatusNotFound},
		{"removed member re-authenticated token, project run", removedNewToken, removedRun, http.StatusNotFound},
		{"remaining member, project run", stayingToken, stayingRun, http.StatusOK},
	} {
		if got := readStatus(tc.token, tc.task); got != tc.want {
			t.Errorf("%s: transcript read = %d, want %d", tc.name, got, tc.want)
		}
	}
	t.Logf("states: concurrent messages accepted, member row deleted, run stopped_reason set, task token revoked, reconnect denied project content/transcript")
}

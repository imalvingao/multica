package realtime

import (
	"context"
	"testing"
)

func TestDisconnectWorkspacesAndUserCloseConnections(t *testing.T) {
	hub := NewHub()
	mc := membershipFunc(func(context.Context, string, string) (bool, error) { return true, nil })
	server := membershipServer(t, hub, mc)
	conn := membershipConn(t, server, "tenant-user-1", "tenant-ws-1")
	waitFor(t, "client registration", func() bool { return totalClients(hub) == 1 })

	hub.DisconnectWorkspaces([]string{"tenant-ws-1"}, []byte(`{"type":"tenant:suspended","payload":{"tenant_id":"t1"}}`))
	wantMembershipFrame(t, conn, "tenant:suspended")
	wantMembershipClosed(t, conn)

	waitFor(t, "first client cleanup", func() bool { return totalClients(hub) == 0 })
	conn2 := membershipConn(t, server, "tenant-user-2", "tenant-ws-2")
	waitFor(t, "second client registration", func() bool { return totalClients(hub) == 1 })
	hub.DisconnectUserFromWorkspace("tenant-ws-2", "tenant-user-2", []byte(`{"type":"project:access_revoked","payload":{"project_id":"p1"}}`))
	wantMembershipFrame(t, conn2, "project:access_revoked")
	wantMembershipClosed(t, conn2)
}

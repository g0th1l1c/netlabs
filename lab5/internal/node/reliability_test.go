package node

import (
	"net"
	"testing"
	"time"

	p "snakes/internal/protocol"
)

func bareNode(t *testing.T) *Node {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &Node{conn: c, opts: Options{DisableMulticast: true}, games: make(map[string]GameEntry)}
}
func inject(t *testing.T, n *Node, m p.Message, from *net.UDPAddr) {
	t.Helper()
	b, err := p.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	n.receive(packet{data: b, addr: from})
}
func hostNode(t *testing.T) *Node {
	n := bareNode(t)
	err := n.command(Command{Action: "create", Name: "host", GameName: "test", Config: p.DefaultConfig()})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
func remoteAddr(t *testing.T) *net.UDPAddr {
	n := bareNode(t)
	return n.conn.LocalAddr().(*net.UDPAddr)
}
func joinMessage(seq int64) p.Message {
	return p.Message{Version: 2, Seq: seq, Kind: p.JoinMsg, GameName: "test", Join: &p.Join{PlayerName: "guest", GameName: "test", RequestedStatus: p.Viewing}}
}
func memberMessage(kind p.Kind, seq int64) p.Message {
	return p.Message{Version: 2, Seq: seq, Kind: kind, GameName: "test", SenderID: p.ID(2), ReceiverID: p.ID(1)}
}

func TestRepeatedJoinLeaveAndRejoinKeepIdentity(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	j := joinMessage(10)
	inject(t, n, j, addr)
	inject(t, n, j, addr)
	if len(n.s.state.Players) != 2 || n.s.state.NextPlayerID != 3 {
		t.Fatal("duplicate join added a player")
	}
	j.Seq = 11
	inject(t, n, j, addr)
	if n.s.state.NextPlayerID != 3 {
		t.Fatal("fresh Join changed registered ID")
	}
	leave := memberMessage(p.Leave, 12)
	inject(t, n, leave, addr)
	order := n.s.state.StateOrder
	inject(t, n, leave, addr)
	if len(n.s.state.Players) != 1 || n.s.state.StateOrder != order {
		t.Fatal("leave executed twice")
	}
	if n.s.windows[addr.String()].responses[12].Kind != p.Ack {
		t.Fatal("leave ACK not retained")
	}
	j.Seq = 13
	inject(t, n, j, addr)
	if n.s.state.Players[1].ID != 3 || n.s.state.NextPlayerID != 4 {
		t.Fatal("ID reused")
	}
}
func TestSlidingWindowAndAckIsolation(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	inject(t, n, joinMessage(0), addr)

	outbound := n.nextMessage(p.Ping)
	outbound.ReceiverID = p.ID(2)
	n.send(outbound, addr)
	ack := memberMessage(p.Ack, outbound.Seq)
	inject(t, n, ack, addr)
	if _, ok := n.s.windows[addr.String()].responses[ack.Seq]; ok {
		t.Fatal("ACK cached as request")
	}
	ping := memberMessage(p.Ping, 1024)
	inject(t, n, ping, addr)
	if _, ok := n.s.windows[addr.String()].responses[0]; ok {
		t.Fatal("old cache entry survived window")
	}
	inject(t, n, memberMessage(p.Leave, 0), addr)
	if len(n.s.state.Players) != 2 {
		t.Fatal("below-window Leave executed")
	}

	peer := n.s.peers[addr.String()]
	old := time.Now().Add(-time.Second)
	peer.lastSeen = old
	ping.ReceiverID = nil
	inject(t, n, ping, addr)
	if !peer.lastSeen.Equal(old) {
		t.Fatal("invalid replay refreshed heartbeat")
	}
}
func TestReorderedStatusAndUnauthorizedRole(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	inject(t, n, joinMessage(1), addr)
	newer := memberMessage(p.StatusChange, 30)
	newer.Status = p.Viewing
	inject(t, n, newer, addr)
	older := memberMessage(p.StatusChange, 29)
	older.Status = p.Playing
	inject(t, n, older, addr)
	if player(n.s.state, 2).Status != p.Viewing {
		t.Fatal("old status replaced newer request")
	}
	role := memberMessage(p.RoleChangeMsg, 100000)
	role.RoleChange = &p.RoleChange{SenderRole: p.RolePtr(p.Master), StateOrder: 100000}
	inject(t, n, role, addr)
	if n.s.windows[addr.String()].high != 30 {
		t.Fatal("unauthorized role advanced replay watermark")
	}
	spoof := memberMessage(p.Leave, 31)
	inject(t, n, spoof, remoteAddr(t))
	if len(n.s.state.Players) != 2 {
		t.Fatal("wrong endpoint removed member")
	}
}
func TestStateBeforeJoinAckAndConfig(t *testing.T) {
	master := hostNode(t)
	client := bareNode(t)
	ma := master.conn.LocalAddr().(*net.UDPAddr)
	ca := client.conn.LocalAddr().(*net.UDPAddr)
	if err := client.command(Command{Action: "join", Name: "guest", GameName: "test", Endpoint: ma.String(), Status: p.Viewing}); err != nil {
		t.Fatal(err)
	}
	joinSeq := client.s.join.Seq
	inject(t, master, *client.s.join, ca)
	state := master.stateMessage(2)
	ping := p.Message{Version: 2, GameName: "test", Kind: p.Ping, Seq: 700, SenderID: p.ID(1), ReceiverID: p.ID(9)}
	inject(t, client, ping, ma)
	if response := client.s.windows[ma.String()].responses[ping.Seq]; response.Kind != p.Ack || !sameID(response.SenderID, 9) {
		t.Fatal("ранний Ping не подтверждён")
	}
	if client.s.provisionalID != 0 {
		t.Fatal("Ping присвоил ID")
	}
	for _, bad := range []*net.UDPAddr{{IP: ca.IP, Port: ca.Port + 1}, {IP: net.IPv4(127, 0, 0, 2), Port: ca.Port}} {
		other := master.stateMessage(2)
		me := player(other.State, 2)
		me.IP, me.Port = bad.IP.String(), int32(bad.Port)
		inject(t, client, other, ma)
		if client.s.provisionalID != 0 || client.s.state != nil {
			t.Fatal("принят чужой endpoint")
		}
	}
	inject(t, client, state, ma)
	if client.s.id != 0 || client.s.provisionalID != 2 || client.s.config != nil {
		t.Fatal("premature join/config application")
	}
	response := client.s.windows[ma.String()].responses[state.Seq]
	if !sameID(response.SenderID, 2) {
		t.Fatal("pre-ACK state ACK omits provisional ID")
	}
	client.publishView()
	if client.Snapshot().Session.State != nil {
		t.Fatal("unconfigured state exposed to UI")
	}
	ack := p.Message{Version: 2, Seq: joinSeq, Kind: p.Ack, GameName: "test", SenderID: p.ID(1), ReceiverID: p.ID(2)}
	inject(t, client, ack, ma)
	a := p.Message{Version: 2, Seq: 100, Kind: p.AnnouncementMsg, Games: []p.Announcement{{GameName: "test", Players: master.s.state.Players, Config: *master.s.config, CanJoin: true}}}
	inject(t, client, a, ma)
	if !client.active() || client.s.state.StateOrder != master.s.state.StateOrder {
		t.Fatal("did not apply buffered state")
	}
	oldOrder := client.s.state.StateOrder
	state.Seq = 101
	state.State.StateOrder = 0
	inject(t, client, state, ma)
	if client.s.state.StateOrder != oldOrder {
		t.Fatal("stale state applied")
	}
}
func TestPendingAndEndpointBudgets(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	inject(t, n, joinMessage(0), addr)
	for i := 0; i < 200; i++ {
		m := n.nextMessage(p.Steer)
		m.ReceiverID = p.ID(2)
		m.Direction = p.Up
		n.send(m, addr)
	}
	count := 0
	for _, q := range n.s.pending {
		if q.message.Kind == p.Steer {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("superseded steer queue = %d", count)
	}
	for i := 0; i < maxEndpoints-1; i++ {
		a := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10000 + i}
		n.cache(joinMessage(0), p.Message{Kind: p.Ack}, a)
	}
	before := n.s.state.NextPlayerID
	inject(t, n, joinMessage(0), remoteAddr(t))
	if len(n.s.windows) != maxEndpoints || n.s.state.NextPlayerID != before {
		t.Fatal("endpoint budget exceeded")
	}
}

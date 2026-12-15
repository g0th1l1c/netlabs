package node

import (
	"net"
	p "snakes/internal/protocol"
	"testing"
	"time"
)

func TestStatusQueueAndWindow(t *testing.T) {
	n := bareNode(t)
	addr := remoteAddr(t)
	s := newSession("test")
	n.s = s
	cfg := p.DefaultConfig()
	s.id, s.masterID, s.master, s.joinAck, s.config = 2, 1, addr, true, &cfg
	s.state = &p.State{Players: []p.Player{{ID: 2, Status: p.Playing}}}
	for i := 0; i < 64; i++ {
		if err := n.command(Command{Action: "status", Status: p.Viewing}); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.command(Command{Action: "status", Status: p.Playing}); err == nil || len(s.pending) != 64 {
		t.Fatal("переполнение очереди не обнаружено")
	}
	delete(s.pending, pendingKey(addr.String(), 0))
	n.seq += 1024
	ping := n.nextMessage(p.Ping)
	ping.ReceiverID = p.ID(1)
	if err := n.send(ping, addr); err != nil {
		t.Fatal(err)
	}
	q := s.pending[pendingKey(addr.String(), s.latestStatus)]
	if len(s.pending) != 2 || q == nil || q.message.Status != p.Viewing || q.message.Seq <= ping.Seq {
		t.Fatal("последний запрос не восстановлен")
	}
}

func TestHandoffFreezesFinalState(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	inject(t, n, joinMessage(10), addr)
	if err := n.command(Command{Action: "leave"}); err != nil {
		t.Fatal(err)
	}
	s := n.s
	order := s.state.StateOrder
	m := memberMessage(p.StatusChange, 20)
	m.Status = p.Playing
	inject(t, n, m, addr)
	inject(t, n, memberMessage(p.Leave, 21), addr)
	s.peers[addr.String()].lastSeen = time.Now().Add(-2 * peerTimeout)
	n.maintenance(time.Now())
	if err := n.command(Command{Action: "status", Status: p.Viewing}); err == nil {
		t.Fatal("локальная команда изменила состояние при передаче")
	}
	if s.pending[pendingKey(addr.String(), s.handoffState)] == nil || s.state.StateOrder != order || len(s.state.Players) != 2 {
		t.Fatal("потерян финальный снимок")
	}
}

func TestExpiredJoinUsesFreshSequence(t *testing.T) {
	n := bareNode(t)
	a := remoteAddr(t)
	if err := n.command(Command{Action: "join", Name: "guest", GameName: "test", Endpoint: a.String(), Status: p.Playing}); err != nil {
		t.Fatal(err)
	}
	old := n.s.join.Seq
	n.seq += 1024
	m := n.nextMessage(p.Ping)
	if err := n.send(m, a); err != nil {
		t.Fatal(err)
	}
	if n.s.join.Seq <= m.Seq || n.s.pending[pendingKey(a.String(), old)] != nil || n.s.pending[pendingKey(a.String(), n.s.join.Seq)] == nil {
		t.Fatal("Join не восстановлен")
	}
}

func TestPromoteUsesLatestStatus(t *testing.T) {
	host := hostNode(t)
	n := bareNode(t)
	addr := n.conn.LocalAddr().(*net.UDPAddr)
	inject(t, host, joinMessage(10), addr)
	s := newSession("test")
	n.s = s
	s.config = host.s.config
	s.state = host.stateMessage(2).State
	s.id = 2
	s.masterID = 1
	s.master = host.conn.LocalAddr().(*net.UDPAddr)
	s.latestStatus = 22
	for _, seq := range []int64{21, 22} {
		m := memberMessage(p.StatusChange, seq)
		m.Status = p.Playing
		if seq == 22 {
			m.Status = p.Viewing
		}
		s.pending[pendingKey(s.master.String(), seq)] = &pending{message: m, addr: s.master}
	}
	n.promote(s.state.StateOrder + 1)
	if s.engine == nil || player(s.state, 2).Status != p.Viewing {
		t.Fatal("не применён последний статус")
	}
}

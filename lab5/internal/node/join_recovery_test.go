package node

import (
	p "snakes/internal/protocol"
	"testing"
	"time"
)

func TestJoinTimingUsesMasterActivity(t *testing.T) {
	n := bareNode(t)
	addr := remoteAddr(t)
	if err := n.command(Command{Action: "join", Name: "guest", GameName: "test", Endpoint: addr.String(), Status: p.Viewing}); err != nil {
		t.Fatal(err)
	}
	s := n.s
	now := time.Now()
	s.started = now.Add(-2 * peerTimeout)
	ping := p.Message{Version: 2, Kind: p.Ping, Seq: 51, GameName: "test", SenderID: p.ID(1), ReceiverID: p.ID(2)}
	inject(t, n, ping, addr)
	n.maintenance(now)
	if !s.lastConfigDiscover.IsZero() || !s.recovering.IsZero() {
		t.Fatal("ранний Discover или преждевременный поиск")
	}
	n.maintenance(now.Add(2 * peerTimeout))
	if s.recovering.IsZero() {
		t.Fatal("поиск не запущен после потери связи")
	}
	ack := p.Message{Version: 2, Kind: p.Ack, Seq: s.join.Seq, GameName: "test", SenderID: p.ID(1), ReceiverID: p.ID(2)}
	inject(t, n, ack, addr)
	n.maintenance(time.Now())
	if !s.joinAck || s.lastConfigDiscover.IsZero() || !s.recovering.IsZero() {
		t.Fatal("не запрошена конфигурация после ACK")
	}
}

func TestSwitchMasterRechecksQueue(t *testing.T) {
	n := bareNode(t)
	s := newSession("test")
	n.s = s
	old, next := remoteAddr(t), remoteAddr(t)
	s.master = old
	for i := int64(0); i < 70; i++ {
		addr := old
		if i%2 == 0 {
			addr = next
		}
		m := memberMessage(p.ErrorMsg, i+10)
		q := &pending{message: m, addr: addr, created: time.Now()}
		s.pending[pendingKey(addr.String(), m.Seq)] = q
	}
	n.switchMaster(next, 3)
	if len(s.pending) != 64 || n.lastError == "" {
		t.Fatal("не применён лимит очереди")
	}
	for _, q := range s.pending {
		if !sameAddr(q.addr, next) {
			t.Fatal("остался адрес старого MASTER")
		}
	}
	s.pending = make(map[string]*pending)
	s.master = old
	for _, seq := range []int64{10, 1100, 1101} {
		m := memberMessage(p.Steer, seq)
		s.pending[pendingKey(old.String(), seq)] = &pending{message: m, addr: old}
	}
	n.switchMaster(next, 3)
	q := s.pending[pendingKey(next.String(), 1101)]
	if len(s.pending) != 1 || q == nil || !sameID(q.message.ReceiverID, 3) {
		t.Fatal("новый поворот не вытеснил старые")
	}
}

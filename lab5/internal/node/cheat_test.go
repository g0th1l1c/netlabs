package node

import (
	p "snakes/internal/protocol"
	"testing"
	"time"
)

func TestRemoteBlastChecksCodeEndpointAndDuplicates(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	inject(t, n, joinMessage(10), addr)
	m := memberMessage(p.Detonate, 11)
	m.TargetID = 1
	m.CheatCode = "wrong"
	inject(t, n, m, addr)
	if player(n.s.state, 1).Status != p.Playing {
		t.Fatal("принят неверный код")
	}
	m.Seq = 12
	m.CheatCode = cheatCode
	inject(t, n, m, remoteAddr(t))
	if player(n.s.state, 1).Status != p.Playing {
		t.Fatal("принят чужой адрес")
	}
	inject(t, n, m, addr)
	if player(n.s.state, 1).Status != p.Viewing || player(n.s.state, 1).Role != p.Master {
		t.Fatal("неверный результат подрыва ведущего")
	}
	changed, err := n.s.engine.SetStatus(1, p.Playing)
	if err != nil {
		t.Fatal(err)
	}
	n.publishState(changed)
	inject(t, n, m, addr)
	if player(n.s.state, 1).Status != p.Playing {
		t.Fatal("повтор взорвал возродившуюся змейку")
	}
}

func TestBlastTimeoutStopsRetries(t *testing.T) {
	n := hostNode(t)
	addr := remoteAddr(t)
	m := memberMessage(p.Detonate, 50)
	m.TargetID, m.CheatCode = 1, cheatCode
	n.s.blastStatus = "pending"
	n.s.pending["test"] = &pending{message: m, addr: addr, created: time.Now().Add(-4 * time.Second)}
	n.maintenance(time.Now())
	if n.s.blastStatus != "error" || n.s.pending["test"] != nil {
		t.Fatal("запрос не завершён по таймауту")
	}
}

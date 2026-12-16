package node

import (
	p "snakes/internal/protocol"
	"testing"
)

func TestClientAutoFoodAndManualTurn(t *testing.T) {
	n := bareNode(t)
	s := newSession("test")
	n.s = s
	cfg := p.DefaultConfig()
	s.config = &cfg
	s.id, s.masterID, s.master, s.joinAck = 3, 1, remoteAddr(t), true
	snake := p.CompressSnake(3, []p.Coord{{X: 0, Y: 2}, {X: 0, Y: 3}}, p.Up, cfg)
	s.state = &p.State{Snakes: []p.Snake{snake}, Players: []p.Player{{ID: 3, Role: p.Normal, Status: p.Playing}}, Foods: []p.Coord{{X: cfg.Width - 1, Y: 2}}}
	if err := n.command(Command{Action: "cheat_unlock", Code: cheatCode}); err != nil {
		t.Fatal(err)
	}
	n.collectFood()
	seq := n.seq
	q := s.pending[pendingKey(s.master.String(), seq-1)]
	if q == nil || q.message.Kind != p.Steer || q.message.Direction != p.Left || !s.autoFood {
		t.Fatal("не отправлен поворот через край поля")
	}
	n.collectFood()
	if n.seq != seq {
		t.Fatal("повтор решения на одном снимке")
	}
	if err := n.command(Command{Action: "steer", Direction: p.Right}); err != nil {
		t.Fatal(err)
	}
	s.state.StateOrder++
	n.collectFood()
	if s.autoFood || n.seq != seq+1 || !s.cheatEnabled {
		t.Fatal("ручное управление не получило приоритет")
	}
}

package node

import p "snakes/internal/protocol"

func (n *Node) sendTurn(direction p.Direction) error {
	s := n.s
	m := n.nextMessage(p.Steer)
	if s.engine != nil {
		s.engine.Steer(s.id, direction, m.Seq)
		return nil
	}
	m.Direction = direction
	m.ReceiverID = p.ID(s.masterID)
	return n.send(m, s.master)
}

func (n *Node) collectFood() {
	s := n.s
	if !s.autoFood || !n.active() || !s.leaving.IsZero() || !s.recovering.IsZero() || s.foodOrder == s.state.StateOrder {
		return
	}
	s.foodOrder = s.state.StateOrder
	direction := foodDirection(s.state, *s.config, s.id)
	if direction != 0 {
		if err := n.sendTurn(direction); err != nil {
			n.lastError = err.Error()
		}
	}
}

func foodDirection(state *p.State, cfg p.Config, id int32) p.Direction {
	if len(state.Foods) == 0 {
		return 0
	}
	occupied := make(map[p.Coord]bool)
	var head p.Coord
	found := false
	for _, snake := range state.Snakes {
		cells, err := p.ExpandSnake(snake, cfg)
		if err != nil {
			return 0
		}
		for _, cell := range cells {
			occupied[cell] = true
		}
		if snake.PlayerID == id {
			head = cells[0]
			found = true
		}
	}
	if !found {
		return 0
	}
	distance := func(a, b p.Coord) int32 {
		dx := max(a.X, b.X) - min(a.X, b.X)
		dy := max(a.Y, b.Y) - min(a.Y, b.Y)
		return min(dx, cfg.Width-dx) + min(dy, cfg.Height-dy)
	}
	target := state.Foods[0]
	for _, food := range state.Foods[1:] {
		if distance(head, food) < distance(head, target) {
			target = food
		}
	}
	best := distance(head, target)
	var direction p.Direction
	for _, step := range []struct {
		dir    p.Direction
		dx, dy int32
	}{{p.Up, 0, -1}, {p.Down, 0, 1}, {p.Left, -1, 0}, {p.Right, 1, 0}} {
		next := p.Coord{X: (head.X + step.dx + cfg.Width) % cfg.Width, Y: (head.Y + step.dy + cfg.Height) % cfg.Height}
		if d := distance(next, target); !occupied[next] && d < best {
			direction, best = step.dir, d
		}
	}
	return direction
}

package node

import (
	"fmt"
	"net"
	"time"

	"snakes/internal/game"
	p "snakes/internal/protocol"
)

func (n *Node) command(c Command) error {
	if n.s != nil && !n.s.leaving.IsZero() && c.Action != "leave" {
		return fmt.Errorf("идёт выход из игры")
	}
	switch c.Action {
	case "cheat_unlock":
		if err := n.requireActive(); err != nil {
			return err
		}
		if c.Code != cheatCode {
			return fmt.Errorf("неверный чит-код")
		}
		n.s.cheatEnabled = true
		return nil
	case "create", "join", "server_create":
		if n.s != nil {
			return fmt.Errorf("сначала выйдите из текущей игры")
		}
		if err := p.ValidateName(c.Name, 24); err != nil {
			return fmt.Errorf("имя игрока: %w", err)
		}
		if err := p.ValidateName(c.GameName, 32); err != nil {
			return fmt.Errorf("имя игры: %w", err)
		}
		if c.Status != p.Playing && c.Status != p.Viewing {
			return fmt.Errorf("неверный статус")
		}
		n.lastError = ""
		if c.Action == "create" {
			e, err := game.New(c.Config, time.Now().UnixNano())
			if err != nil {
				return err
			}
			id, err := e.AddPlayer(c.Name, p.Human, p.Playing, p.Master, "", 0)
			if err != nil {
				return err
			}
			s := newSession(c.GameName)
			s.id = id
			s.masterID = id
			s.engine = e
			s.config = &e.Config
			s.joinAck = true
			n.s = s
			s.nextTick = time.Now().Add(time.Duration(e.Config.StateDelayMS) * time.Millisecond)
			n.syncEngine()
			n.announce(nil)
			return nil
		}
		var addr *net.UDPAddr
		var err error
		if c.Action == "server_create" {
			addr = n.catalog
			if addr == nil {
				return fmt.Errorf("IPv4-адрес сервера ещё не получен; повторите позже")
			}
		} else {
			// DNS обрабатывается отдельно, чтобы не задерживать игровой цикл.
			host, port, splitErr := net.SplitHostPort(c.Endpoint)
			if splitErr != nil || net.ParseIP(host).To4() == nil {
				return fmt.Errorf("нужен IPv4 endpoint вида 192.168.1.10:12345")
			}
			addr, err = net.ResolveUDPAddr("udp4", net.JoinHostPort(host, port))
			if err != nil || addr.Port < 1 {
				return fmt.Errorf("неверный endpoint")
			}
		}
		s := newSession(c.GameName)
		s.master = addr
		n.s = s
		if entry, ok := n.games[c.GameName+"@"+addr.String()]; ok {
			cfg := entry.Config
			s.config = &cfg
			for _, pl := range entry.Players {
				if pl.Role == p.Master {
					s.masterID = pl.ID
				}
			}
		}
		m := n.nextMessage(p.JoinMsg)
		m.SenderID = nil
		m.Join = &p.Join{PlayerType: p.Human, PlayerName: c.Name, GameName: c.GameName, RequestedStatus: c.Status}
		s.join = &m
		return n.send(m, addr)
	case "steer":
		if err := n.requireActive(); err != nil {
			return err
		}
		s := n.s
		if c.Direction < p.Up || c.Direction > p.Right {
			return fmt.Errorf("неверное направление")
		}
		me := player(s.state, s.id)
		if me == nil || me.Status != p.Playing {
			return nil
		}
		m := n.nextMessage(p.Steer)
		m.Direction = c.Direction
		if s.engine != nil {
			s.engine.Steer(s.id, c.Direction, m.Seq)
		} else {
			m.ReceiverID = p.ID(s.masterID)
			return n.send(m, s.master)
		}
		return nil
	case "status":
		if err := n.requireActive(); err != nil {
			return err
		}
		s := n.s
		if c.Status != p.Playing && c.Status != p.Viewing {
			return fmt.Errorf("неверный статус")
		}
		if s.engine != nil {
			changed, err := s.engine.SetStatus(s.id, c.Status)
			if err != nil {
				return err
			}
			n.publishState(changed)
		} else {
			m := n.nextMessage(p.StatusChange)
			m.Status = c.Status
			m.ReceiverID = p.ID(s.masterID)
			return n.send(m, s.master)
		}
		return nil
	case "detonate":
		if err := n.requireActive(); err != nil {
			return err
		}
		s := n.s
		if !s.cheatEnabled {
			return fmt.Errorf("сначала введите чит-код через F8")
		}
		if s.blastStatus == "pending" {
			return fmt.Errorf("дождитесь ответа ведущего")
		}
		if err := n.validateBlast(s.id, c.TargetID); err != nil {
			return err
		}
		if s.engine != nil {
			if err := n.detonate(s.id, c.TargetID); err != nil {
				return err
			}
			s.blastStatus = "done"
		} else {
			m := n.nextMessage(p.Detonate)
			m.ReceiverID, m.TargetID, m.CheatCode = p.ID(s.masterID), c.TargetID, cheatCode
			if err := n.send(m, s.master); err != nil {
				return err
			}
			s.blastStatus = "pending"
		}
		return nil
	case "leave":
		if n.s == nil {
			return nil
		}
		s := n.s
		if !s.leaving.IsZero() {
			return nil
		}
		s.leaving = time.Now()
		if s.engine != nil {
			deputy := n.deputy()
			if deputy == nil {
				n.endSession()
				return nil
			}
			m := n.stateMessage(deputy.ID)
			s.handoffState = m.Seq
			if err := n.send(m, endpoint(*deputy)); err != nil {
				s.leaving = time.Time{}
				s.handoffState = -1
				return err
			}
		} else if s.id > 0 {
			m := n.nextMessage(p.Leave)
			m.ReceiverID = p.ID(s.masterID)
			if err := n.send(m, s.master); err != nil {
				s.leaving = time.Time{}
				return err
			}
		} else {
			n.endSession()
		}
		return nil
	case "invite_bot":
		if n.s == nil || n.s.engine == nil {
			return fmt.Errorf("пригласить робота может только MASTER")
		}
		if n.catalog == nil {
			return fmt.Errorf("сервер пока недоступен")
		}
		n.announce(n.catalog)
		return nil
	default:
		return fmt.Errorf("неизвестное действие")
	}
}
func (n *Node) endSession() {
	n.s = nil
	if err := n.rotateSocket(); err != nil {
		n.lastError = "Не удалось открыть новый UDP endpoint: " + err.Error()
	}
}
func (n *Node) syncEngine() {
	if n.s != nil && n.s.engine != nil {
		st := n.s.engine.Snapshot()
		n.s.state = &st
	}
}
func (n *Node) deputy() *p.Player {
	if n.s != nil && n.s.state != nil {
		for i := range n.s.state.Players {
			if n.s.state.Players[i].Role == p.Deputy {
				return &n.s.state.Players[i]
			}
		}
	}
	return nil
}
func (n *Node) assignDeputy() int32 {
	s := n.s
	if s == nil || s.engine == nil {
		return 0
	}
	for _, pl := range s.engine.State.Players {
		if pl.Role == p.Deputy {
			return 0
		}
	}
	for i := range s.engine.State.Players {
		pl := &s.engine.State.Players[i]
		if pl.Role == p.Normal {
			pl.Role = p.Deputy
			return pl.ID
		}
	}
	return 0
}
func (n *Node) publishState(changed bool) {
	s := n.s
	if s == nil || s.engine == nil {
		return
	}
	deputyID := n.assignDeputy()
	if deputyID > 0 {
		changed = true
	}
	if changed {
		if err := s.engine.Bump(); err != nil {
			n.fail(err.Error())
			return
		}
	}
	n.syncEngine()
	if deputyID > 0 {
		pl := player(s.state, deputyID)
		m := n.nextMessage(p.RoleChangeMsg)
		m.ReceiverID = p.ID(deputyID)
		m.RoleChange = &p.RoleChange{SenderRole: p.RolePtr(p.Master), ReceiverRole: p.RolePtr(p.Deputy), StateOrder: s.state.StateOrder}
		n.send(m, endpoint(*pl))
	}
	n.broadcastState()
}
func (n *Node) stateMessage(to int32) p.Message {
	m := n.nextMessage(p.StateMsg)
	if n.s == nil {
		return m
	}
	st := cloneState(*n.s.state)
	for i := range st.Players {
		if st.Players[i].ID == n.s.id {
			st.Players[i].IP = ""
			st.Players[i].Port = 0
		}
	}
	m.State = &st
	m.ReceiverID = p.ID(to)
	return m
}
func (n *Node) broadcastState() {
	s := n.s
	if s == nil || s.state == nil {
		return
	}
	for _, pl := range s.state.Players {
		if pl.ID != s.id {
			n.send(n.stateMessage(pl.ID), endpoint(pl))
			if n.s == nil {
				return
			}
		}
	}
}
func (n *Node) announce(to *net.UDPAddr) {
	s := n.s
	if s == nil || s.engine == nil {
		return
	}
	players := append([]p.Player(nil), s.state.Players...)
	for i := range players {
		if players[i].ID == s.id {
			players[i].IP = ""
			players[i].Port = 0
		}
	}
	m := n.nextMessage(p.AnnouncementMsg)
	m.GameName = ""
	m.SenderID = nil
	m.Games = []p.Announcement{{Players: players, Config: *s.config, CanJoin: s.engine.CanJoin(), GameName: s.name}}
	if to != nil {
		n.rawSend(m, to)
		return
	}
	if n.opts.DisableMulticast {
		return
	}
	data, err := p.Marshal(m)
	if err != nil {
		n.fail("Не удалось закодировать анонс: " + err.Error())
		return
	}
	group, _ := net.ResolveUDPAddr("udp4", multicastAddress)
	for i := range n.interfaces {
		if n.multiSender.SetMulticastInterface(&n.interfaces[i]) != nil {
			continue
		}
		_ = n.conn.SetWriteDeadline(time.Now().Add(10 * time.Millisecond))
		_, _ = n.conn.WriteToUDP(data, group)
	}
	n.lastAnnounce = time.Now()
}

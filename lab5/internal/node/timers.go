package node

import (
	"log"
	"net"
	"sort"
	"time"

	"snakes/internal/game"
	p "snakes/internal/protocol"
)

func (n *Node) maintenance(now time.Time) {
	for key, g := range n.games { //удаляем неактуальные игры
		if now.Sub(g.seen) >= 3*time.Second {
			delete(n.games, key)
		}
	}
	if now.Sub(n.lastDiscover) >= time.Second { //Запрашиваем игры у сервера курса
		n.lastDiscover = now
		if n.catalog != nil && !(n.s != nil && !n.s.joinAck && sameAddr(n.catalog, n.s.master)) {
			m := n.nextMessage(p.Discover)
			m.GameName = ""
			m.SenderID = nil
			n.rawSend(m, n.catalog)
		}
	}
	s := n.s
	if s == nil { //Если мы не участвуем ни в какой игре, дальше выполнять нечего
		return
	}
	//таймаут выхода
	if !s.leaving.IsZero() && now.Sub(s.leaving) >= peerTimeout {
		n.endSession()
		return
	}
	if s.engine != nil { //мастер
		if now.Sub(n.lastAnnounce) >= time.Second {
			n.announce(nil)
		}
		if n.s == nil {
			return
		}
		//проверяем не отключились ли игроки
		for _, pl := range append([]p.Player(nil), s.state.Players...) {
			if pl.ID == s.id {
				continue
			}
			pr := s.peers[endpoint(pl).String()]
			if s.leaving.IsZero() && pr != nil && now.Sub(pr.lastSeen) >= peerTimeout {
				log.Printf("MASTER #%d: таймаут игрока #%d (%s)", s.id, pl.ID, endpoint(pl))
				n.removePeer(pl.ID)
				if n.s == nil {
					return
				}
			}
		}
		//выполняем игровой ход
		if s.leaving.IsZero() && !now.Before(s.nextTick) {
			if err := s.engine.Tick(); err != nil {
				n.fail(err.Error())
				return
			}
			n.syncEngine()     //Обновляем s.state из движка
			n.broadcastState() //Рассылаем State всем участникам

			interval := time.Duration(s.config.StateDelayMS) * time.Millisecond
			s.nextTick = s.nextTick.Add(interval)
			if !s.nextTick.After(now) {
				s.nextTick = now.Add(interval)
			}
		}
	} else {
		if !s.joinAck || s.config == nil {
			if now.Sub(s.started) >= 5*time.Second {
				n.fail("Не удалось получить подтверждение и конфигурацию за 5 секунд")
				return
			}
			//Запрашиваем конфигурацию
			if s.joinAck && s.config == nil && now.Sub(s.lastConfigDiscover) >= 500*time.Millisecond {
				m := n.nextMessage(p.Discover)
				m.GameName = ""
				m.SenderID = nil
				n.rawSend(m, s.master)
				s.lastConfigDiscover = now
			}
			//если мастер отключился прямо во время подключения
			lastSeen := s.lastMasterActivity
			if lastSeen.Before(s.started) {
				lastSeen = s.started
			}
			if !s.joinAck && now.Sub(lastSeen) >= peerTimeout {
				if s.recovering.IsZero() {
					s.recovering = now
				}
				for _, g := range n.games {
					if g.GameName == s.name && g.Endpoint != s.master.String() {
						addr, err := net.ResolveUDPAddr("udp4", g.Endpoint)
						if err != nil {
							continue
						}
						old := s.master.String()
						s.master = addr
						s.masterID = 0
						s.provisionalID = 0
						cfg := g.Config
						s.config = &cfg
						s.state = nil
						s.lastMasterActivity = time.Time{}
						s.started = now
						s.recovering = time.Time{}
						n.movePending(old, addr, nil)
						break
					}
				}
				if !s.recovering.IsZero() && now.Sub(s.recovering) >= 3*time.Second {
					n.fail("Ведущий недоступен, новый анонс игры не найден")
					return
				}
			}
		}
		if s.joinAck {
			//Обнаруживаем отключение мастера
			if pr := s.peers[s.master.String()]; pr != nil && now.Sub(pr.lastSeen) >= peerTimeout {
				me := player(s.state, s.id)
				isDeputy := me != nil && me.Role == p.Deputy
				if s.announcedRole != nil && s.state != nil && s.roleOrder > s.state.StateOrder {
					isDeputy = *s.announcedRole == p.Deputy
				}
				if isDeputy {
					n.promote(-1) //стать мастером
				} else if d := n.deputy(); d != nil && d.ID != s.masterID {
					n.switchMaster(endpoint(*d), d.ID) //сменить ведущего
				} else {
					n.fail("Связь с ведущим потеряна; доступного заместителя нет")
				}
				return
			}
		}
	}
	if n.s == s {
		n.collectFood()
	}
	if n.s != s {
		return
	}
	n.resumeDeferred(now)
	for key, q := range s.pending {
		if high := s.sentHigh[q.addr.String()]; high-q.message.Seq >= 1024 {
			n.expirePending(q.addr, high)
			if n.s != s {
				return
			}
			continue
		}
		if q.message.Kind == p.Detonate && now.Sub(q.created) >= 3*time.Second {
			delete(s.pending, key)
			s.blastStatus = "error"
			n.lastError = "Подрыв не подтверждён: ведущий не поддерживает чит или ответ потерян"
			continue
		}
		if now.Sub(q.sent) >= retryDelay {
			n.rawSend(q.message, q.addr)
			q.sent = now
			if n.s == nil {
				return
			}
		}
		// Повторы отказа ограничены по времени и числу сообщений.
		if s.engine != nil && s.peers[q.addr.String()] == nil && q.message.Kind == p.ErrorMsg {
			if now.Sub(q.created) >= peerTimeout {
				delete(s.pending, key)
			}
		}
	}
	if !s.leaving.IsZero() {
		return
	}
	for _, pr := range s.peers {
		if now.Sub(pr.lastSent) >= retryDelay {
			var id int32
			if s.engine == nil {
				id = s.masterID
			} else {
				for _, pl := range s.state.Players {
					if sameAddr(endpoint(pl), pr.addr) {
						id = pl.ID
						break
					}
				}
			}
			if id == 0 {
				continue
			}
			m := n.nextMessage(p.Ping)
			m.ReceiverID = p.ID(id)
			n.send(m, pr.addr)
			if n.s == nil {
				return
			}
		}
	}
}
func (n *Node) removePeer(id int32) {
	s := n.s
	if s == nil || s.engine == nil {
		return
	}
	pl := player(s.state, id)
	if pl == nil {
		return
	}
	key := endpoint(*pl).String()
	delete(s.peers, key)
	delete(s.statusSeq, id)
	for k, q := range s.pending {
		if q.addr.String() == key {
			delete(s.pending, k)
		}
	}
	if s.engine.RemovePlayer(id) {
		n.publishState(true)
	}
}
func (n *Node) switchMaster(addr *net.UDPAddr, id int32) {
	s := n.s
	if s == nil || sameAddr(addr, s.master) && s.masterID == id {
		return
	}
	old := s.master.String()
	log.Printf("Игрок #%d: смена MASTER %s → #%d (%s)", s.id, old, id, addr)
	s.oldMaster = old
	s.master = addr
	s.masterID = id
	delete(s.peers, old)
	s.peers[addr.String()] = &peer{addr: addr, lastSeen: time.Now()}
	n.movePending(old, addr, p.ID(id))
}
func (n *Node) promote(order int32) {
	s := n.s
	if s == nil || s.state == nil || s.config == nil {
		return
	}
	e, err := game.Restore(*s.config, *s.state, time.Now().UnixNano())
	if err != nil {
		n.fail("Нельзя восстановить игру: " + err.Error())
		return
	}
	oldID := s.masterID
	oldAddr := s.master.String()
	e.RemovePlayer(oldID)
	for i := range e.State.Players {
		if e.State.Players[i].ID == s.id {
			e.State.Players[i].Role = p.Master
		}
	}
	s.engine = e
	s.oldMaster = oldAddr
	s.master = nil
	s.masterID = s.id

	s.peers = make(map[string]*peer)
	for _, pl := range e.State.Players {
		if pl.ID != s.id {
			addr := endpoint(pl)
			s.peers[addr.String()] = &peer{addr: addr, lastSeen: time.Now()}
			log.Printf("Новый MASTER #%d: игрок #%d (%s)", s.id, pl.ID, addr)
		}
	}
	requests := s.pending
	for _, q := range s.deferred {
		requests[pendingKey(q.addr.String(), q.message.Seq)] = q
	}
	s.deferred = nil
	s.pending = make(map[string]*pending)
	for _, q := range requests {
		switch q.message.Kind {
		case p.Detonate:
			s.blastStatus = "error"
			n.lastError = "Ведущий сменился; повторите подрыв"
		case p.Steer:
			e.Steer(s.id, q.message.Direction, q.message.Seq)
		case p.StatusChange:
			if q.message.Seq == s.latestStatus {
				if _, err := e.SetStatus(s.id, q.message.Status); err != nil {
					n.lastError = err.Error()
				}
			}
		}
	}
	n.assignDeputy()
	if order > e.State.StateOrder {
		e.State.StateOrder = order
	} else if err := e.Bump(); err != nil {
		n.fail(err.Error())
		return
	}
	n.syncEngine()
	s.nextTick = time.Now().Add(time.Duration(s.config.StateDelayMS) * time.Millisecond)
	for _, pl := range s.state.Players {
		if pl.ID == s.id {
			continue
		}
		m := n.nextMessage(p.RoleChangeMsg)
		m.ReceiverID = p.ID(pl.ID)
		m.RoleChange = &p.RoleChange{SenderRole: p.RolePtr(p.Master), ReceiverRole: p.RolePtr(pl.Role), StateOrder: s.state.StateOrder}
		n.send(m, endpoint(pl))
	}
	n.broadcastState()
	n.announce(nil)
}

// Отправленные новому ведущему запросы остаются доступны для ACK.
func (n *Node) movePending(old string, addr *net.UDPAddr, receiver *int32) {
	s := n.s
	moved := s.deferred
	s.deferred = nil
	for key, q := range s.pending {
		if q.addr.String() == old {
			moved = append(moved, q)
			delete(s.pending, key)
		}
	}
	sort.Slice(moved, func(i, j int) bool { return moved[i].message.Seq < moved[j].message.Seq })
	for _, q := range moved {
		q.addr = addr
		q.message.ReceiverID = receiver
		q.sent = time.Time{}
	}
	s.deferred = moved
	n.resumeDeferred(time.Now())
}

func (n *Node) resumeDeferred(now time.Time) {
	s := n.s
	waiting := s.deferred[:0]
	for _, q := range s.deferred {
		if q.message.Kind == p.Detonate && now.Sub(q.created) >= 3*time.Second {
			s.blastStatus = "error"
			n.lastError = "Истёк срок запроса подрыва"
			continue
		}
		if err := n.enqueue(q); err != nil {
			waiting = append(waiting, q)
		}
	}
	clear(s.deferred[len(waiting):])
	s.deferred = waiting
}

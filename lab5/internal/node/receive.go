package node

import (
	"net"
	"time"
	"unicode/utf8"

	p "snakes/internal/protocol"
)

func (n *Node) receive(pkt packet) { //получаем пакет который нам передал loop
	m, err := p.Unmarshal(pkt.data)
	if err != nil || m.Version != 2 || m.Seq < 0 {
		return
	}
	if m.Kind == p.AnnouncementMsg { //Обработка анонсов
		n.receiveAnnouncement(m, pkt)
		return
	}
	if pkt.multicast {
		return
	}
	if m.Kind == p.Discover { //запрос информации об игре
		n.touch(pkt.addr)    //обновляет время последней активности отправителя, если он является известным участником
		n.announce(pkt.addr) //отправляем информацию о нашей игре
		return
	}
	s := n.s
	if s == nil || m.GameName != s.name {
		return
	}
	if m.Kind == p.Ack {
		n.receiveAck(m, pkt.addr)
		return
	}
	key := pkt.addr.String() //Проверка повторных сообщений
	// Повторный Leave подтверждается даже после удаления участника
	if w := s.windows[key]; w != nil {
		if m.Seq < w.high-1023 {
			return
		}
		if response, ok := w.responses[m.Seq]; ok {
			stamp := w.requests[m.Seq]
			if stamp.kind != m.Kind || !equalOptionalID(stamp.sender, m.SenderID) || !equalOptionalID(stamp.receiver, m.ReceiverID) {
				return
			}
			if s.engine == nil && !sameAddr(pkt.addr, s.master) {
				return
			}
			if m.Kind != p.JoinMsg && (response.ReceiverID != nil && !sameID(m.SenderID, *response.ReceiverID) || response.SenderID != nil && m.ReceiverID != nil && !sameID(m.ReceiverID, *response.SenderID)) {
				return
			}
			n.rawSend(response, pkt.addr) //Повторно отправляем сохранённый ответ
			n.touch(pkt.addr)
			return
		}
	}
	if s.engine != nil {
		n.receiveAsMaster(m, pkt.addr)
	} else {
		n.receiveAsClient(m, pkt.addr)
	}
}
func (n *Node) receiveAnnouncement(m p.Message, pkt packet) {
	for _, a := range m.Games {
		if err := p.ValidateAnnouncement(a); err != nil {
			continue
		}
		validEndpoints := true
		for _, pl := range a.Players {
			if pl.Role != p.Master && (pl.IP == "" || pl.Port == 0) {
				validEndpoints = false
			}
		}
		if !validEndpoints {
			continue
		}
		if !pkt.multicast && n.s != nil && a.GameName == n.s.name {
			n.touch(pkt.addr)
		}
		a.Players = append([]p.Player(nil), a.Players...)
		for i := range a.Players {
			if a.Players[i].Role == p.Master {
				a.Players[i].IP = pkt.addr.IP.String()
				a.Players[i].Port = int32(pkt.addr.Port)
			}
		}
		source := "LAN"
		if !pkt.multicast {
			source = "UDP"
			if sameAddr(pkt.addr, n.catalog) {
				source = "Интернет"
			}
		}
		entry := GameEntry{Endpoint: pkt.addr.String(), Source: source, Announcement: a, seen: time.Now()}
		key := a.GameName + "@" + pkt.addr.String()
		if _, exists := n.games[key]; exists || len(n.games) < 256 {
			n.games[key] = entry
		}
		s := n.s
		if s != nil && s.engine == nil && a.GameName == s.name && sameAddr(pkt.addr, s.master) {
			if pkt.multicast && !s.joinAck {
				n.touch(pkt.addr)
			}
			if s.config == nil {
				cfg := a.Config
				s.config = &cfg
				n.applyBuffered()
			}
			if s.masterID == 0 {
				for _, pl := range a.Players {
					if pl.Role == p.Master {
						s.masterID = pl.ID
					}
				}
			}
		}
	}
}

// сохранение ответа на сообщение
func (n *Node) cache(m, response p.Message, addr *net.UDPAddr) bool {
	s := n.s
	if s == nil {
		return false
	}
	key := addr.String() //Получаем историю сообщений конкретного отправителя
	w := s.windows[key]
	if w == nil {
		if len(s.windows) >= maxEndpoints {
			return false
		}
		w = &window{high: -1, responses: make(map[int64]p.Message), requests: make(map[int64]requestStamp)}
		s.windows[key] = w
	}
	if m.Seq > w.high {
		w.high = m.Seq
		for seq := range w.responses {
			if seq < w.high-1023 {
				delete(w.responses, seq)
				delete(w.requests, seq)
			}
		}
	}
	w.responses[m.Seq] = response
	w.requests[m.Seq] = requestStamp{m.Kind, m.SenderID, m.ReceiverID}
	return true
}
func equalOptionalID(a, b *int32) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// отправляем ack
func (n *Node) ack(m p.Message, addr *net.UDPAddr) {
	s := n.s
	if s == nil {
		return
	}
	response := p.Message{Version: 2, Kind: p.Ack, Seq: m.Seq, GameName: s.name, ReceiverID: m.SenderID}
	if s.id > 0 {
		response.SenderID = p.ID(s.id)
	} else if s.provisionalID > 0 {
		response.SenderID = p.ID(s.provisionalID)
	} else if m.Kind == p.Ping {
		// До Join ACK адресуем только этот ответ, не запоминая ID.
		response.SenderID = m.ReceiverID
	}
	if n.cache(m, response, addr) {
		n.rawSend(response, addr)
	}
}

// отказ в выполнении запроса(игрок хочет подключиться а мест нет)
func (n *Node) reject(m p.Message, addr *net.UDPAddr, text string) {
	if len(text) > 128 {
		text = text[:128]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	response := n.nextMessage(p.ErrorMsg)
	response.ReceiverID = m.SenderID
	response.Error = &p.Error{Message: text, RequestSeq: m.Seq}
	if n.cache(m, response, addr) {
		n.send(response, addr)
	}
}
func (n *Node) receiveAck(m p.Message, addr *net.UDPAddr) {
	s := n.s
	q := s.pending[pendingKey(addr.String(), m.Seq)]
	if q == nil {
		return
	}
	if q.message.Kind == p.JoinMsg { //подключились
		if !sameAddr(addr, s.master) || m.SenderID == nil || *m.SenderID <= 0 || m.ReceiverID == nil || *m.ReceiverID <= 0 {
			return
		}
		//проверяем, совпадает ли полученный ID с предварительным
		if s.provisionalID > 0 && *m.ReceiverID != s.provisionalID {
			return
		}
		s.id = *m.ReceiverID
		s.masterID = *m.SenderID
		s.joinAck = true
		s.recovering = time.Time{}
		s.join = nil
		s.peers[addr.String()] = &peer{addr: addr, lastSeen: time.Now(), lastSent: time.Now()}
	} else {
		if q.message.ReceiverID != nil && !sameID(m.SenderID, *q.message.ReceiverID) {
			return
		}
		if s.id > 0 && !sameID(m.ReceiverID, s.id) {
			return
		}
	}
	delete(s.pending, pendingKey(addr.String(), m.Seq))
	if q.message.Kind == p.Detonate {
		s.blastStatus = "done"
	}
	if pr := s.peers[addr.String()]; pr != nil { //Обновляем активность отправителя
		pr.lastSeen = time.Now()
	}
	if !s.leaving.IsZero() { //Обрабатываем выход из игры
		if q.message.Kind == p.Leave || q.message.Kind == p.RoleChangeMsg && m.Seq == s.handoffRole {
			n.endSession()
			return
		} //мы обычный чел
		//мы мастер
		if q.message.Kind == p.StateMsg && m.Seq == s.handoffState {
			deputy := n.deputy()
			if deputy == nil {
				n.endSession()
				return
			}
			if s.state.StateOrder == 2147483647 { //проверка на переполнение
				n.endSession()
				return
			}
			r := n.nextMessage(p.RoleChangeMsg) //Передаём роль мастера
			r.ReceiverID = p.ID(deputy.ID)
			r.RoleChange = &p.RoleChange{SenderRole: p.RolePtr(p.Normal), ReceiverRole: p.RolePtr(p.Master), StateOrder: s.state.StateOrder + 1}
			s.handoffRole = r.Seq
			n.send(r, endpoint(*deputy))
		}
	}
	n.applyBuffered()
}
func (n *Node) receiveAsMaster(m p.Message, addr *net.UDPAddr) {
	s := n.s
	if !s.leaving.IsZero() && m.Kind != p.Ping {
		return
	}
	if m.Kind == p.JoinMsg { //подключение игрока
		if !s.leaving.IsZero() || m.Join == nil || m.Join.GameName != s.name || m.SenderID != nil {
			return
		}
		if m.ReceiverID != nil && !sameID(m.ReceiverID, s.id) {
			return
		}
		if s.windows[addr.String()] == nil && len(s.windows) >= maxEndpoints {
			return
		}
		var id int32
		for _, pl := range s.state.Players {
			if pl.ID != s.id && sameAddr(endpoint(pl), addr) {
				id = pl.ID
				break
			}
		}
		added := false
		if id == 0 {
			var err error
			id, err = s.engine.AddPlayer(m.Join.PlayerName, m.Join.PlayerType, m.Join.RequestedStatus, p.Normal, addr.IP.String(), int32(addr.Port))
			if err != nil {
				n.reject(m, addr, err.Error())
				return
			}
			added = true
		}
		s.peers[addr.String()] = &peer{addr: addr, lastSeen: time.Now(), lastSent: time.Now()}
		response := p.Message{Version: 2, Kind: p.Ack, Seq: m.Seq, GameName: s.name, SenderID: p.ID(s.id), ReceiverID: p.ID(id)}
		n.cache(m, response, addr)
		n.rawSend(response, addr)
		n.publishState(added)
		n.announce(addr)
		return
	}
	if !sameID(m.ReceiverID, s.id) || m.SenderID == nil {
		return
	}
	pl := player(s.state, *m.SenderID)
	if pl == nil || pl.ID == s.id || !sameAddr(endpoint(*pl), addr) {
		return
	}
	switch m.Kind {
	case p.Detonate:
		if m.CheatCode != cheatCode {
			n.reject(m, addr, "неверный чит-код")
			return
		}
		if err := n.detonate(pl.ID, m.TargetID); err != nil {
			n.reject(m, addr, err.Error())
			return
		}
	case p.Ping:
	case p.Steer:
		if m.Direction < p.Up || m.Direction > p.Right {
			return
		}
		if pl.Status == p.Playing {
			s.engine.Steer(pl.ID, m.Direction, m.Seq)
		}
	case p.StatusChange:
		if m.Status != p.Playing && m.Status != p.Viewing {
			return
		}
		previous, exists := s.statusSeq[pl.ID]
		if !exists || m.Seq > previous {
			s.statusSeq[pl.ID] = m.Seq
			changed, err := s.engine.SetStatus(pl.ID, m.Status)
			if err != nil {
				n.reject(m, addr, err.Error())
				n.touch(addr)
				return
			}
			n.ack(m, addr)
			n.touch(addr)
			n.publishState(changed)
			return
		}
	case p.Leave:
		n.ack(m, addr)
		n.removePeer(pl.ID)
		return
	case p.ErrorMsg:
		if m.Error == nil {
			return
		}
		q := s.pending[pendingKey(addr.String(), m.Error.RequestSeq)]
		if q != nil {
			delete(s.pending, pendingKey(addr.String(), m.Error.RequestSeq))
			n.lastError = m.Error.Message
		}
	default:
		return
	}
	n.touch(addr)
	n.ack(m, addr)
}
func (n *Node) touch(addr *net.UDPAddr) { //обновление активности игрока
	if n.s != nil {
		if !n.s.joinAck && sameAddr(addr, n.s.master) {
			n.s.lastMasterActivity = time.Now()
			n.s.recovering = time.Time{}
		}
		if pr := n.s.peers[addr.String()]; pr != nil {
			pr.lastSeen = time.Now()
		}
	}
}
func (n *Node) receiveAsClient(m p.Message, addr *net.UDPAddr) {
	s := n.s
	fromMaster := sameAddr(addr, s.master)
	fromDeputy := false
	if d := n.deputy(); d != nil {
		fromDeputy = sameAddr(addr, endpoint(*d)) && sameID(m.SenderID, d.ID)
	}
	if !fromMaster && !fromDeputy {
		return
	}
	if m.SenderID == nil || *m.SenderID <= 0 {
		return
	}
	if fromMaster && s.masterID > 0 && !sameID(m.SenderID, s.masterID) {
		return
	}
	own := s.id
	if own == 0 {
		own = s.provisionalID
	}
	if own > 0 && !sameID(m.ReceiverID, own) {
		return
	}
	if own == 0 && (m.ReceiverID == nil || *m.ReceiverID <= 0) && m.Kind != p.ErrorMsg {
		return
	}
	if fromDeputy && !fromMaster && m.Kind != p.StateMsg && m.Kind != p.RoleChangeMsg {
		return
	}
	switch m.Kind {
	case p.StateMsg:
		if m.State == nil {
			return
		}
		st := cloneState(*m.State)
		// Loopback в снимке относится к ноутбуку отправителя, а не получателя.
		if !addr.IP.IsLoopback() {
			for i := range st.Players {
				if net.ParseIP(st.Players[i].IP).IsLoopback() {
					st.Players[i].IP = addr.IP.String()
				}
			}
		}
		for _, pl := range st.Players {
			if pl.ID != *m.SenderID && (pl.IP == "" || pl.Port == 0) {
				return
			}
		}
		sender := player(&st, *m.SenderID)
		if sender == nil || sender.Role != p.Master {
			return
		}
		sender.IP = addr.IP.String()
		sender.Port = int32(addr.Port)
		if m.ReceiverID == nil {
			return
		}
		me := player(&st, *m.ReceiverID)
		if me == nil || (!s.joinAck && (me.ID == sender.ID || !n.matchesLocalEndpoint(endpoint(*me), addr))) {
			return
		}
		if s.config != nil {
			if p.ValidateState(st, *s.config) != nil {
				return
			}
		}
		if fromDeputy && !fromMaster {
			if s.state != nil && st.StateOrder <= s.state.StateOrder {
				return
			}
			n.switchMaster(addr, *m.SenderID)
		}
		if own == 0 {
			s.provisionalID = *m.ReceiverID
		}
		if s.masterID == 0 {
			s.masterID = *m.SenderID
		}
		if s.state == nil || st.StateOrder > s.state.StateOrder {
			s.state = &st
		}
		n.ack(m, addr)
		n.touch(addr)
		n.applyBuffered()
		return
	case p.Ping:
		if own == 0 {
			n.touch(addr)
			n.ack(m, addr)
			return
		}
	case p.RoleChangeMsg:
		if m.RoleChange == nil || m.RoleChange.SenderRole == nil && m.RoleChange.ReceiverRole == nil {
			return
		}
		r := m.RoleChange
		if s.state != nil && r.StateOrder <= s.state.StateOrder {
			n.ack(m, addr)
			n.touch(addr)
			return
		}
		if r.StateOrder < s.roleOrder {
			n.ack(m, addr)
			n.touch(addr)
			return
		}
		if fromDeputy && !fromMaster {
			if r.SenderRole == nil || *r.SenderRole != p.Master {
				return
			}
			n.switchMaster(addr, *m.SenderID)
		} else if r.ReceiverRole != nil && *r.ReceiverRole == p.Master {
			me := player(s.state, s.id)
			if me == nil || me.Role != p.Deputy || r.SenderRole == nil || *r.SenderRole != p.Normal {
				return
			}
			n.ack(m, addr)
			n.promote(r.StateOrder)
			return
		} else if r.ReceiverRole != nil && *r.ReceiverRole != p.Deputy && *r.ReceiverRole != p.Normal {
			return
		}
		s.roleOrder = r.StateOrder
		// Уведомление о роли не меняет принятый снимок состояния.
		if r.ReceiverRole != nil {
			role := *r.ReceiverRole
			s.announcedRole = &role
		}
	case p.ErrorMsg:
		if m.Error == nil {
			return
		}
		q := s.pending[pendingKey(addr.String(), m.Error.RequestSeq)]
		if q == nil {
			n.ack(m, addr)
			return
		}
		delete(s.pending, pendingKey(addr.String(), m.Error.RequestSeq))
		if q.message.Kind == p.Detonate {
			s.blastStatus = "error"
		}
		n.lastError = m.Error.Message
		n.ack(m, addr)
		if q.message.Kind == p.JoinMsg {
			n.endSession()
		}
		return
	default:
		return
	}
	n.touch(addr)
	n.ack(m, addr)
}
func (n *Node) applyBuffered() {
	s := n.s
	if s == nil || s.engine != nil || !s.joinAck || s.config == nil || s.state == nil {
		return
	}
	if p.ValidateState(*s.state, *s.config) != nil {
		n.fail("Получено некорректное состояние игры")
		return
	}
	if player(s.state, s.id) == nil {
		n.fail("Ведущий исключил участника из игры")
		return
	}
}

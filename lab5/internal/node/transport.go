package node

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"sort"
	"strconv"
	"time"

	"golang.org/x/net/ipv4"
	p "snakes/internal/protocol"
)

func New(opts Options) (*Node, error) {
	if opts.Listen == "" {
		opts.Listen = ":0"
	}
	if opts.Catalog == "" {
		opts.Catalog = DefaultCatalog
	}
	n := &Node{opts: opts, rx: make(chan packet, 256), commands: make(chan request, 32), dns: make(chan *net.UDPAddr, 1), stop: make(chan struct{}), done: make(chan struct{}), games: make(map[string]GameEntry)}
	//rx - входящие udp пакеты
	//commands - команды из браузера
	if err := n.openSocket(); err != nil {
		return nil, err
	}
	if !opts.DisableMulticast {
		n.openMulticast()
	}
	n.publishView()
	n.workers.Add(1)
	go n.resolveCatalog()
	go n.loop()
	return n, nil
}
func (n *Node) openSocket() error {
	addr, err := net.ResolveUDPAddr("udp4", n.opts.Listen)
	if err != nil {
		return err
	}
	c, err := net.ListenUDP("udp4", addr) //создаем сокет и привязываем к адресу и порту
	if err != nil {
		return err
	}
	n.localIPs = make(map[string]bool)
	addresses, _ := net.InterfaceAddrs()
	for _, a := range addresses {
		if subnet, ok := a.(*net.IPNet); ok && subnet.IP.To4() != nil {
			n.localIPs[subnet.IP.String()] = true
		}
	}
	n.conn = c
	n.multiSender = ipv4.NewPacketConn(c) //обертка над сокетом,позволяет управлять параметрами
	_ = n.multiSender.SetMulticastTTL(1)
	_ = n.multiSender.SetMulticastLoopback(true)
	n.generation++ //номер поколения сокета увеличиваем
	n.readerDone = make(chan struct{})
	n.workers.Add(1)
	go n.read(c, false, n.generation, n.readerDone)
	return nil
}
func (n *Node) rotateSocket() error { //пересоздание сокета
	if n.conn != nil {
		_ = n.conn.Close()
		<-n.readerDone
	}
	// Новый UDP-адрес отделяет сессию от старых пакетов.
	n.opts.Listen = ":0"
	return n.openSocket()
}

// получение udp пакетов
func (n *Node) read(c *net.UDPConn, multi bool, generation int, done chan struct{}) {
	defer n.workers.Done()
	if done != nil {
		defer close(done)
	}
	buf := make([]byte, p.MaxDatagram+1)
	for {
		size, addr, err := c.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) { //Сокет закрыли
				return
			}
			select {
			case <-n.stop: //Программа завершает работу
				return
			default:
			}
			continue
		}
		if size > p.MaxDatagram {
			continue
		}
		b := append([]byte(nil), buf[:size]...) //копируем полученные данные так как buf перезапишется на след итерации
		select {
		case n.rx <- packet{b, addr, multi, generation}: //отправляем пакет в канал
		case <-n.stop:
			return
		default:
		}
	}
}
func (n *Node) openMulticast() { //подпишись и поставь лайк
	group, _ := net.ResolveUDPAddr("udp4", multicastAddress)
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ip, _, _ := net.ParseCIDR(a.String())
			if ip.To4() != nil {
				n.interfaces = append(n.interfaces, iface)
				break
			}
		}
	}
	if len(n.interfaces) == 0 {
		n.warning = "Нет IPv4-интерфейсов multicast; интернет-каталог доступен отдельно"
		return
	}
	var err error
	// ListenMulticastUDP включает совместное использование порта.
	joined := -1
	for i := range n.interfaces { //создаем сокет и оформляем подписку
		n.multi, err = net.ListenMulticastUDP("udp4", &n.interfaces[i], group)
		if err == nil {
			joined = i
			break
		}
	}
	if joined < 0 {
		n.warning = "Локальное обнаружение: " + err.Error()
		return
	}
	pc := ipv4.NewPacketConn(n.multi)
	_ = pc.SetMulticastLoopback(true)
	for i := 0; i < len(n.interfaces); i++ { //добавляем остальные подписки к уже созданному сокету
		if i == joined {
			continue
		}
		if err := pc.JoinGroup(&n.interfaces[i], group); err != nil {
			n.warning = "Не удалось включить multicast на " + n.interfaces[i].Name
		}
	}
	n.workers.Add(1)
	go n.read(n.multi, true, 0, nil) //запускаем чтение
}
func (n *Node) resolveCatalog() { //разолвим доменное имя сервера курса
	defer n.workers.Done()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-n.stop:
			return
		case <-timer.C:
		}
		host, port, err := net.SplitHostPort(n.opts.Catalog)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			//таймаут 2сек
			ips, e := net.DefaultResolver.LookupIP(ctx, "ip4", host)
			cancel()
			portNum, e2 := strconv.Atoi(port)
			if e == nil && e2 == nil && portNum > 0 && portNum <= 65535 && len(ips) > 0 {
				select {
				case n.dns <- &net.UDPAddr{IP: ips[0], Port: portNum}:
				case <-n.stop:
					return
				default:
				}
			}
		}
		timer.Reset(30 * time.Second) //резолвим повторно через 30 сек
	}
}
func (n *Node) loop() { //основной цикл событий
	//ждёт, пока произойдёт какое-либо событие, и обрабатывает его
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	defer func() {
		_ = n.conn.Close()
		if n.multi != nil {
			_ = n.multi.Close()
		}
		n.workers.Wait()
		close(n.done)
	}()
	for {
		select {
		case <-n.stop: //завершаем работу узла
			return
		case addr := <-n.dns: //Получаем результат DNS-запроса и сохраняем адрес сервера курса
			n.catalog = addr
		case r := <-n.commands: //Получаем команду пользователя из браузера
			if err := r.ctx.Err(); err != nil { //не отменен ли запрос
				r.done <- err
				continue
			}
			err := n.command(r.command) //Выполняем команду
			if err != nil {
				n.lastError = err.Error()
			}
			n.publishView() //Обновляем представление для браузера
			r.done <- err
		case pkt := <-n.rx: //Получаем сетевой пакет
			if pkt.multicast || pkt.generation == n.generation {
				n.receive(pkt)
			}
		case now := <-ticker.C: //обслуживание сетевого узла(движение змейки,отправка сообщений)
			n.maintenance(now)
			n.publishView()
		}
	}
}
func (n *Node) publishView() { //подготавливает актуальную информацию для отображения в браузере
	v := View{Endpoint: n.conn.LocalAddr().String(), Catalog: n.opts.Catalog, Games: make([]GameEntry, 0, len(n.games)), Error: n.lastError, Warning: n.warning}
	v.Games = n.visibleGames()
	sort.Slice(v.Games, func(i, j int) bool { //сортируем доступные игры по названию
		if v.Games[i].GameName != v.Games[j].GameName {
			return v.Games[i].GameName < v.Games[j].GameName
		}
		return v.Games[i].Endpoint < v.Games[j].Endpoint
	})
	if s := n.s; s != nil {
		phase := "active" //Мы подключены к игре
		if !s.joinAck {
			phase = "joining" //Ожидаем подтверждения подключения
		}
		if s.config == nil {
			phase = "configuration" //Ожидаем конфигурацию игры
		}
		if !s.leaving.IsZero() { //Выходим из игры
			phase = "leaving"
		}
		v.Session = &SessionView{GameName: s.name, MyID: s.id, Phase: phase, Config: s.config, State: s.state}
		v.Session.AutoFood = s.autoFood
		v.Session.CheatEnabled, v.Session.BlastStatus = s.cheatEnabled, s.blastStatus
		if !s.joinAck || s.config == nil {
			v.Session.State = nil
		}
		if s.master != nil {
			v.Session.Master = s.master.String()
		}
	}
	//Браузер может запросить состояние одновременно с тем, как loop() его обновляет
	n.viewMu.Lock()
	n.view = cloneView(v)
	n.viewMu.Unlock()
}
func cloneView(v View) View {
	out := v
	out.Games = append([]GameEntry{}, v.Games...)
	for i := range out.Games {
		out.Games[i].Players = append([]p.Player(nil), v.Games[i].Players...)
	}
	if v.Session != nil {
		s := *v.Session
		out.Session = &s
		if s.Config != nil {
			cfg := *s.Config
			s.Config = &cfg
		}
		if s.State != nil {
			st := cloneState(*s.State)
			s.State = &st
		}
	}
	return out
}
func cloneState(s p.State) p.State {
	s.Players = append([]p.Player(nil), s.Players...)
	s.Foods = append([]p.Coord(nil), s.Foods...)
	s.Snakes = append([]p.Snake(nil), s.Snakes...)
	for i := range s.Snakes {
		s.Snakes[i].Points = append([]p.Coord(nil), s.Snakes[i].Points...)
	}
	return s
}

// создание сетевого сообщения
func (n *Node) nextMessage(kind p.Kind) p.Message {
	if n.seq == math.MaxInt64 {
		n.fail("Исчерпан счётчик сообщений")
		return p.Message{Seq: -1}
	}
	m := p.Message{Version: 2, Kind: kind, Seq: n.seq}
	n.seq++
	if n.s != nil {
		m.GameName = n.s.name
		if n.s.id > 0 {
			m.SenderID = p.ID(n.s.id)
		}
	}
	return m
}

// ключ ожидающего сообщения
func pendingKey(addr string, seq int64) string { return addr + "/" + strconv.FormatInt(seq, 10) }

// отправляем сообщение
func (n *Node) rawSend(m p.Message, addr *net.UDPAddr) bool {
	if addr == nil || m.Seq < 0 {
		return false
	}
	data, err := p.Marshal(m)
	if err != nil {
		n.fail("Ошибка исходящего protobuf: " + err.Error())
		return false
	}
	_ = n.conn.SetWriteDeadline(time.Now().Add(10 * time.Millisecond))
	_, err = n.conn.WriteToUDP(data, addr)
	if err == nil && n.s != nil && m.Kind != p.Ack && m.Kind != p.Discover && m.Kind != p.AnnouncementMsg {
		key := addr.String()
		if m.Seq > n.s.sentHigh[key] {
			n.s.sentHigh[key] = m.Seq
		}
	}
	if n.s != nil {
		if peer := n.s.peers[addr.String()]; peer != nil {
			peer.lastSent = time.Now()
		}
	}
	return err == nil
}

// отправка с ожиданием подтверждения
func (n *Node) send(m p.Message, addr *net.UDPAddr) error {
	s := n.s
	if s == nil || addr == nil {
		return errors.New("нет соединения")
	}
	now := time.Now()
	if err := n.enqueue(&pending{message: m, addr: addr, sent: now, created: now}); err != nil {
		return err
	}
	if m.Kind == p.StatusChange {
		s.latestStatus = m.Seq
		if s.state != nil {
			s.statusOrder = s.state.StateOrder
		}
	}
	n.rawSend(m, addr)
	if n.s != s {
		return errors.New("сессия завершена")
	}
	return n.expirePending(addr, s.sentHigh[addr.String()])
}

func (n *Node) enqueue(item *pending) error {
	s := n.s
	m, addr := item.message, item.addr
	dest := addr.String()
	count := 0
	var victim string
	for k, q := range s.pending {
		if !sameAddr(q.addr, addr) {
			continue
		}
		count++
		kind := q.message.Kind
		if kind != p.Steer && kind != p.Ping && kind != p.StateMsg {
			continue
		}
		if !s.leaving.IsZero() && q.message.Seq == s.handoffState {
			continue
		}
		if kind == m.Kind {
			if q.message.Seq > m.Seq {
				return nil
			}
			victim = k
			break
		}
		victim = k
	}
	if victim != "" && (s.pending[victim].message.Kind == m.Kind || count >= 64) {
		delete(s.pending, victim)
	} else if count >= 64 {
		return errors.New("Очередь UDP заполнена")
	}
	s.pending[pendingKey(dest, m.Seq)] = item
	return nil
}

func (n *Node) expirePending(addr *net.UDPAddr, high int64) error {
	s := n.s
	dest := addr.String()
	// Управляющие запросы за окном требуют отдельного решения по типу операции.
	for k, q := range s.pending {
		if !sameAddr(q.addr, addr) || high-q.message.Seq < 1024 {
			continue
		}
		delete(s.pending, k)
		switch q.message.Kind {
		case p.JoinMsg, p.StatusChange:
			if q.message.Kind == p.StatusChange {
				me := player(s.state, s.id)
				if q.message.Seq != s.latestStatus || (me != nil && s.state.StateOrder > s.statusOrder && me.Status == q.message.Status) {
					continue
				}
			}
			retry := q.message
			retry.Seq = n.nextMessage(retry.Kind).Seq
			if n.s != s {
				return errors.New("сессия завершена")
			}
			if retry.Kind == p.JoinMsg {
				s.join = &retry
			} else {
				s.latestStatus = retry.Seq
			}
			s.pending[pendingKey(dest, retry.Seq)] = &pending{message: retry, addr: addr, sent: time.Now(), created: time.Now()}
			n.rawSend(retry, addr)
		case p.Leave:
			n.endSession()
			return nil
		case p.Detonate:
			s.blastStatus = "error"
			n.lastError = "Подрыв не подтверждён"
		}
	}
	return nil
}

func (n *Node) matchesLocalEndpoint(candidate, remote *net.UDPAddr) bool {
	local := n.conn.LocalAddr().(*net.UDPAddr)
	if candidate.Port != local.Port {
		return false
	}
	if !local.IP.IsUnspecified() {
		return local.IP.Equal(candidate.IP)
	}
	// Для сокета на 0.0.0.0 исходящий интерфейс выбирает маршрут до ведущего.
	route, err := net.DialUDP("udp4", nil, remote)
	if err != nil {
		return false
	}
	defer route.Close()
	return route.LocalAddr().(*net.UDPAddr).IP.Equal(candidate.IP)
}
func player(state *p.State, id int32) *p.Player {
	if state != nil {
		for i := range state.Players {
			if state.Players[i].ID == id {
				return &state.Players[i]
			}
		}
	}
	return nil
}
func endpoint(pl p.Player) *net.UDPAddr {
	return &net.UDPAddr{IP: net.ParseIP(pl.IP).To4(), Port: int(pl.Port)}
}
func sameID(ptr *int32, id int32) bool { return ptr != nil && *ptr == id }
func sameAddr(a, b *net.UDPAddr) bool {
	return a != nil && b != nil && a.Port == b.Port && a.IP.Equal(b.IP)
}
func (n *Node) fail(text string) { n.lastError = text; n.endSession() }
func (n *Node) active() bool {
	return n.s != nil && n.s.joinAck && n.s.config != nil && n.s.state != nil
}
func newSession(name string) *session {
	return &session{sentHigh: make(map[string]int64), advertiserID: rand.Uint64(), name: name, peers: make(map[string]*peer), windows: make(map[string]*window), pending: make(map[string]*pending), statusSeq: make(map[int32]int64), roleOrder: -1, handoffState: -1, handoffRole: -1, started: time.Now()}
}
func (n *Node) requireActive() error {
	if !n.active() {
		return fmt.Errorf("сначала подключитесь к игре")
	}
	return nil
}

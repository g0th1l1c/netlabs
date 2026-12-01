package node

import (
	"context"
	"errors"
	"fmt"
	"math"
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
	c, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return err
	}
	n.conn = c
	n.multiSender = ipv4.NewPacketConn(c)
	_ = n.multiSender.SetMulticastTTL(1)
	_ = n.multiSender.SetMulticastLoopback(true)
	n.generation++
	n.readerDone = make(chan struct{})
	n.workers.Add(1)
	go n.read(c, false, n.generation, n.readerDone)
	return nil
}
func (n *Node) rotateSocket() error {
	if n.conn != nil {
		_ = n.conn.Close()
		<-n.readerDone
	}
	// A new session must use a new endpoint; explicit -udp binds are only used
	// initially. This prevents packets from an old session being accepted.
	n.opts.Listen = ":0"
	return n.openSocket()
}
func (n *Node) read(c *net.UDPConn, multi bool, generation int, done chan struct{}) {
	defer n.workers.Done()
	if done != nil {
		defer close(done)
	}
	buf := make([]byte, p.MaxDatagram+1)
	for {
		size, addr, err := c.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-n.stop:
				return
			default:
			}
			continue
		}
		if size > p.MaxDatagram {
			continue
		}
		b := append([]byte(nil), buf[:size]...)
		select {
		case n.rx <- packet{b, addr, multi, generation}:
		case <-n.stop:
			return
		default:
		}
	}
}
func (n *Node) openMulticast() {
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
	// Go configures SO_REUSEADDR for multicast on both Unix and Windows.
	joined := -1
	for i := range n.interfaces {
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
	for i := 0; i < len(n.interfaces); i++ {
		if i == joined {
			continue
		}
		if err := pc.JoinGroup(&n.interfaces[i], group); err != nil {
			n.warning = "Не удалось включить multicast на " + n.interfaces[i].Name
		}
	}
	n.workers.Add(1)
	go n.read(n.multi, true, 0, nil)
}
func (n *Node) resolveCatalog() {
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
		timer.Reset(30 * time.Second)
	}
}
func (n *Node) loop() {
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
		case <-n.stop:
			return
		case addr := <-n.dns:
			n.catalog = addr
		case r := <-n.commands:
			if err := r.ctx.Err(); err != nil {
				r.done <- err
				continue
			}
			err := n.command(r.command)
			if err != nil {
				n.lastError = err.Error()
			}
			n.publishView()
			r.done <- err
		case pkt := <-n.rx:
			if pkt.multicast || pkt.generation == n.generation {
				n.receive(pkt)
			}
		case now := <-ticker.C:
			n.maintenance(now)
			n.publishView()
		}
	}
}
func (n *Node) publishView() {
	v := View{Endpoint: n.conn.LocalAddr().String(), Catalog: n.opts.Catalog, Games: make([]GameEntry, 0, len(n.games)), Error: n.lastError, Warning: n.warning}
	for _, g := range n.games {
		v.Games = append(v.Games, g)
	}
	sort.Slice(v.Games, func(i, j int) bool {
		if v.Games[i].GameName != v.Games[j].GameName {
			return v.Games[i].GameName < v.Games[j].GameName
		}
		return v.Games[i].Endpoint < v.Games[j].Endpoint
	})
	if s := n.s; s != nil {
		phase := "active"
		if !s.joinAck {
			phase = "joining"
		}
		if s.config == nil {
			phase = "configuration"
		}
		if !s.leaving.IsZero() {
			phase = "leaving"
		}
		v.Session = &SessionView{GameName: s.name, MyID: s.id, Phase: phase, Config: s.config, State: s.state}
		if !s.joinAck || s.config == nil {
			v.Session.State = nil
		}
		if s.master != nil {
			v.Session.Master = s.master.String()
		}
	}
	// Clone before releasing the actor-owned data to readers.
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
func pendingKey(addr string, seq int64) string { return addr + "/" + strconv.FormatInt(seq, 10) }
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
	if n.s != nil {
		if peer := n.s.peers[addr.String()]; peer != nil {
			peer.lastSent = time.Now()
		}
	}
	return err == nil
}
func (n *Node) send(m p.Message, addr *net.UDPAddr) {
	s := n.s
	if s == nil {
		return
	}
	key := addr.String()
	count := 0
	for k, q := range s.pending {
		if q.addr.String() != key {
			continue
		}
		if m.Seq-q.message.Seq >= 1024 || ((m.Kind == p.StateMsg || m.Kind == p.Steer || m.Kind == p.Ping) && q.message.Kind == m.Kind) {
			delete(s.pending, k)
			continue
		}
		count++
	}
	if count >= 64 { // reserve room for controls by discarding replaceable traffic
		for k, q := range s.pending {
			if q.addr.String() == key && (q.message.Kind == p.Ping || q.message.Kind == p.Steer || q.message.Kind == p.StateMsg) {
				delete(s.pending, k)
				count--
				break
			}
		}
		if count >= 64 {
			n.lastError = "Очередь UDP заполнена; повторите действие после восстановления связи"
			return
		}
	}
	s.pending[pendingKey(key, m.Seq)] = &pending{message: m, addr: addr, sent: time.Now(), created: time.Now()}
	n.rawSend(m, addr)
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
	return &session{name: name, peers: make(map[string]*peer), windows: make(map[string]*window), pending: make(map[string]*pending), statusSeq: make(map[int32]int64), roleOrder: -1, handoffState: -1, handoffRole: -1, started: time.Now()}
}
func (n *Node) requireActive() error {
	if !n.active() {
		return fmt.Errorf("сначала подключитесь к игре")
	}
	return nil
}

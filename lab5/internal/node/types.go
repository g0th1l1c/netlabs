package node

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
	"snakes/internal/game"
	p "snakes/internal/protocol"
)

const DefaultCatalog = "snakes.ippolitov.me:9193" //Адрес сервера, у которого можно запрашивать список игр
const multicastAddress = "239.192.0.4:9193"
const retryDelay = 100 * time.Millisecond
const peerTimeout = time.Second //таймаут сообщений от участника
const maxEndpoints = 64

type Options struct {
	Listen, Catalog  string
	DisableMulticast bool
}
type Command struct { //команда пользователя, поступающая из браузера.
	TargetID  int32       `json:"target_id"`
	Code      string      `json:"code"`
	Action    string      `json:"action"`
	Name      string      `json:"name"`
	GameName  string      `json:"game_name"`
	Endpoint  string      `json:"endpoint"`
	Config    p.Config    `json:"config"`
	Status    p.Status    `json:"status"`
	Direction p.Direction `json:"direction"`
}
type GameEntry struct { //1 обнаруженная игря
	Endpoint string `json:"endpoint"`
	Source   string `json:"source"`
	p.Announcement
	seen time.Time
}
type SessionView struct {
	AutoFood     bool      `json:"auto_food"` //представление текущей игровой сессии для браузера
	CheatEnabled bool      `json:"cheat_enabled"`
	BlastStatus  string    `json:"blast_status"`
	GameName     string    `json:"game_name"`
	MyID         int32     `json:"my_id"`
	Master       string    `json:"master"` //сетевой адрес ведущего
	Phase        string    `json:"phase"`  //Текущая фаза подключения или игры
	Config       *p.Config `json:"config"`
	State        *p.State  `json:"state"`
}
type View struct {
	Endpoint string       `json:"endpoint"`
	Catalog  string       `json:"catalog"`
	Games    []GameEntry  `json:"games"`
	Session  *SessionView `json:"session"`
	Error    string       `json:"error"`
	Warning  string       `json:"warning"`
}
type packet struct {
	data       []byte
	addr       *net.UDPAddr
	multicast  bool
	generation int // поколение сокета - может пересоздатся сокет,тогда игнорируем старые сообщения
}
type request struct {
	ctx     context.Context
	command Command
	done    chan error
}
type pending struct { //отправленное сообщение, подтверждение которого мы ожидаем
	message p.Message
	addr    *net.UDPAddr
	sent    time.Time //время первоначального создания записи о сообщении
	created time.Time //время последней отправки сообщения
}
type window struct { //если ack потерялся
	high      int64
	responses map[int64]p.Message
	requests  map[int64]requestStamp
}
type requestStamp struct {
	kind             p.Kind
	sender, receiver *int32
}
type peer struct {
	outboundIP         net.IP
	addr               *net.UDPAddr
	lastSeen, lastSent time.Time
}
type session struct {
	deferred                              []*pending
	sentHigh                              map[string]int64
	advertiserID                          uint64
	autoFood                              bool
	foodOrder                             int32
	statusOrder                           int32
	latestStatus                          int64
	cheatEnabled                          bool
	blastStatus                           string
	name                                  string
	id, masterID                          int32
	master                                *net.UDPAddr
	config                                *p.Config
	state                                 *p.State
	engine                                *game.Engine
	join                                  *p.Message
	joinAck                               bool
	provisionalID                         int32
	started, lastConfigDiscover, nextTick time.Time
	lastMasterActivity                    time.Time
	recovering                            time.Time
	oldMaster                             string
	leaving                               time.Time
	handoffState, handoffRole             int64
	peers                                 map[string]*peer
	windows                               map[string]*window
	pending                               map[string]*pending
	statusSeq                             map[int32]int64
	roleOrder                             int32
	announcedRole                         *p.Role
}

// Состоянием управляет один цикл; число горутин не зависит от числа игроков.
type Node struct {
	localIPs                   map[string]bool
	opts                       Options
	conn                       *net.UDPConn
	readerDone                 chan struct{}
	generation                 int
	multi                      *net.UDPConn
	multiSender                *ipv4.PacketConn
	interfaces                 []net.Interface
	rx                         chan packet
	commands                   chan request
	dns                        chan *net.UDPAddr
	stop, done                 chan struct{}
	once                       sync.Once
	workers                    sync.WaitGroup
	viewMu                     sync.RWMutex
	view                       View
	catalog                    *net.UDPAddr
	games                      map[string]GameEntry
	s                          *session
	seq                        int64
	lastAnnounce, lastDiscover time.Time
	lastError, warning         string
}

func (n *Node) Snapshot() View {
	n.viewMu.RLock()
	defer n.viewMu.RUnlock()
	// Копия срезов защищает чтение из HTTP-обработчиков от гонок.
	data, _ := json.Marshal(n.view)
	var v View
	_ = json.Unmarshal(data, &v)
	return v
}
func (n *Node) Command(ctx context.Context, c Command) error {
	r := request{ctx: ctx, command: c, done: make(chan error, 1)}
	select {
	case n.commands <- r:
	case <-ctx.Done():
		return ctx.Err()
	case <-n.done:
		return net.ErrClosed
	}
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-n.done:
		return net.ErrClosed
	}
}
func (n *Node) Close() { n.once.Do(func() { close(n.stop) }); <-n.done }

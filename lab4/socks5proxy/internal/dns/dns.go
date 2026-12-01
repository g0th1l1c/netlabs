// пакет dns — неблокирующийся резолвер a-записей поверх одного udp-сокета.
// DNS-пакеты формирует и разбирает библиотека dnsmessage.
package dns

import (
	"bufio"
	"container/list"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"golang.org/x/net/dns/dnsmessage"
	"net"
	"os"

	"strings"
	"syscall"
	"time"
)

const (
	queryTimeout   = 5 * time.Second // время ожидания ответа перед повторной попыткой
	sendRetryDelay = 20 * time.Millisecond
	maxAttempts    = 3
	resolveTimeout = maxAttempts*queryTimeout + 3*time.Second
	maxPending     = 4096 // предел одновременных запросов
	maxPacket      = 1500 //размер буфера для приёма DNS-датаграммы
)

// ошибки резолвинга
var (
	ErrTimeout  = errors.New("dns: таймаут")
	ErrNotFound = errors.New("dns: адрес не найден")
	ErrServFail = errors.New("dns: ошибка сервера")
	ErrBadName  = errors.New("dns: некорректное имя")
	ErrFormat   = errors.New("dns: некорректный ответ")
	ErrBusy     = errors.New("dns: слишком много запросов")
)

// Callback вызывается один раз: с адресом или с ошибкой
type Callback func(ip [4]byte, err error)

// Query — ожидающий ответа запрос
type Query struct {
	name        string
	id          uint16
	deadline    time.Time //время следующей проверки
	expiresAt   time.Time // общий срок резолвинга, включая ожидание отправки
	cb          Callback
	timer       *list.Element
	waitingSend bool
	packet      []byte //сохраняем готовый dns пакет чтобы повторить отправку если надо
	attempts    int
}

// Resolver держит udp-сокет и очередь запросов
type Resolver struct {
	fd        int
	server    syscall.SockaddrInet4 //адрес dns сервака
	pending   map[uint16]*Query     //словарь запросов
	queue     list.List             //очередь запросов, в порядке дедлайнов
	sendQueue list.List             // очередь временно не отправленных пакетов
	sendto    func(int, []byte, int, syscall.Sockaddr) error
	buf       []byte
}

// New создаёт неблокирующийся UDP-сокет для указанного адреса и порта DNS
func New(server syscall.SockaddrInet4) (*Resolver, error) {
	if server.Port < 1 || server.Port > 65535 {
		return nil, errors.New("dns: некорректный порт")
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	//семейство адресов(4 или 6),данные пакетами,неблкирующий режим,выбрать стандартный протокол на основе типа сокета(udp)
	if err != nil {
		return nil, err
	}
	return &Resolver{
		fd:      fd,
		server:  server,
		sendto:  syscall.Sendto,
		pending: make(map[uint16]*Query),
		buf:     make([]byte, maxPacket),
	}, nil
}

// SystemServer читает первый ipv4 nameserver из /etc/resolv.conf
func SystemServer() ([4]byte, error) {
	f, err := os.Open("/etc/resolv.conf")
	if err != nil {
		return [4]byte{}, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "nameserver" {
			if ip := net.ParseIP(fields[1]).To4(); ip != nil {
				return [4]byte(ip), nil
			}
		}
	}
	return [4]byte{}, errors.New("в /etc/resolv.conf нет ipv4 nameserver")
}

// Fd возвращает дескриптор сокета для регистрации в селекторе.
func (r *Resolver) Fd() int { return r.fd }

// Query отправляет запрос a-записи. ответ придёт в cb из HandleReadable или Expire.
func (r *Resolver) Query(name string, cb Callback) (*Query, error) {
	if len(r.pending) >= maxPending {
		return nil, ErrBusy
	}
	var id uint16 //генерим уникальный id
	for {
		var b [2]byte
		if _, err := rand.Read(b[:]); err != nil { //Заполняем массив случайными байтами
			return nil, err
		}
		id = binary.BigEndian.Uint16(b[:])
		if _, used := r.pending[id]; !used {
			break
		}
	}
	msg, err := buildQuery(id, name)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	q := &Query{name: strings.TrimSuffix(name, ".") + ".", id: id, packet: msg, cb: cb, expiresAt: now.Add(resolveTimeout)}
	if err := r.attempt(q, now); err != nil {
		return nil, err
	}
	r.pending[id] = q
	r.schedule(q)
	return q, nil
}

// attempt отправляет одну датаграмму; ожидание ответа выполняет селектор.
func (r *Resolver) attempt(q *Query, now time.Time) error {
	switch err := r.sendto(r.fd, q.packet, 0, &r.server); err {
	case nil:
		q.attempts++
		q.waitingSend = false
		q.deadline = now.Add(queryTimeout)
	case syscall.EAGAIN, syscall.EINTR, syscall.ENOBUFS:
		// Ждём через epoll, даже если UDP-сокет уже считается готовым к записи.
		q.waitingSend = true
		q.deadline = now.Add(sendRetryDelay)
	default:
		return err
	}
	if q.deadline.After(q.expiresAt) {
		q.deadline = q.expiresAt
	}
	return nil
}

func (r *Resolver) timerQueue(q *Query) *list.List {
	if q.waitingSend {
		return &r.sendQueue
	}
	return &r.queue
}

func (r *Resolver) schedule(q *Query) {
	queue := r.timerQueue(q)
	// Ограничение общим сроком может поставить дедлайн раньше хвоста очереди.
	prev := queue.Back()
	for prev != nil && q.deadline.Before(prev.Value.(*Query).deadline) {
		prev = prev.Prev()
	}
	if prev == nil {
		q.timer = queue.PushFront(q)
	} else {
		q.timer = queue.InsertAfter(q, prev)
	}
}

// Cancel отменяет запрос, колбэк не будет вызван
func (r *Resolver) Cancel(q *Query) {
	if q == nil || q.timer == nil || r.pending[q.id] != q {
		return
	}
	r.timerQueue(q).Remove(q.timer)
	delete(r.pending, q.id)
	q.timer = nil
	q.cb = nil
	q.packet = nil
}

// HandleReadable читает одну датаграмму и завершает соответствующий запрос.
func (r *Resolver) HandleReadable() {
	n, from, err := syscall.Recvfrom(r.fd, r.buf, 0)
	if err != nil {
		return // eagain и прочее: ждём следующего события
	}
	sa, ok := from.(*syscall.SockaddrInet4)
	if !ok || sa.Addr != r.server.Addr || sa.Port != r.server.Port {
		return // ответ не от нашего резолвера
	}
	m, err := unpackResponse(r.buf[:n])
	if err != nil {
		return
	}
	q := r.pending[m.ID]
	if q == nil || q.attempts == 0 || !m.Response || len(m.Questions) != 1 {
		return
	}
	question := m.Questions[0]
	if !strings.EqualFold(question.Name.String(), q.name) ||
		question.Type != dnsmessage.TypeA || question.Class != dnsmessage.ClassINET {
		return //наш ли это вопрос
	}
	ip, err := responseIP(&m)
	r.complete(q, ip, err) //вызов callback
}

// Expire повторяет запрос по таймеру; после третьей попытки сообщает тайм-аут.
func (r *Resolver) Expire(now time.Time) {
	for q := r.nextTimer(); q != nil; q = r.nextTimer() {
		if now.Before(q.deadline) {
			return
		}
		if q.attempts >= maxAttempts || !now.Before(q.expiresAt) {
			r.complete(q, [4]byte{}, ErrTimeout)
		} else {
			queue := r.timerQueue(q)
			if err := r.attempt(q, now); err != nil {
				r.complete(q, [4]byte{}, err)
				continue
			}
			queue.Remove(q.timer)
			r.schedule(q)
		}
	}
}

// NextDeadline возвращает ближайший дедлайн, если есть ожидающие запросы.
func (r *Resolver) NextDeadline() (time.Time, bool) {
	if q := r.nextTimer(); q != nil {
		return q.deadline, true
	}
	return time.Time{}, false
}

func (r *Resolver) nextTimer() *Query {
	var next *Query
	if front := r.queue.Front(); front != nil {
		next = front.Value.(*Query)
	}
	if front := r.sendQueue.Front(); front != nil {
		q := front.Value.(*Query)
		if next == nil || q.deadline.Before(next.deadline) {
			next = q
		}
	}
	return next
}

func (r *Resolver) complete(q *Query, ip [4]byte, err error) {
	cb := q.cb
	r.Cancel(q)
	cb(ip, err)
}

// buildQuery формирует A-запрос с помощью библиотеки
func buildQuery(id uint16, name string) ([]byte, error) {
	name = strings.TrimSuffix(name, ".")
	if name == "" || len(name) > 253 {
		return nil, ErrBadName
	}
	n, err := dnsmessage.NewName(name + ".")
	if err != nil {
		return nil, ErrBadName
	}
	m := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: n, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
	}
	packet, err := m.Pack()
	if err != nil {
		return nil, ErrBadName
	}
	return packet, nil
}

// извлечение адреса
func parseResponse(packet []byte) (uint16, [4]byte, error) {
	m, err := unpackResponse(packet)
	if err != nil {
		return 0, [4]byte{}, ErrFormat
	}
	ip, err := responseIP(&m)
	return m.ID, ip, err
}

func unpackResponse(packet []byte) (dnsmessage.Message, error) {
	var m dnsmessage.Message
	if err := m.Unpack(packet); err == nil {
		return m, nil
	}
	// В TC-ответе хвост может быть обрезан после полных записей.
	var p dnsmessage.Parser
	header, err := p.Start(packet)
	if err != nil || !header.Response || !header.Truncated {
		return dnsmessage.Message{}, ErrFormat
	}
	questions, err := p.AllQuestions()
	if err != nil {
		return dnsmessage.Message{}, ErrFormat
	}
	m = dnsmessage.Message{Header: header, Questions: questions}
	for {
		answer, err := p.Answer()
		if err != nil {
			return m, nil
		}
		m.Answers = append(m.Answers, answer)
	}
}

func responseIP(m *dnsmessage.Message) ([4]byte, error) {
	if !m.Response {
		return [4]byte{}, ErrFormat
	}
	switch m.RCode {
	case dnsmessage.RCodeSuccess:
	case dnsmessage.RCodeNameError:
		return [4]byte{}, ErrNotFound
	default:
		return [4]byte{}, ErrServFail
	}
	if len(m.Questions) != 1 {
		return [4]byte{}, ErrFormat
	}
	name := strings.ToLower(m.Questions[0].Name.String())
	addresses := make(map[string][4]byte)
	aliases := make(map[string]string)
	for _, answer := range m.Answers {
		if answer.Header.Class != dnsmessage.ClassINET {
			continue
		}
		owner := strings.ToLower(answer.Header.Name.String())
		switch body := answer.Body.(type) {
		case *dnsmessage.AResource:
			if answer.Header.Length != 4 {
				continue
			}
			if _, exists := addresses[owner]; !exists {
				addresses[owner] = body.A
			}
		case *dnsmessage.CNAMEResource:
			target := strings.ToLower(body.CNAME.String())
			if previous, ok := aliases[owner]; ok && previous != target {
				return [4]byte{}, ErrFormat
			}
			aliases[owner] = target
		}
	}
	// Длина цепочки ограничена числом CNAME в ответе, в том числе при цикле.
	for i := 0; i <= len(aliases); i++ {
		next, ok := aliases[name]
		if !ok {
			if ip, found := addresses[name]; found {
				return ip, nil
			}
			if m.Truncated {
				return [4]byte{}, ErrFormat
			}
			return [4]byte{}, ErrNotFound
		}
		name = next
	}
	return [4]byte{}, ErrFormat
}

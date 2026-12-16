package protocol

// Кодирование protobuf без дополнительного обрамления UDP-пакетов.
import (
	"errors"
	"fmt"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

type field struct {
	n protowire.Number
	t protowire.Type
	v uint64
	b []byte
}
type fields []field

func parse(b []byte) (fields, error) {
	var out fields
	for len(b) > 0 {
		n, t, k := protowire.ConsumeTag(b)
		if k < 0 || n < 1 {
			return nil, errors.New("invalid protobuf tag")
		}
		b = b[k:]
		f := field{n: n, t: t}
		switch t {
		case protowire.VarintType:
			f.v, k = protowire.ConsumeVarint(b)
		case protowire.BytesType:
			f.b, k = protowire.ConsumeBytes(b)
		default:
			k = protowire.ConsumeFieldValue(n, t, b)
		}
		if k < 0 {
			return nil, errors.New("truncated protobuf field")
		}
		b = b[k:]
		out = append(out, f)
	}
	return out, nil
}
func (fs fields) number(n protowire.Number, required bool, def uint64) (uint64, error) {
	v, found := def, false
	for _, f := range fs {
		if f.n == n {
			if f.t != protowire.VarintType {
				return 0, fmt.Errorf("field %d: expected varint", n)
			}
			v = f.v
			found = true
		}
	}
	if required && !found {
		return 0, fmt.Errorf("missing required field %d", n)
	}
	return v, nil
}
func (fs fields) bytes(n protowire.Number, required bool, merge bool) ([]byte, error) {
	var b []byte
	found := false
	for _, f := range fs {
		if f.n == n {
			if f.t != protowire.BytesType {
				return nil, fmt.Errorf("field %d: expected bytes", n)
			}
			found = true
			if merge {
				b = append(b, f.b...)
			} else {
				b = f.b
			}
		}
	}
	if required && !found {
		return nil, fmt.Errorf("missing required field %d", n)
	}
	return b, nil
}
func (fs fields) str(n protowire.Number, required bool) (string, error) {
	b, e := fs.bytes(n, required, false)
	if e == nil && !utf8.Valid(b) {
		e = errors.New("invalid UTF-8")
	}
	return string(b), e
}
func (fs fields) each(n protowire.Number, fn func([]byte) error) error {
	for _, f := range fs {
		if f.n == n {
			if f.t != protowire.BytesType {
				return fmt.Errorf("field %d: expected message", n)
			}
			if e := fn(f.b); e != nil {
				return e
			}
		}
	}
	return nil
}

// записать число
func putN(b []byte, n protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(b, n, protowire.VarintType), v)
}

// записать последовательность байтов
func putB(b []byte, n protowire.Number, v []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(b, n, protowire.BytesType), v)
}

// записать строку
func putS(b []byte, n protowire.Number, v string) []byte { return putB(b, n, []byte(v)) }

func Marshal(m Message) ([]byte, error) {
	if e := validateMessage(m); e != nil {
		return nil, e
	}
	b := putN(nil, 1, uint64(m.Seq))
	var p []byte
	switch m.Kind {
	case Detonate:
		p = putN(p, 1, uint64(m.TargetID))
		p = putS(p, 2, m.CheatCode)
	case Ping, Ack, Discover, Leave:
	case Steer:
		p = putN(p, 1, uint64(m.Direction))
	case StateMsg:
		p = putB(p, 1, encodeState(*m.State))
	case AnnouncementMsg:
		for _, g := range m.Games {
			p = putB(p, 1, encodeAnnouncement(g))
		}
	case JoinMsg:
		j := m.Join
		if j.PlayerType != Human {
			p = putN(p, 1, uint64(j.PlayerType))
		}
		p = putS(p, 3, j.PlayerName)
		p = putS(p, 4, j.GameName)
		p = putN(p, 6, uint64(j.RequestedStatus))
	case ErrorMsg:
		p = putS(p, 1, m.Error.Message)
		p = putN(p, 2, uint64(m.Error.RequestSeq))
	case RoleChangeMsg:
		r := m.RoleChange
		if r.SenderRole != nil {
			p = putN(p, 1, uint64(*r.SenderRole))
		}
		if r.ReceiverRole != nil {
			p = putN(p, 2, uint64(*r.ReceiverRole))
		}
		p = putN(p, 3, uint64(r.StateOrder))
	case StatusChange:
		p = putN(p, 1, uint64(m.Status))
	}
	b = putB(b, protowire.Number(m.Kind), p)
	if m.SenderID != nil {
		b = putN(b, 10, uint64(*m.SenderID))
	}
	if m.ReceiverID != nil {
		b = putN(b, 11, uint64(*m.ReceiverID))
	}
	b = putN(b, 13, uint64(m.Version))
	if m.GameName != "" {
		b = putS(b, 17, m.GameName)
	}
	if len(b) > MaxDatagram {
		return nil, fmt.Errorf("protobuf packet is %d bytes (maximum %d)", len(b), MaxDatagram)
	}
	return b, nil
}

// Unmarshal проверяет обязательные поля и отбрасывает неизвестные.
func Unmarshal(b []byte) (Message, error) {
	var m Message
	if len(b) > MaxDatagram || len(b) == 0 {
		return m, errors.New("invalid datagram size")
	}
	fs, e := parse(b)
	if e != nil {
		return m, e
	}
	v, e := fs.number(1, true, 0)
	if e != nil {
		return m, e
	}
	m.Seq = int64(v)
	v, e = fs.number(13, true, 0)
	if e != nil {
		return m, e
	}
	if v != 2 {
		return m, errors.New("unsupported protocol version")
	}
	m.Version = uint32(v)
	m.GameName, e = fs.str(17, false)
	if e != nil {
		return m, e
	}
	for _, n := range []protowire.Number{10, 11} {
		for _, f := range fs {
			if f.n == n {
				v, e = fs.number(n, false, 0)
				if e != nil {
					return m, e
				}
				id := int32(v)
				if n == 10 {
					m.SenderID = &id
				} else {
					m.ReceiverID = &id
				}
				break
			}
		}
	}
	var payload []byte
	for _, f := range fs {
		switch Kind(f.n) {
		case Ping, Steer, Ack, StateMsg, AnnouncementMsg, JoinMsg, ErrorMsg, RoleChangeMsg, Discover, StatusChange, Leave, Detonate:
			if f.t != protowire.BytesType {
				return m, errors.New("invalid message payload type")
			}
			if m.Kind != Kind(f.n) {
				payload = nil
			}
			m.Kind = Kind(f.n)
			payload = append(payload, f.b...)
		}
	}
	p, e := parse(payload)
	if e != nil {
		return m, e
	}
	switch m.Kind {
	case Detonate:
		v, e = p.number(1, true, 0)
		if e == nil && (v == 0 || v >= 2147483647) {
			e = errors.New("неверная цель подрыва")
		}
		m.TargetID = int32(v)
		if e == nil {
			m.CheatCode, e = p.str(2, true)
		}
	case Ping, Ack, Discover, Leave:
	case Steer:
		v, e = p.number(1, true, 0)
		m.Direction = Direction(v)
	case StateMsg:
		var raw []byte
		raw, e = p.bytes(1, true, true)
		if e == nil {
			var s State
			s, e = decodeState(raw)
			m.State = &s
		}
	case AnnouncementMsg:
		e = p.each(1, func(raw []byte) error {
			g, err := decodeAnnouncement(raw)
			if err == nil {
				m.Games = append(m.Games, g)
			}
			return err
		})
	case JoinMsg:
		m.Join, e = decodeJoin(p)
	case ErrorMsg:
		m.Error = &Error{}
		m.Error.Message, e = p.str(1, true)
		if e == nil {
			v, e = p.number(2, true, 0)
			m.Error.RequestSeq = int64(v)
		}
	case RoleChangeMsg:
		m.RoleChange = &RoleChange{}
		v, e = p.number(3, true, 0)
		m.RoleChange.StateOrder = int32(v)
		if e == nil {
			for _, f := range p {
				if f.n == 1 || f.n == 2 {
					if f.t != protowire.VarintType {
						e = errors.New("invalid role wire type")
						break
					}
					r := Role(f.v)
					if f.n == 1 {
						m.RoleChange.SenderRole = &r
					} else {
						m.RoleChange.ReceiverRole = &r
					}
				}
			}
		}
	case StatusChange:
		v, e = p.number(1, true, 0)
		m.Status = Status(v)
	default:
		e = errors.New("missing message type")
	}
	if e != nil {
		return Message{}, e
	}
	if e = validateMessage(m); e != nil {
		return Message{}, e
	}
	return m, nil
}

func encodeCoord(c Coord) []byte {
	var b []byte
	if c.X != 0 {
		b = putN(b, 1, protowire.EncodeZigZag(int64(c.X)))
	}
	if c.Y != 0 {
		b = putN(b, 2, protowire.EncodeZigZag(int64(c.Y)))
	}
	return b
}
func decodeCoord(b []byte) (Coord, error) {
	var c Coord
	fs, e := parse(b)
	if e != nil {
		return c, e
	}
	x, e := fs.number(1, false, 0)
	if e != nil {
		return c, e
	}
	y, e := fs.number(2, false, 0)
	if e != nil {
		return c, e
	}
	if x > 0xffffffff || y > 0xffffffff {
		return c, errors.New("coordinate overflow")
	}
	c.X = int32(protowire.DecodeZigZag(x))
	c.Y = int32(protowire.DecodeZigZag(y))
	return c, nil
}
func encodeConfig(c Config) []byte {
	b := putN(nil, 1, uint64(c.Width))
	b = putN(b, 2, uint64(c.Height))
	b = putN(b, 3, uint64(c.FoodStatic))
	return putN(b, 5, uint64(c.StateDelayMS))
}
func decodeConfig(b []byte) (Config, error) {
	c := DefaultConfig()
	fs, e := parse(b)
	if e != nil {
		return c, e
	}
	for _, f := range []struct {
		n protowire.Number
		p *int32
	}{{1, &c.Width}, {2, &c.Height}, {3, &c.FoodStatic}, {5, &c.StateDelayMS}} {
		v, err := fs.number(f.n, false, uint64(*f.p))
		if err != nil {
			return c, err
		}
		*f.p = int32(v)
	}
	return c, ValidateConfig(c)
}
func encodePlayer(p Player) []byte {
	b := putS(nil, 1, p.Name)
	b = putN(b, 2, uint64(p.ID))
	if p.IP != "" {
		b = putS(b, 3, p.IP)
	}
	if p.Port != 0 {
		b = putN(b, 4, uint64(p.Port))
	}
	b = putN(b, 5, uint64(p.Role))
	if p.Type != Human {
		b = putN(b, 6, uint64(p.Type))
	}
	b = putN(b, 7, uint64(p.Score))
	return putN(b, 8, uint64(p.Status))
}
func decodePlayer(b []byte) (Player, error) {
	var p Player
	fs, e := parse(b)
	if e != nil {
		return p, e
	}
	p.Name, e = fs.str(1, true)
	if e != nil {
		return p, e
	}
	p.IP, e = fs.str(3, false)
	if e != nil {
		return p, e
	}
	for _, f := range []struct {
		n        protowire.Number
		required bool
	}{{2, true}, {4, false}, {5, true}, {6, false}, {7, true}, {8, true}} {
		v, err := fs.number(f.n, f.required, 0)
		if err != nil {
			return p, err
		}
		switch f.n {
		case 2:
			p.ID = int32(v)
		case 4:
			p.Port = int32(v)
		case 5:
			p.Role = Role(v)
		case 6:
			p.Type = PlayerType(v)
		case 7:
			p.Score = int32(v)
		case 8:
			p.Status = Status(v)
		}
	}
	return p, nil
}
func encodePlayers(ps []Player) []byte {
	var b []byte
	for _, p := range ps {
		b = putB(b, 1, encodePlayer(p))
	}
	return b
}
func decodePlayers(b []byte) ([]Player, error) {
	fs, e := parse(b)
	if e != nil {
		return nil, e
	}
	var ps []Player
	e = fs.each(1, func(raw []byte) error {
		p, err := decodePlayer(raw)
		if err == nil {
			ps = append(ps, p)
		}
		return err
	})
	return ps, e
}
func encodeSnake(s Snake) []byte {
	b := putN(nil, 1, uint64(s.PlayerID))
	for _, p := range s.Points {
		b = putB(b, 2, encodeCoord(p))
	}
	return putN(b, 4, uint64(s.HeadDirection))
}
func decodeSnake(b []byte) (Snake, error) {
	var s Snake
	fs, e := parse(b)
	if e != nil {
		return s, e
	}
	v, e := fs.number(1, true, 0)
	if e != nil {
		return s, e
	}
	s.PlayerID = int32(v)
	v, e = fs.number(4, true, 0)
	if e != nil {
		return s, e
	}
	s.HeadDirection = Direction(v)
	e = fs.each(2, func(raw []byte) error {
		p, err := decodeCoord(raw)
		if err == nil {
			s.Points = append(s.Points, p)
		}
		return err
	})
	return s, e
}
func encodeState(s State) []byte {
	b := putN(nil, 1, uint64(s.StateOrder))
	for _, v := range s.Snakes {
		b = putB(b, 2, encodeSnake(v))
	}
	for _, v := range s.Foods {
		b = putB(b, 3, encodeCoord(v))
	}
	b = putB(b, 4, encodePlayers(s.Players))
	return putN(b, 5, uint64(s.NextPlayerID))
}
func decodeState(b []byte) (State, error) {
	var s State
	fs, e := parse(b)
	if e != nil {
		return s, e
	}
	v, e := fs.number(1, true, 0)
	if e != nil {
		return s, e
	}
	s.StateOrder = int32(v)
	v, e = fs.number(5, true, 0)
	if e != nil {
		return s, e
	}
	s.NextPlayerID = int32(v)
	raw, e := fs.bytes(4, true, true)
	if e != nil {
		return s, e
	}
	s.Players, e = decodePlayers(raw)
	if e != nil {
		return s, e
	}
	e = fs.each(2, func(raw []byte) error {
		v, err := decodeSnake(raw)
		if err == nil {
			s.Snakes = append(s.Snakes, v)
		}
		return err
	})
	if e != nil {
		return s, e
	}
	e = fs.each(3, func(raw []byte) error {
		v, err := decodeCoord(raw)
		if err == nil {
			s.Foods = append(s.Foods, v)
		}
		return err
	})
	return s, e
}
func encodeAnnouncement(a Announcement) []byte {
	b := putB(nil, 1, encodePlayers(a.Players))
	b = putB(b, 2, encodeConfig(a.Config))
	if !a.CanJoin {
		b = putN(b, 3, 0)
	}
	b = putS(b, 4, a.GameName)
	if a.AdvertiserID != 0 {
		b = putN(b, 6, a.AdvertiserID)
	}
	return b
}
func decodeAnnouncement(b []byte) (Announcement, error) {
	a := Announcement{CanJoin: true}
	fs, e := parse(b)
	if e != nil {
		return a, e
	}
	raw, e := fs.bytes(1, true, true)
	if e != nil {
		return a, e
	}
	a.Players, e = decodePlayers(raw)
	if e != nil {
		return a, e
	}
	raw, e = fs.bytes(2, true, true)
	if e != nil {
		return a, e
	}
	a.Config, e = decodeConfig(raw)
	if e != nil {
		return a, e
	}
	v, e := fs.number(3, false, 1)
	if e != nil {
		return a, e
	}
	a.CanJoin = v != 0
	a.GameName, e = fs.str(4, true)
	if e == nil {
		a.AdvertiserID, e = fs.number(6, false, 0)
	}
	return a, e
}
func decodeJoin(fs fields) (*Join, error) {
	j := &Join{}
	v, e := fs.number(1, false, 0)
	if e != nil {
		return nil, e
	}
	j.PlayerType = PlayerType(v)
	j.PlayerName, e = fs.str(3, true)
	if e != nil {
		return nil, e
	}
	j.GameName, e = fs.str(4, true)
	if e != nil {
		return nil, e
	}
	v, e = fs.number(6, true, 0)
	j.RequestedStatus = Status(v)
	return j, e
}

package protocol

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"unicode/utf8"
)

func ValidateName(name string, maxBytes int) error {
	if len(name) == 0 || len(name) > maxBytes || !utf8.ValidString(name) {
		return fmt.Errorf("имя должно содержать от 1 до %d байт UTF-8", maxBytes)
	}
	return nil
}
func ValidateConfig(c Config) error {
	if c.Width < 10 || c.Width > 100 || c.Height < 10 || c.Height > 100 {
		return errors.New("размер поля должен быть от 10 до 100")
	}
	if c.FoodStatic < 0 || c.FoodStatic > 10 {
		return errors.New("запас еды должен быть от 0 до 10")
	}
	if c.StateDelayMS < 100 || c.StateDelayMS > 3000 {
		return errors.New("интервал хода должен быть от 100 до 3000 мс")
	}
	return nil
}
func validRole(r Role) bool           { return r >= Normal && r <= Deputy }
func validStatus(s Status) bool       { return s == Playing || s == Viewing }
func validType(t PlayerType) bool     { return t == Human || t == Robot }
func validDirection(d Direction) bool { return d >= Up && d <= Right }
func validatePlayers(ps []Player) error {
	if len(ps) == 0 || len(ps) > 6 {
		return errors.New("игра должна содержать от 1 до 6 участников")
	}
	ids := map[int32]bool{}
	endpoints := map[string]bool{}
	masters, deputies, playing, omitted := 0, 0, 0, 0
	for _, p := range ps {
		if e := ValidateName(p.Name, 24); e != nil {
			return e
		}
		if p.ID <= 0 || p.ID == math.MaxInt32 || ids[p.ID] {
			return errors.New("неверный или повторяющийся ID игрока")
		}
		ids[p.ID] = true
		if !validRole(p.Role) || !validStatus(p.Status) || !validType(p.Type) || p.Score < 0 {
			return errors.New("неверные свойства игрока")
		}
		if p.Role == Master {
			masters++
		}
		if p.Role == Deputy {
			deputies++
		}
		if p.Status == Playing {
			playing++
		}
		if p.IP == "" && p.Port == 0 {
			omitted++
			continue
		}
		ip, e := netip.ParseAddr(p.IP)
		if e != nil || !ip.Is4() || ip.String() != p.IP || len(p.IP) > 15 || p.Port < 1 || p.Port > 65535 {
			return errors.New("неверный IPv4 endpoint игрока")
		}
		key := fmt.Sprintf("%s:%d", p.IP, p.Port)
		if endpoints[key] {
			return errors.New("повторяющийся endpoint игрока")
		}
		endpoints[key] = true
	}
	if masters != 1 || deputies > 1 || (len(ps) > 1 && deputies != 1) || playing > 4 || omitted > 1 {
		return errors.New("неверные роли или число играющих участников")
	}
	return nil
}
func ValidateAnnouncement(a Announcement) error {
	if e := ValidateName(a.GameName, 32); e != nil {
		return e
	}
	if e := ValidateConfig(a.Config); e != nil {
		return e
	}
	return validatePlayers(a.Players)
}
func validateStateBasic(s State) error {
	if e := validatePlayers(s.Players); e != nil {
		return e
	}
	if s.StateOrder < 0 || s.NextPlayerID <= 0 || len(s.Snakes) > 4 || len(s.Foods) > 14 {
		return errors.New("неверные пределы состояния")
	}
	players := map[int32]Status{}
	owners := map[int32]bool{}
	for _, p := range s.Players {
		if p.ID >= s.NextPlayerID {
			return errors.New("next_player_id должен превышать выданные ID")
		}
		players[p.ID] = p.Status
	}
	for _, s := range s.Snakes {
		status, ok := players[s.PlayerID]
		if !ok || status != Playing || owners[s.PlayerID] {
			return errors.New("неверный владелец змейки")
		}
		owners[s.PlayerID] = true
		if !validDirection(s.HeadDirection) || len(s.Points) < 2 || len(s.Points) > 32 {
			return errors.New("неверное направление или точки змейки")
		}
		length := int64(1)
		for _, p := range s.Points[1:] {
			if (p.X == 0) == (p.Y == 0) {
				return errors.New("смещение должно быть ненулевым и осевым")
			}
			length += abs64(int64(p.X)) + abs64(int64(p.Y))
			if length > 32 {
				return errors.New("длина змейки превышает 32 клетки")
			}
		}
	}
	for id, status := range players {
		if status == Playing && !owners[id] {
			return errors.New("у играющего участника отсутствует змейка")
		}
	}
	return nil
}
func ValidateState(s State, c Config) error {
	if e := ValidateConfig(c); e != nil {
		return e
	}
	if e := validateStateBasic(s); e != nil {
		return e
	}
	if len(s.Foods) > int(c.FoodStatic)+4 {
		return errors.New("слишком много еды")
	}
	occupied := map[Coord]bool{}
	for _, snake := range s.Snakes {
		cells, e := ExpandSnake(snake, c)
		if e != nil {
			return e
		}
		for _, cell := range cells {
			if occupied[cell] {
				return errors.New("змейки пересекаются в принятом состоянии")
			}
			occupied[cell] = true
		}
		step := directionStep(snake.HeadDirection)
		neck := cells[1]
		if wrap(cells[0].X+step.X, c.Width) == neck.X && wrap(cells[0].Y+step.Y, c.Height) == neck.Y {
			return errors.New("голова направлена в шею")
		}
	}
	for _, food := range s.Foods {
		if food.X < 0 || food.X >= c.Width || food.Y < 0 || food.Y >= c.Height || occupied[food] {
			return errors.New("неверная клетка еды")
		}
		occupied[food] = true
	}
	return nil
}
func validateMessage(m Message) error {
	if m.Version != 2 || m.Seq < 0 {
		return errors.New("неверная версия или номер сообщения")
	}
	if m.SenderID != nil && (*m.SenderID <= 0 || *m.SenderID == math.MaxInt32) {
		return errors.New("неверный sender_id")
	}
	if m.ReceiverID != nil && (*m.ReceiverID <= 0 || *m.ReceiverID == math.MaxInt32) {
		return errors.New("неверный receiver_id")
	}
	if m.Kind != Discover && m.Kind != AnnouncementMsg {
		if e := ValidateName(m.GameName, 32); e != nil {
			return e
		}
	} else if m.GameName != "" {
		if e := ValidateName(m.GameName, 32); e != nil {
			return e
		}
	}
	switch m.Kind {
	case Ping, Ack, Discover, Leave:
	case Steer:
		if !validDirection(m.Direction) {
			return errors.New("неверное направление")
		}
	case StateMsg:
		if m.State == nil {
			return errors.New("отсутствует состояние")
		}
		return validateStateBasic(*m.State)
	case AnnouncementMsg:
		for _, g := range m.Games {
			if e := ValidateAnnouncement(g); e != nil {
				return e
			}
		}
	case JoinMsg:
		j := m.Join
		if j == nil {
			return errors.New("отсутствует Join")
		}
		if e := ValidateName(j.PlayerName, 24); e != nil {
			return e
		}
		if j.GameName != m.GameName || !validStatus(j.RequestedStatus) || !validType(j.PlayerType) {
			return errors.New("неверный Join")
		}
	case ErrorMsg:
		if m.Error == nil || !utf8.ValidString(m.Error.Message) || len(m.Error.Message) > 128 || m.Error.RequestSeq < 0 {
			return errors.New("неверное сообщение ошибки")
		}
	case RoleChangeMsg:
		r := m.RoleChange
		if r == nil || r.StateOrder < 0 || (r.SenderRole == nil && r.ReceiverRole == nil) {
			return errors.New("неверное уведомление о роли")
		}
		if r.SenderRole != nil && !validRole(*r.SenderRole) {
			return errors.New("неверная роль отправителя")
		}
		if r.ReceiverRole != nil && !validRole(*r.ReceiverRole) {
			return errors.New("неверная роль адресата")
		}
	case StatusChange:
		if !validStatus(m.Status) {
			return errors.New("неверный статус")
		}
	default:
		return errors.New("неизвестный тип сообщения")
	}
	return nil
}
func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
func wrap(v, n int32) int32 {
	v %= n
	if v < 0 {
		v += n
	}
	return v
}
func directionStep(d Direction) Coord {
	switch d {
	case Up:
		return Coord{Y: -1}
	case Down:
		return Coord{Y: 1}
	case Left:
		return Coord{X: -1}
	case Right:
		return Coord{X: 1}
	}
	return Coord{}
}

// ExpandSnake follows actual signed segment lengths, including repeated wraps.
// Joint cells are emitted only once. Its bounded loop cannot be abused by a
// malicious offset as length is checked before allocating or iterating.
func ExpandSnake(s Snake, c Config) ([]Coord, error) {
	if e := ValidateConfig(c); e != nil {
		return nil, e
	}
	if len(s.Points) < 2 || len(s.Points) > 32 || !validDirection(s.HeadDirection) {
		return nil, errors.New("неверная змейка")
	}
	head := s.Points[0]
	if head.X < 0 || head.X >= c.Width || head.Y < 0 || head.Y >= c.Height {
		return nil, errors.New("голова вне поля")
	}
	cells := make([]Coord, 1, 32)
	cells[0] = head
	last := head
	for _, delta := range s.Points[1:] {
		if (delta.X == 0) == (delta.Y == 0) {
			return nil, errors.New("неверное осевое смещение")
		}
		n := abs64(int64(delta.X)) + abs64(int64(delta.Y))
		if n > int64(32-len(cells)) {
			return nil, errors.New("длина змейки превышает 32")
		}
		step := Coord{}
		if delta.X > 0 {
			step.X = 1
		}
		if delta.X < 0 {
			step.X = -1
		}
		if delta.Y > 0 {
			step.Y = 1
		}
		if delta.Y < 0 {
			step.Y = -1
		}
		for i := int64(0); i < n; i++ {
			last = Coord{wrap(last.X+step.X, c.Width), wrap(last.Y+step.Y, c.Height)}
			cells = append(cells, last)
		}
	}
	return cells, nil
}

// CompressSnake stores the head and maximal straight segments of a cell path.
// Cells are ordered head to tail and must already be adjacent on the torus.
func CompressSnake(id int32, cells []Coord, dir Direction, cfg Config) Snake {
	s := Snake{PlayerID: id, HeadDirection: dir}
	if len(cells) == 0 {
		return s
	}
	s.Points = append(s.Points, cells[0])
	var prev, segment Coord
	for i := 1; i < len(cells); i++ {
		step := Coord{cells[i].X - cells[i-1].X, cells[i].Y - cells[i-1].Y}
		if step.X == cfg.Width-1 {
			step.X = -1
		}
		if step.X == 1-cfg.Width {
			step.X = 1
		}
		if step.Y == cfg.Height-1 {
			step.Y = -1
		}
		if step.Y == 1-cfg.Height {
			step.Y = 1
		}
		if i > 1 && step != prev {
			s.Points = append(s.Points, segment)
			segment = Coord{}
		}
		segment.X += step.X
		segment.Y += step.Y
		prev = step
	}
	if len(cells) > 1 {
		s.Points = append(s.Points, segment)
	}
	return s
}

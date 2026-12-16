package game

import (
	"errors"
	"math"
	"math/rand"
	"snakes/internal/protocol"
)

const (
	MaxPlayers = 6
	MaxSnakes  = 4
	MaxLength  = 32 //Максимальная длина змейки
)

type command struct {
	direction protocol.Direction
	seq       int64 //номер сообщения, в котором пришла команда
}

type Engine struct {
	Config    protocol.Config
	State     protocol.State
	rng       *rand.Rand //генератор случайных чисел
	pending   map[int32]command //Команды поворота на следующий ход для каждого игрока
	lastSteer map[int32]int64 //Номера последних принятых команд поворота
	//lastSteer отвечает за то чтобы старая команда, пришедшая с задержкой, не перезаписала новую
}

func New(cfg protocol.Config, seed int64) (*Engine, error) {
	if err := protocol.ValidateConfig(cfg); err != nil {
		return nil, err
	}
	e := &Engine{Config: cfg, State: protocol.State{NextPlayerID: 1}, rng: rand.New(rand.NewSource(seed)), pending: make(map[int32]command), lastSteer: make(map[int32]int64)}
	e.refill() //Заполняем поле начальной едой
	return e, nil
}

//восстановление движка на случай отключения master
func Restore(cfg protocol.Config, state protocol.State, seed int64) (*Engine, error) {
	if err := protocol.ValidateState(state, cfg); err != nil {
		return nil, err
	}
	e, err := New(cfg, seed)
	if err != nil {
		return nil, err
	}
	e.State = clone(state)
	return e, nil
}

// Bump увеличивает номер состояния, не сдвигая следующий ход
func (e *Engine) Bump() error {
	if e.State.StateOrder >= math.MaxInt32 {
		return errors.New("исчерпан счётчик состояний игры")
	}
	e.State.StateOrder++
	return nil
}

func (e *Engine) AddPlayer(name string, typ protocol.PlayerType, status protocol.Status, role protocol.Role, ip string, port int32) (int32, error) {
	if err := protocol.ValidateName(name, 24); err != nil {
		return 0, err
	}
	if typ != protocol.Human && typ != protocol.Robot {
		return 0, errors.New("неверный тип игрока")
	}
	if status != protocol.Playing && status != protocol.Viewing {
		return 0, errors.New("неверный статус игрока")
	}
	if role != protocol.Master && role != protocol.Deputy && role != protocol.Normal {
		return 0, errors.New("неверная сетевая роль")
	}
	if len(e.State.Players) >= MaxPlayers {
		return 0, errors.New("в игре уже шесть участников")
	}
	if e.State.NextPlayerID <= 0 || e.State.NextPlayerID >= math.MaxInt32 {
		return 0, errors.New("исчерпан диапазон ID игроков")
	}
	id := e.State.NextPlayerID
	var snake protocol.Snake
	if status == protocol.Playing { //хочет играть
		var ok bool
		snake, ok = e.spawn(id, true)
		if !ok {
			return 0, errors.New("нет места для новой змейки")
		}
	}
	e.State.Players = append(e.State.Players, protocol.Player{Name: name, ID: id, IP: ip, Port: port, Role: role, Type: typ, Status: status})
	e.State.NextPlayerID++
	if status == protocol.Playing {
		e.State.Snakes = append(e.State.Snakes, snake)
	}
	e.refill()
	return id, nil
}

func (e *Engine) RemovePlayer(id int32) bool {
	idx := e.playerIndex(id)
	if idx < 0 {
		return false
	}
	e.State.Players = append(e.State.Players[:idx], e.State.Players[idx+1:]...) //удаляем элемент из середины среза
	e.removeSnake(id)
	delete(e.lastSteer, id)
	e.refill()
	return true
}
//переход между игрой и просмотром (смена статуса)
func (e *Engine) SetStatus(id int32, status protocol.Status) (bool, error) {
	idx := e.playerIndex(id)
	if idx < 0 {
		return false, errors.New("игрок не найден")
	}
	if status != protocol.Playing && status != protocol.Viewing {
		return false, errors.New("неверный статус игрока")
	}
	if e.State.Players[idx].Status == status {
		return false, nil
	}
	if status == protocol.Playing {
		snake, ok := e.spawn(id, true)
		if !ok {
			return false, errors.New("нет места для новой змейки")
		}
		e.State.Snakes = append(e.State.Snakes, snake)
	} else {
		e.removeSnake(id)
	}
	e.State.Players[idx].Status = status
	e.refill()
	return true, nil
}

// Steer проверяет разворот по текущей шее
func (e *Engine) Steer(id int32, dir protocol.Direction, seq int64) {
	if dir < protocol.Up || dir > protocol.Right || seq < 0 {
		return
	}
	if old, ok := e.lastSteer[id]; ok && seq <= old {
		return
	}
	for _, s := range e.State.Snakes { //ищем змейку
		if s.PlayerID != id {
			continue
		}
		//координаты всех клеток змейки
		cells, err := protocol.ExpandSnake(s, e.Config)
		//разворот в шею
		if err != nil || len(cells) < 2 || e.move(cells[0], dir) == cells[1] {
			return
		}
		e.pending[id] = command{direction: dir, seq: seq}
		e.lastSteer[id] = seq
		return
	}
}

// Tick рассчитывает движение и столкновения всех змеек одновременно.
func (e *Engine) Tick() error {
	if e.State.StateOrder >= math.MaxInt32 {
		return errors.New("исчерпан счётчик состояний игры")
	}
	type movedSnake struct { //змейки после предполагаемого перемещения
		id        int32
		cells     []protocol.Coord
		direction protocol.Direction
	}
	moved := make([]movedSnake, 0, len(e.State.Snakes))
	food := make(map[protocol.Coord]bool, len(e.State.Foods)) //чтобы удобно было передирать еду
	for _, c := range e.State.Foods {
		food[c] = true
	} 
	consumed := make(map[protocol.Coord]bool) //съедена ли еда за этот ход
	points := make(map[int32]int32) //сколько очков игрок заработал за ход
	for _, s := range e.State.Snakes {
		cells, err := protocol.ExpandSnake(s, e.Config)
		if err != nil {
			return err
		}
		dir := s.HeadDirection
		if pending, ok := e.pending[s.PlayerID]; ok { 
			dir = pending.direction
		}//берем последнее направление (если нового нет,то берем прошлое)
		head := e.move(cells[0], dir)//новая голова
		bodyLength := len(cells) - 1
		if food[head] {
			points[s.PlayerID]++
			consumed[head] = true
			if len(cells) < MaxLength {
				bodyLength++
			}
		}
		next := make([]protocol.Coord, 1, bodyLength+1) //новое тело
		next[0] = head
		next = append(next, cells[:bodyLength]...)
		moved = append(moved, movedSnake{s.PlayerID, next, dir})
	}
	dead := make(map[int32]bool)
	for i, s := range moved { //змейка для которой проверяем столкновения
		for j, other := range moved { //все змейки с которыми она могла столкнутся
			start := 0 //с какой клетки змейки мы начинаем проверять столкновение
			if i == j {
				start = 1
			}
			for _, c := range other.cells[start:] {//Перебираем клетки второй змейки
				if s.cells[0] != c { //голова первой змейки после перемеещнеиия
					continue
				}
				dead[s.id] = true
				if i != j {
					points[other.id]++
				}

				break
			}
		}
	}
	//начисляем очки игрокам
	for i := range e.State.Players { 
		p := &e.State.Players[i]
		if add := points[p.ID]; add > math.MaxInt32-p.Score {
			p.Score = math.MaxInt32
		} else {
			p.Score += add
		}
		if dead[p.ID] {
			p.Status = protocol.Viewing
		}
	}
	e.State.Snakes = nil //новый срез змеек
	for _, s := range moved {
		if !dead[s.id] {
			e.State.Snakes = append(e.State.Snakes, protocol.CompressSnake(s.id, s.cells, s.direction, e.Config))
		}
	}
	//удаляем съеденую еду
	kept := e.State.Foods[:0]
	for _, c := range e.State.Foods {
		if !consumed[c] {
			kept = append(kept, c)
		}
	}
	e.State.Foods = kept
	clear(e.pending)
	e.refill()
	return e.Bump()
}
//может ли новый участник играть
func (e *Engine) CanJoin() bool {
	if len(e.State.Players) >= MaxPlayers || e.State.NextPlayerID <= 0 || e.State.NextPlayerID >= math.MaxInt32 {
		return false
	}
	_, ok := e.spawn(e.State.NextPlayerID, false)
	return ok
}

func (e *Engine) Snapshot() protocol.State { return clone(e.State) }

func clone(s protocol.State) protocol.State {
	s.Players = append([]protocol.Player(nil), s.Players...)
	s.Foods = append([]protocol.Coord(nil), s.Foods...)
	s.Snakes = append([]protocol.Snake(nil), s.Snakes...)
	for i := range s.Snakes {
		s.Snakes[i].Points = append([]protocol.Coord(nil), s.Snakes[i].Points...)
	}
	return s
}
//поиск игрока по ID
func (e *Engine) playerIndex(id int32) int {
	for i := range e.State.Players {
		if e.State.Players[i].ID == id {
			return i
		}
	}
	return -1
}

func (e *Engine) removeSnake(id int32) {
	for i, s := range e.State.Snakes {
		if s.PlayerID == id {
			e.State.Snakes = append(e.State.Snakes[:i], e.State.Snakes[i+1:]...)
			break
		}
	}
	delete(e.pending, id)
}

//нормализация координат
func (e *Engine) wrap(c protocol.Coord) protocol.Coord {
	c.X = (c.X%e.Config.Width + e.Config.Width) % e.Config.Width
	c.Y = (c.Y%e.Config.Height + e.Config.Height) % e.Config.Height
	return c
}

func (e *Engine) move(c protocol.Coord, dir protocol.Direction) protocol.Coord {
	switch dir {
	case protocol.Up:
		c.Y--
	case protocol.Down:
		c.Y++
	case protocol.Left:
		c.X--
	case protocol.Right:
		c.X++
	}
	return e.wrap(c)
}

//оккупированные клетки
func (e *Engine) occupied() map[protocol.Coord]bool {
	occupied := make(map[protocol.Coord]bool)
	for _, s := range e.State.Snakes {
		cells, err := protocol.ExpandSnake(s, e.Config)
		if err != nil {
			continue
		}
		for _, c := range cells {
			occupied[c] = true
		}
	}
	return occupied
}

func (e *Engine) spawn(id int32, random bool) (protocol.Snake, bool) {
	if len(e.State.Snakes) >= MaxSnakes {
		return protocol.Snake{}, false
	}
	occupied := e.occupied()
	foods := make(map[protocol.Coord]bool, len(e.State.Foods))
	for _, c := range e.State.Foods {
		foods[c] = true
	}
	total := int(e.Config.Width * e.Config.Height)
	start := 0
	if random {
		start = e.rng.Intn(total)
	}
	for n := 0; n < total; n++ {
		index := (start + n) % total
		head := protocol.Coord{X: int32(index) % e.Config.Width, Y: int32(index) / e.Config.Width}
		if foods[head] {//еда под головой
			continue
		}
		clearSquare := true
		for dy := int32(-2); dy <= 2 && clearSquare; dy++ {
			for dx := int32(-2); dx <= 2; dx++ {
				if occupied[e.wrap(protocol.Coord{X: head.X + dx, Y: head.Y + dy})] {
					clearSquare = false
					break
				}
			}
		}
		if !clearSquare {
			continue
		}
		directions := []protocol.Direction{protocol.Up, protocol.Down, protocol.Left, protocol.Right}
		if random {
			e.rng.Shuffle(len(directions), func(i, j int) { directions[i], directions[j] = directions[j], directions[i] })
		}
		for _, dir := range directions {
			back := protocol.Up
			switch dir {
			case protocol.Up:
				back = protocol.Down
			case protocol.Down:
				back = protocol.Up
			case protocol.Left:
				back = protocol.Right
			case protocol.Right:
				back = protocol.Left
			}
			tail := e.move(head, back)
			if foods[tail] {
				continue
			}
			return protocol.CompressSnake(id, []protocol.Coord{head, tail}, dir, e.Config), true
		}
	}
	return protocol.Snake{}, false
}

// Лишняя еда остаётся на поле при уменьшении числа змеек
func (e *Engine) refill() {
	target := int(e.Config.FoodStatic) + len(e.State.Snakes)
	missing := target - len(e.State.Foods)
	if missing <= 0 {
		return
	}
	occupied := e.occupied()
	for _, c := range e.State.Foods {
		occupied[c] = true
	}
	free := make([]protocol.Coord, 0, int(e.Config.Width*e.Config.Height)-len(occupied))
	for y := int32(0); y < e.Config.Height; y++ {
		for x := int32(0); x < e.Config.Width; x++ {
			c := protocol.Coord{X: x, Y: y}
			if !occupied[c] {
				free = append(free, c)
			}
		}
	}
	if missing > len(free) {
		missing = len(free)
	}
	for i := 0; i < missing; i++ {
		j := i + e.rng.Intn(len(free)-i)
		free[i], free[j] = free[j], free[i]
		e.State.Foods = append(e.State.Foods, free[i])
	}
}

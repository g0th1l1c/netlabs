package protocol

// Указатели отличают отсутствующее поле от нулевого значения.
type Role int32

const (
	Normal Role = 0
	Master Role = 1
	Deputy Role = 2
)

type Status int32

const (
	Playing Status = 0
	Viewing Status = 1
)

type PlayerType int32

const (
	Human PlayerType = 0
	Robot PlayerType = 1
)

type Direction int32

const (
	Up    Direction = 1
	Down  Direction = 2
	Left  Direction = 3
	Right Direction = 4
)

type Coord struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}
type Config struct {
	Width        int32 `json:"width"`
	Height       int32 `json:"height"`
	FoodStatic   int32 `json:"food_static"`
	StateDelayMS int32 `json:"state_delay_ms"` //Интервал между игровыми ходами в миллисекундах
}

func DefaultConfig() Config { return Config{40, 30, 1, 1000} }

type Player struct {
	Name   string     `json:"name"`
	ID     int32      `json:"id"`
	IP     string     `json:"ip"`
	Port   int32      `json:"port"`
	Role   Role       `json:"role"`
	Type   PlayerType `json:"type"`
	Score  int32      `json:"score"`
	Status Status     `json:"status"`
}
type Snake struct {
	PlayerID      int32     `json:"player_id"`
	Points        []Coord   `json:"points"`
	HeadDirection Direction `json:"head_direction"`
}
type State struct {
	StateOrder   int32    `json:"state_order"` //Порядковый номер игрового состояния
	Snakes       []Snake  `json:"snakes"`
	Foods        []Coord  `json:"foods"`
	Players      []Player `json:"players"`
	NextPlayerID int32    `json:"next_player_id"`
}
type Announcement struct { //подключайтесь!!!
	Players  []Player `json:"players"`
	Config   Config   `json:"config"`
	CanJoin  bool     `json:"can_join"`
	GameName string   `json:"game_name"`
}
type Join struct {
	PlayerType      PlayerType
	PlayerName      string
	GameName        string
	RequestedStatus Status
}
type Error struct {
	Message    string
	RequestSeq int64 //номер сообщения, на котором возникла ошибка
}
type RoleChange struct {
	SenderRole   *Role
	ReceiverRole *Role
	StateOrder   int32
}
type Kind uint8

const (
	Ping            Kind = 2 //Проверка активности участника
	Steer           Kind = 3 //Команда поворота
	Ack             Kind = 4 //Подтверждение получения сообщения
	StateMsg        Kind = 5 //Актуальное игровое состояние
	AnnouncementMsg Kind = 6 //Анонс существующих игр
	JoinMsg         Kind = 7 //Запрос подключения
	ErrorMsg        Kind = 8
	RoleChangeMsg   Kind = 9
	Discover        Kind = 12 //Запрос информации об играх
	StatusChange    Kind = 15
	Leave           Kind = 16
	Detonate        Kind = 18 // Расширение: запрос подрыва ведущему.
)

type Message struct {
	CheatCode  string
	TargetID   int32
	Seq        int64
	SenderID   *int32
	ReceiverID *int32
	Version    uint32
	GameName   string
	Kind       Kind
	Direction  Direction
	State      *State
	Games      []Announcement
	Join       *Join
	Error      *Error
	RoleChange *RoleChange
	Status     Status
}

func ID(v int32) *int32    { return &v }
func RolePtr(v Role) *Role { return &v }

const MaxDatagram = 1200

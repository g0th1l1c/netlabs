package protocol

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

func testState() State {
	return State{StateOrder: 5, NextPlayerID: 2, Players: []Player{{ID: 1, Name: "Алиса", Role: Master, Status: Playing}}, Snakes: []Snake{{PlayerID: 1, Points: []Coord{{5, 1}, {3, 0}, {0, 2}, {-4, 0}}, HeadDirection: Left}}, Foods: []Coord{{7, 6}, {8, 7}}}
}
func TestJoinGoldenWire(t *testing.T) {
	m := Message{Seq: 7, Version: 2, GameName: "g", Kind: JoinMsg, Join: &Join{PlayerName: "alice", GameName: "g", RequestedStatus: Playing}}
	want, _ := hex.DecodeString("08073a0c1a05616c696365220167300068028a010167")
	b, e := Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(b, want) {
		t.Fatalf("wire = %x, want %x", b, want)
	}
	got, e := Unmarshal(want)
	if e != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("decode = %+v, %v", got, e)
	}
}
func TestAllMessageKindsRoundTrip(t *testing.T) {
	s := testState()
	c := Config{10, 10, 1, 100}
	ms := []Message{{Kind: Ping}, {Kind: Ack}, {Kind: Discover}, {Kind: Leave}, {Kind: Steer, Direction: Up}, {Kind: StateMsg, State: &s}, {Kind: AnnouncementMsg, Games: []Announcement{{Players: s.Players, Config: c, CanJoin: true, GameName: "тест"}}}, {Kind: JoinMsg, Join: &Join{PlayerType: Robot, PlayerName: "имя", GameName: "тест", RequestedStatus: Viewing}}, {Kind: ErrorMsg, Error: &Error{Message: "Нет места", RequestSeq: 1}}, {Kind: RoleChangeMsg, RoleChange: &RoleChange{SenderRole: RolePtr(Master), ReceiverRole: RolePtr(Deputy), StateOrder: 10}}, {Kind: StatusChange, Status: Viewing}}
	for _, m := range ms {
		m.Seq = 19
		m.Version = 2
		m.GameName = "тест"
		m.SenderID = ID(1)
		m.ReceiverID = ID(2)
		b, e := Marshal(m)
		if e != nil {
			t.Fatalf("kind %d: %v", m.Kind, e)
		}
		got, e := Unmarshal(b)
		if e != nil || !reflect.DeepEqual(m, got) {
			t.Fatalf("kind %d: got %+v, err %v", m.Kind, got, e)
		}
	}
}
func TestProto2Defaults(t *testing.T) {
	p := encodePlayers([]Player{{Name: "x", ID: 1, Role: Master, Status: Viewing}})
	g := putB(nil, 1, p)
	g = putB(g, 2, nil)
	g = putS(g, 4, "g")
	b := putN(nil, 1, 0)
	b = putB(b, 6, putB(nil, 1, g))
	b = putN(b, 13, 2)
	m, e := Unmarshal(b)
	if e != nil {
		t.Fatal(e)
	}
	if m.Games[0].Config != DefaultConfig() || !m.Games[0].CanJoin {
		t.Fatalf("defaults: %+v", m.Games[0])
	}
}
func TestRequiredAndMalformed(t *testing.T) {
	base := func(k Kind, p []byte) []byte {
		b := putN(nil, 1, 0)
		b = putB(b, protowire.Number(k), p)
		b = putN(b, 13, 2)
		return putS(b, 17, "g")
	}
	cases := [][]byte{nil, {8}, {0, 0}, make([]byte, 1201), putN(nil, 1, 1), base(Steer, nil), base(StateMsg, nil), base(JoinMsg, putS(nil, 3, "x")), base(StatusChange, nil), base(ErrorMsg, putS(nil, 1, "bad")), base(RoleChangeMsg, putN(nil, 3, 1)), base(Steer, putN(nil, 1, 7)), base(JoinMsg, putS(putS(putN(nil, 6, 0), 3, string([]byte{0xff})), 4, "g"))}
	for i, b := range cases {
		if _, e := Unmarshal(b); e == nil {
			t.Errorf("case %d accepted %x", i, b)
		}
	}
	s := testState()
	raw := encodeState(s)
	fs, e := parse(raw)
	if e != nil {
		t.Fatal(e)
	}
	for _, required := range []protowire.Number{1, 4, 5} {
		var missing []byte
		for _, f := range fs {
			if f.n == required {
				continue
			}
			if f.t == protowire.BytesType {
				missing = putB(missing, f.n, f.b)
			} else {
				missing = putN(missing, f.n, f.v)
			}
		}
		if _, e := Unmarshal(base(StateMsg, putB(nil, 1, missing))); e == nil {
			t.Errorf("missing State field %d accepted", required)
		}
	}
}
func TestUnknownFieldsAreNotCopied(t *testing.T) {
	m := Message{Seq: 0, Version: 2, Kind: Ping, GameName: "g"}
	want, e := Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	b := putS(append([]byte(nil), want...), 100, "unknown")
	m, e = Unmarshal(b)
	if e != nil {
		t.Fatal(e)
	}
	got, e := Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("unknown field re-emitted: %x", got)
	}
}
func TestOneofLastWinsAndSameMessageMerges(t *testing.T) {
	b := putN(nil, 1, 0)
	b = putB(b, 3, putN(nil, 1, uint64(Up)))
	b = putB(b, 15, putN(nil, 1, uint64(Viewing)))
	b = putN(b, 13, 2)
	b = putS(b, 17, "g")
	m, e := Unmarshal(b)
	if e != nil || m.Kind != StatusChange || m.Status != Viewing {
		t.Fatalf("last wins: %+v %v", m, e)
	}
	b = putN(nil, 1, 0)
	b = putB(b, 7, putS(nil, 3, "p"))
	b = putB(b, 7, putS(putN(nil, 6, 0), 4, "g"))
	b = putN(b, 13, 2)
	b = putS(b, 17, "g")
	m, e = Unmarshal(b)
	if e != nil || m.Join == nil || m.Join.PlayerName != "p" {
		t.Fatalf("merge: %+v %v", m, e)
	}
}
func TestWorstCaseStateFitsDatagram(t *testing.T) {
	s := State{StateOrder: math.MaxInt32, NextPlayerID: math.MaxInt32}
	for i := 0; i < 6; i++ {
		p := Player{Name: strings.Repeat("n", 24), ID: math.MaxInt32 - int32(i) - 1, IP: fmt.Sprintf("255.255.255.%d", 250+i), Port: 65535, Role: Normal, Type: Robot, Score: math.MaxInt32, Status: Viewing}
		if i == 0 {
			p.Role = Master
			p.IP = ""
			p.Port = 0
		}
		if i == 1 {
			p.Role = Deputy
		}
		if i < 4 {
			p.Status = Playing
			snake := Snake{PlayerID: p.ID, HeadDirection: Left, Points: []Coord{{65 + 17*int32(i%2), 65 + 17*int32(i/2)}}}
			for j := 1; j < 32; j++ {
				if j%2 == 1 {
					snake.Points = append(snake.Points, Coord{X: 1})
				} else {
					snake.Points = append(snake.Points, Coord{Y: 1})
				}
			}
			s.Snakes = append(s.Snakes, snake)
		}
		s.Players = append(s.Players, p)
	}
	for i := 0; i < 14; i++ {
		s.Foods = append(s.Foods, Coord{99, 65 + int32(i)})
	}
	if err := ValidateState(s, Config{100, 100, 10, 3000}); err != nil {
		t.Fatal(err)
	}
	m := Message{Seq: math.MaxInt64, Version: 2, GameName: strings.Repeat("g", 32), SenderID: ID(math.MaxInt32 - 1), ReceiverID: ID(math.MaxInt32 - 2), Kind: StateMsg, State: &s}
	b, e := Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	if len(b) > 1145 {
		t.Fatalf("worst-case state = %d bytes, maximum 1145", len(b))
	}
	t.Logf("worst-case state = %d bytes", len(b))
	if _, e = Unmarshal(b); e != nil {
		t.Fatal(e)
	}
}

// Independent official runtime verifies protobuf required fields, nested
// messages, signed-coordinate wire values and the envelope field numbers.
func TestOfficialProtobufRuntimeInterop(t *testing.T) {
	optional, required, repeated := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, descriptorpb.FieldDescriptorProto_LABEL_REQUIRED, descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	field := func(name string, n int32, typ descriptorpb.FieldDescriptorProto_Type, label descriptorpb.FieldDescriptorProto_Label, typeName string) *descriptorpb.FieldDescriptorProto {
		f := &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(n), Type: &typ, Label: &label}
		if typeName != "" {
			f.TypeName = proto.String(typeName)
		}
		return f
	}
	msg := func(name string, fs ...*descriptorpb.FieldDescriptorProto) *descriptorpb.DescriptorProto {
		return &descriptorpb.DescriptorProto{Name: proto.String(name), Field: fs}
	}
	i32, i64, u32, str, sint, mt := descriptorpb.FieldDescriptorProto_TYPE_INT32, descriptorpb.FieldDescriptorProto_TYPE_INT64, descriptorpb.FieldDescriptorProto_TYPE_UINT32, descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_SINT32, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	file := &descriptorpb.FileDescriptorProto{Name: proto.String("interop.proto"), Package: proto.String("interop"), Syntax: proto.String("proto2"), MessageType: []*descriptorpb.DescriptorProto{
		msg("Coord", field("x", 1, sint, optional, ""), field("y", 2, sint, optional, "")),
		msg("Snake", field("player_id", 1, i32, required, ""), field("points", 2, mt, repeated, ".interop.Coord"), field("head_direction", 4, i32, required, "")),
		msg("Player", field("name", 1, str, required, ""), field("id", 2, i32, required, ""), field("ip_address", 3, str, optional, ""), field("port", 4, i32, optional, ""), field("role", 5, i32, required, ""), field("type", 6, i32, optional, ""), field("score", 7, i32, required, ""), field("status", 8, i32, required, "")),
		msg("Players", field("players", 1, mt, repeated, ".interop.Player")),
		msg("State", field("state_order", 1, i32, required, ""), field("snakes", 2, mt, repeated, ".interop.Snake"), field("foods", 3, mt, repeated, ".interop.Coord"), field("players", 4, mt, required, ".interop.Players"), field("next_player_id", 5, i32, required, "")),
		msg("StateMsg", field("state", 1, mt, required, ".interop.State")),
		msg("Message", field("msg_seq", 1, i64, required, ""), field("state", 5, mt, optional, ".interop.StateMsg"), field("sender_id", 10, i32, optional, ""), field("receiver_id", 11, i32, optional, ""), field("protocol_version", 13, u32, required, ""), field("game_name", 17, str, optional, "")),
	}}
	fd, e := protodesc.NewFile(file, nil)
	if e != nil {
		t.Fatal(e)
	}
	dynamic := dynamicpb.NewMessage(fd.Messages().ByName("Message"))
	s := testState()
	m := Message{Seq: 22, Version: 2, GameName: "g", SenderID: ID(1), ReceiverID: ID(2), Kind: StateMsg, State: &s}
	b, e := Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	if e = proto.Unmarshal(b, dynamic); e != nil {
		t.Fatal(e)
	}
	get := func(m protoreflect.Message, name protoreflect.Name) protoreflect.Value {
		return m.Get(m.Descriptor().Fields().ByName(name))
	}
	state := get(get(dynamic, "state").Message(), "state").Message()
	snake := get(state, "snakes").List().Get(0).Message()
	lastPoint := get(snake, "points").List().Get(3).Message()
	if get(lastPoint, "x").Int() != -4 {
		t.Fatal("signed coordinate did not decode")
	}
	reencoded, e := proto.Marshal(dynamic)
	if e != nil {
		t.Fatal(e)
	}
	got, e := Unmarshal(reencoded)
	if e != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("official re-encode: %+v, %v", got, e)
	}
}
func FuzzUnmarshal(f *testing.F) {
	f.Add([]byte{8, 0, 18, 0, 104, 2, 138, 1, 1, 'g'})
	f.Add([]byte{255})
	f.Fuzz(func(t *testing.T, b []byte) {
		m, e := Unmarshal(b)
		if e != nil {
			return
		}
		encoded, e := Marshal(m)
		if e != nil {
			t.Fatalf("decoded message cannot encode: %v", e)
		}
		if _, e = Unmarshal(encoded); e != nil {
			t.Fatalf("round trip: %v", e)
		}
	})
}

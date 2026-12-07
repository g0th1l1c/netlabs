package protocol

import "testing"

func TestDetonateRoundTrip(t *testing.T) {
	m := Message{Version: 2, Seq: 42, Kind: Detonate, GameName: "test", SenderID: ID(3), ReceiverID: ID(1), TargetID: 2, CheatCode: "DEIDAROCHKA"}
	b, err := Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != Detonate || got.TargetID != 2 || got.CheatCode != m.CheatCode || got.Seq != 42 {
		t.Fatalf("искажён запрос: %+v", got)
	}
	m.TargetID = 0
	if _, err := Marshal(m); err == nil {
		t.Fatal("принята неверная цель")
	}
}

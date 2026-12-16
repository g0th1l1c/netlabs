package node

import (
	p "snakes/internal/protocol"
	"testing"
)

func TestCatalogueGroupsInterfacesButKeepsNamesakes(t *testing.T) {
	n := Node{games: map[string]GameEntry{}}
	for i, addr := range []string{"192.168.1.2:4001", "10.0.0.2:4001", "192.168.1.2:4002"} {
		id := uint64(1)
		if i == 2 {
			id = 2
		}
		m := p.Message{Version: 2, Kind: p.AnnouncementMsg, Games: []p.Announcement{{GameName: "same", AdvertiserID: id, Config: p.DefaultConfig(), Players: []p.Player{{ID: 1, Name: "host", Role: p.Master, Status: p.Viewing}}}}}
		data, err := p.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := p.Unmarshal(data)
		if err != nil {
			t.Fatal(err)
		}
		n.games[addr] = GameEntry{Announcement: msg.Games[0], Endpoint: addr, Source: "LAN"}
	}
	if got := len(n.visibleGames()); got != 2 {
		t.Fatalf("карточек: %d", got)
	}
}

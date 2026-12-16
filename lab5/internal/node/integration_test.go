package node_test

import (
	"context"
	"net"
	"testing"
	"time"

	"snakes/internal/node"
	p "snakes/internal/protocol"
)

func newNode(t *testing.T) *node.Node {
	t.Helper()
	n, err := node.New(node.Options{Listen: "127.0.0.1:0", Catalog: "127.0.0.1:1", DisableMulticast: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	return n
}
func command(t *testing.T, n *node.Node, c node.Command) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := n.Command(ctx, c); err != nil {
		t.Fatal(err)
	}
}
func await(t *testing.T, n *node.Node, pred func(node.View) bool) node.View {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		v := n.Snapshot()
		if pred(v) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition timed out, snapshot: %+v session: %+v", n.Snapshot(), n.Snapshot().Session)
	return node.View{}
}
func count(v node.View, k int) bool {
	return v.Session != nil && v.Session.State != nil && len(v.Session.State.Players) == k
}
func role(v node.View) p.Role {
	if v.Session != nil && v.Session.State != nil {
		for _, pl := range v.Session.State.Players {
			if pl.ID == v.Session.MyID {
				return pl.Role
			}
		}
	}
	return p.Normal
}
func status(v node.View) p.Status {
	if v.Session != nil && v.Session.State != nil {
		for _, pl := range v.Session.State.Players {
			if pl.ID == v.Session.MyID {
				return pl.Status
			}
		}
	}
	return p.Viewing
}
func create(t *testing.T, n *node.Node) {
	command(t, n, node.Command{Action: "create", Name: "Host", GameName: "integration", Config: p.Config{Width: 40, Height: 30, FoodStatic: 1, StateDelayMS: 3000}})
}
func join(t *testing.T, n, master *node.Node, st p.Status) {
	command(t, n, node.Command{Action: "join", Name: "Guest", GameName: "integration", Endpoint: master.Snapshot().Endpoint, Status: st})
}

func TestThreeNodesFailoverAndStatus(t *testing.T) {
	a, b, c := newNode(t), newNode(t), newNode(t)
	create(t, a)
	join(t, b, a, p.Viewing)
	await(t, b, func(v node.View) bool { return count(v, 2) && role(v) == p.Deputy })
	join(t, c, a, p.Playing)
	before := await(t, c, func(v node.View) bool { return count(v, 3) })
	command(t, b, node.Command{Action: "status", Status: p.Playing})
	await(t, b, func(v node.View) bool { return status(v) == p.Playing })
	command(t, b, node.Command{Action: "status", Status: p.Viewing})
	await(t, b, func(v node.View) bool { return count(v, 3) && status(v) == p.Viewing && role(v) == p.Deputy })

	time.Sleep(1300 * time.Millisecond)
	if !count(c.Snapshot(), 3) {
		t.Fatalf("lost peer between ticks: %+v", c.Snapshot())
	}
	a.Close()
	after := await(t, b, func(v node.View) bool { return count(v, 2) && role(v) == p.Master })
	await(t, c, func(v node.View) bool { return count(v, 2) && role(v) == p.Deputy })
	if after.Session.State.StateOrder <= before.Session.State.StateOrder {
		t.Fatal("state order regressed")
	}
	if after.Session.State.NextPlayerID != before.Session.State.NextPlayerID {
		t.Fatal("next ID changed on takeover")
	}
	command(t, b, node.Command{Action: "status", Status: p.Playing})
	await(t, c, func(v node.View) bool { return count(v, 2) && len(v.Session.State.Snakes) == 2 })
}
func TestGracefulHandoffAndFreshEndpoint(t *testing.T) {
	a, b := newNode(t), newNode(t)
	create(t, a)
	join(t, b, a, p.Viewing)
	await(t, b, func(v node.View) bool { return count(v, 2) })
	old := a.Snapshot().Endpoint
	command(t, a, node.Command{Action: "leave"})
	await(t, a, func(v node.View) bool { return v.Session == nil })
	await(t, b, func(v node.View) bool { return count(v, 1) && role(v) == p.Master })
	if a.Snapshot().Endpoint == old {
		t.Fatal("new session reuses old endpoint")
	}
	create(t, a)
	if !count(a.Snapshot(), 1) {
		t.Fatal("cannot restart")
	}
}
func TestMissingDeputyEndsSession(t *testing.T) {
	// Отключаем ведущего и заместителя, оставляя обычного участника.
	a, b, c := newNode(t), newNode(t), newNode(t)
	create(t, a)
	join(t, b, a, p.Viewing)
	await(t, b, func(v node.View) bool { return count(v, 2) })
	join(t, c, a, p.Viewing)
	await(t, c, func(v node.View) bool { return count(v, 3) })
	a.Close()
	b.Close()
	v := await(t, c, func(v node.View) bool { return v.Session == nil })
	if v.Error == "" {
		t.Fatal("missing failure explanation")
	}
}
func TestCatalogDiscoveryUsesGameSocket(t *testing.T) {
	a, b := newNode(t), newNode(t)
	create(t, a)

	addr, _ := net.ResolveUDPAddr("udp4", a.Snapshot().Endpoint)
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	data, _ := p.Marshal(p.Message{Seq: 0, Version: 2, Kind: p.Discover})
	_, err = c.WriteToUDP(data, addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1201)
	size, src, err := c.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	m, err := p.Unmarshal(buf[:size])
	if err != nil || m.Kind != p.AnnouncementMsg || src.Port != addr.Port {
		t.Fatalf("bad discovery: %+v %v", m, err)
	}
	_ = b
}

func TestDetonatePublishesDeathAndAllowsReturn(t *testing.T) {
	a, b := newNode(t), newNode(t)
	create(t, a)
	join(t, b, a, p.Playing)
	before := await(t, b, func(v node.View) bool { return count(v, 2) && role(v) == p.Deputy })
	id := before.Session.MyID
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.Command(ctx, node.Command{Action: "detonate", TargetID: 1}); err == nil {
		t.Fatal("чит доступен без активации")
	}
	command(t, a, node.Command{Action: "cheat_unlock", Code: "DEIDAROCHKA"})
	if err := a.Command(ctx, node.Command{Action: "detonate", TargetID: 1}); err == nil {
		t.Fatal("master targeted self")
	}
	command(t, a, node.Command{Action: "detonate", TargetID: id})
	after := await(t, b, func(v node.View) bool { return count(v, 2) && status(v) == p.Viewing })
	if role(after) != p.Deputy || after.Session.MyID != id {
		t.Fatal("role or identity changed")
	}
	if after.Session.State.StateOrder <= before.Session.State.StateOrder {
		t.Fatal("death not published")
	}
	for _, s := range after.Session.State.Snakes {
		if s.PlayerID == id {
			t.Fatal("snake survived")
		}
	}
	if err := a.Command(ctx, node.Command{Action: "detonate", TargetID: id}); err == nil {
		t.Fatal("viewer targeted")
	}
	command(t, b, node.Command{Action: "status", Status: p.Playing})
	await(t, b, func(v node.View) bool { return status(v) == p.Playing && role(v) == p.Deputy })
}

func TestTwoPlayersTakeoverPersists(t *testing.T) {
	for _, graceful := range []bool{true, false} {
		t.Run(map[bool]string{true: "leave", false: "crash"}[graceful], func(t *testing.T) {
			a, b := newNode(t), newNode(t)
			create(t, a)
			join(t, b, a, p.Playing)
			await(t, b, func(v node.View) bool { return count(v, 2) && role(v) == p.Deputy })
			if graceful {
				command(t, a, node.Command{Action: "leave"})
			} else {
				a.Close()
			}
			await(t, b, func(v node.View) bool { return count(v, 1) && role(v) == p.Master })
			time.Sleep(3500 * time.Millisecond)
			if v := b.Snapshot(); !count(v, 1) || role(v) != p.Master {
				t.Fatalf("takeover lost: %+v", v)
			}
		})
	}
}

func TestMulticastSelectedGameHandoff(t *testing.T) {
	makeNode := func() *node.Node {
		n, err := node.New(node.Options{Listen: ":0", Catalog: "127.0.0.1:1"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(n.Close)
		return n
	}
	a, b := makeNode(), makeNode()
	create(t, a)
	catalog := await(t, b, func(v node.View) bool { return len(v.Games) > 0 })
	for _, g := range catalog.Games {
		if g.GameName != "integration" {
			continue
		}
		t.Logf("join %s", g.Endpoint)
		command(t, b, node.Command{Action: "join", Name: "Guest", GameName: g.GameName, Endpoint: g.Endpoint, Status: p.Playing})
		break
	}
	await(t, b, func(v node.View) bool { return count(v, 2) && role(v) == p.Deputy })
	command(t, a, node.Command{Action: "leave"})
	await(t, b, func(v node.View) bool { return count(v, 1) && role(v) == p.Master })
	time.Sleep(3500 * time.Millisecond)
	if v := b.Snapshot(); !count(v, 1) {
		t.Fatalf("session lost: %+v", v)
	}
}

func TestFourNodesSuccessiveHandoffs(t *testing.T) {
	a, b, c, d := newNode(t), newNode(t), newNode(t), newNode(t)
	create(t, a)
	nodes := []*node.Node{a, b, c, d}
	for i, n := range nodes[1:] {
		join(t, n, a, p.Playing)
		await(t, n, func(v node.View) bool { return count(v, i+2) })
	}
	for i := 0; i < 3; i++ {
		remaining := len(nodes) - i
		await(t, nodes[i+1], func(v node.View) bool { return count(v, remaining) && role(v) == p.Deputy })
		command(t, nodes[i], node.Command{Action: "leave"})
		await(t, nodes[i], func(v node.View) bool { return v.Session == nil })
		for j, n := range nodes[i+1:] {
			await(t, n, func(v node.View) bool { return count(v, remaining-1) && (j != 0 || role(v) == p.Master) })
		}
	}
}

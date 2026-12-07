package node_test

import (
	"context"
	"snakes/internal/node"
	p "snakes/internal/protocol"
	"testing"
)

func TestNormalAndDeputyCanDetonateMaster(t *testing.T) {
	a, b, c := newNode(t), newNode(t), newNode(t)
	create(t, a)
	join(t, b, a, p.Playing)
	await(t, b, func(v node.View) bool { return count(v, 2) && role(v) == p.Deputy })
	join(t, c, a, p.Playing)
	await(t, c, func(v node.View) bool { return count(v, 3) && role(v) == p.Normal })
	for _, n := range []*node.Node{b, c} {
		if err := n.Command(context.Background(), node.Command{Action: "cheat_unlock", Code: "BOOM"}); err == nil {
			t.Fatal("принят старый код")
		}
		command(t, n, node.Command{Action: "cheat_unlock", Code: "DEIDAROCHKA"})
		command(t, n, node.Command{Action: "detonate", TargetID: 1})
		await(t, n, func(v node.View) bool { return v.Session != nil && v.Session.BlastStatus == "done" })
		await(t, a, func(v node.View) bool { return status(v) == p.Viewing && role(v) == p.Master })
		command(t, a, node.Command{Action: "status", Status: p.Playing})
		await(t, c, func(v node.View) bool {
			if !count(v, 3) {
				return false
			}
			for _, pl := range v.Session.State.Players {
				if pl.ID == 1 {
					return pl.Status == p.Playing
				}
			}
			return false
		})
	}
	command(t, c, node.Command{Action: "leave"})
	await(t, c, func(v node.View) bool { return v.Session == nil })
	join(t, c, a, p.Viewing)
	await(t, c, func(v node.View) bool { return count(v, 3) })
	if c.Snapshot().Session.CheatEnabled {
		t.Fatal("код сохранился после выхода")
	}
}

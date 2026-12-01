package game

import (
	"math"
	"math/rand"
	"reflect"
	"testing"

	"snakes/internal/protocol"
)

func newTestEngine(t *testing.T, width int32) *Engine {
	t.Helper()
	e, err := New(protocol.Config{Width: width, Height: 10, FoodStatic: 0, StateDelayMS: 100}, 17)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func addFixture(e *Engine, id int32, dir protocol.Direction, cells ...protocol.Coord) {
	role := protocol.Normal
	if id == 1 {
		role = protocol.Master
	} else if id == 2 {
		role = protocol.Deputy
	}
	e.State.Players = append(e.State.Players, protocol.Player{ID: id, Name: "player", Role: role, Status: protocol.Playing})
	e.State.Snakes = append(e.State.Snakes, protocol.CompressSnake(id, cells, dir, e.Config))
	if e.State.NextPlayerID <= id {
		e.State.NextPlayerID = id + 1
	}
}

func cellsOf(t *testing.T, e *Engine, id int32) []protocol.Coord {
	t.Helper()
	for _, s := range e.State.Snakes {
		if s.PlayerID == id {
			cells, err := protocol.ExpandSnake(s, e.Config)
			if err != nil {
				t.Fatal(err)
			}
			return cells
		}
	}
	return nil
}

func TestSimultaneousHeadsShareFoodAndCollisionPoints(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Right, protocol.Coord{X: 4, Y: 5}, protocol.Coord{X: 3, Y: 5})
	addFixture(e, 2, protocol.Left, protocol.Coord{X: 6, Y: 5}, protocol.Coord{X: 7, Y: 5})
	addFixture(e, 3, protocol.Down, protocol.Coord{X: 5, Y: 4}, protocol.Coord{X: 5, Y: 3})
	e.State.Foods = []protocol.Coord{{X: 5, Y: 5}}
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if len(e.State.Snakes) != 0 || len(e.State.Foods) != 0 {
		t.Fatalf("dead snakes must disappear without becoming food: %+v", e.State)
	}
	for i, p := range e.State.Players {
		if p.Score != 3 || p.Status != protocol.Viewing {
			t.Fatalf("player %+v: want three points and viewing", p)
		}
		if i == 0 && p.Role != protocol.Master || i == 1 && p.Role != protocol.Deputy {
			t.Fatalf("death changed network role: %+v", p)
		}
	}
	if e.State.StateOrder != 1 {
		t.Fatal("tick must publish one changed state")
	}
}

func TestFollowingTailDependsOnGrowthAndLengthCap(t *testing.T) {
	for _, length := range []int{31, 32} {
		t.Run(map[int]string{31: "growing", 32: "at-cap"}[length], func(t *testing.T) {
			e := newTestEngine(t, 40)
			body := make([]protocol.Coord, length)
			for i := range body {
				body[i] = protocol.Coord{X: int32(33 - length + i), Y: 5}
			}
			addFixture(e, 1, protocol.Left, body...)
			addFixture(e, 2, protocol.Left, protocol.Coord{X: 33, Y: 5}, protocol.Coord{X: 34, Y: 5})
			e.State.Foods = []protocol.Coord{{X: body[0].X - 1, Y: 5}}
			if err := e.Tick(); err != nil {
				t.Fatal(err)
			}
			if got := len(cellsOf(t, e, 1)); got != 32 {
				t.Fatalf("length=%d; want32", got)
			}
			if length == 31 {
				if e.State.Players[1].Status != protocol.Viewing || e.State.Players[0].Score != 2 {
					t.Fatalf("retained tail collision: %+v", e.State)
				}
			} else {
				if e.State.Players[1].Status != protocol.Playing || e.State.Players[0].Score != 1 {
					t.Fatalf("freed tail collision: %+v", e.State)
				}
			}
		})
	}
}

func TestHeadsSwappingCellsBothDie(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Right, protocol.Coord{X: 4, Y: 4}, protocol.Coord{X: 3, Y: 4})
	addFixture(e, 2, protocol.Left, protocol.Coord{X: 5, Y: 4}, protocol.Coord{X: 6, Y: 4})
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.State.Players {
		if p.Status != protocol.Viewing || p.Score != 1 {
			t.Fatalf("head swap: %+v", p)
		}
	}
}

func TestSelfCollisionGivesNoPoints(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Down, protocol.Coord{X: 2, Y: 2}, protocol.Coord{X: 2, Y: 1}, protocol.Coord{X: 1, Y: 1}, protocol.Coord{X: 1, Y: 2}, protocol.Coord{X: 1, Y: 3}, protocol.Coord{X: 2, Y: 3}, protocol.Coord{X: 3, Y: 3})
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if p := e.State.Players[0]; p.Status != protocol.Viewing || p.Score != 0 {
		t.Fatalf("self collision: %+v", p)
	}
}

func TestSteerUsesCurrentNeckAndMonotonicValidCommands(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Right, protocol.Coord{X: 4, Y: 4}, protocol.Coord{X: 3, Y: 4}, protocol.Coord{X: 2, Y: 4})
	e.Steer(1, protocol.Up, 10)
	e.Steer(1, protocol.Left, 11) // would reverse into current neck; leaves Up pending.
	e.Steer(1, protocol.Down, 9)  // late valid command cannot replace seq10.
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if got := cellsOf(t, e, 1)[0]; got != (protocol.Coord{X: 4, Y: 3}) {
		t.Fatalf("head=%+v", got)
	}
	e.Steer(1, protocol.Left, 9) // still stale after tick.
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if got := cellsOf(t, e, 1)[0]; got != (protocol.Coord{X: 4, Y: 2}) {
		t.Fatalf("head=%+v", got)
	}
}

func TestToroidalMovementAndNeckCheck(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Left, protocol.Coord{X: 0, Y: 0}, protocol.Coord{X: 1, Y: 0})
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if got := cellsOf(t, e, 1); !reflect.DeepEqual(got, []protocol.Coord{{X: 9, Y: 0}, {X: 0, Y: 0}}) {
		t.Fatalf("wrap: %+v", got)
	}
	e.Steer(1, protocol.Right, 1)
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if got := cellsOf(t, e, 1)[0]; got.X != 8 {
		t.Fatalf("reversal across edge accepted: %+v", got)
	}
}

func TestStatusKeepsIdentityRoleScoreAndExcessFood(t *testing.T) {
	e := newTestEngine(t, 10)
	id, err := e.AddPlayer("Илья", protocol.Human, protocol.Playing, protocol.Master, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	e.State.Players[0].Score = 42
	food := append([]protocol.Coord(nil), e.State.Foods...)
	if changed, err := e.SetStatus(id, protocol.Viewing); !changed || err != nil {
		t.Fatalf("view: %v %v", changed, err)
	}
	if len(e.State.Snakes) != 0 || !reflect.DeepEqual(e.State.Foods, food) {
		t.Fatal("view must remove snake and keep extra food")
	}
	if changed, err := e.SetStatus(id, protocol.Viewing); changed || err != nil {
		t.Fatalf("idempotent status: %v %v", changed, err)
	}
	if changed, err := e.SetStatus(id, protocol.Playing); !changed || err != nil {
		t.Fatalf("resume: %v %v", changed, err)
	}
	p := e.State.Players[0]
	if p.ID != id || p.Score != 42 || p.Role != protocol.Master || len(cellsOf(t, e, id)) != 2 {
		t.Fatalf("resume: %+v", e.State)
	}
	if e.State.StateOrder != 0 {
		t.Fatal("membership changes must leave publication to network")
	}
	if !e.RemovePlayer(id) {
		t.Fatal("remove failed")
	}
	newID, err := e.AddPlayer("next", protocol.Human, protocol.Viewing, protocol.Master, "", 0)
	if err != nil || newID <= id {
		t.Fatalf("ID reuse: %d %v", newID, err)
	}
}

func TestAdmissionLimitsAndFailedResumeAreAtomic(t *testing.T) {
	e := newTestEngine(t, 40)
	for i := 0; i < 6; i++ {
		status := protocol.Viewing
		if i < 4 {
			status = protocol.Playing
		}
		if _, err := e.AddPlayer("p", protocol.Human, status, protocol.Normal, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if e.CanJoin() {
		t.Fatal("full game permits playing")
	}
	before := e.Snapshot()
	if _, err := e.AddPlayer("p", protocol.Human, protocol.Viewing, protocol.Normal, "", 0); err == nil {
		t.Fatal("seventh participant admitted")
	}
	if _, err := e.SetStatus(5, protocol.Playing); err == nil {
		t.Fatal("fifth snake admitted")
	}
	if !reflect.DeepEqual(before, e.State) {
		t.Fatal("failed admission mutated state")
	}
}

func TestSpawnUsesEmptyToroidalSquareAndAvoidsFood(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Left, protocol.Coord{X: 0, Y: 0}, protocol.Coord{X: 1, Y: 0})
	e.State.Foods = []protocol.Coord{{X: 5, Y: 5}, {X: 4, Y: 5}, {X: 6, Y: 5}, {X: 5, Y: 4}, {X: 5, Y: 6}}
	id, err := e.AddPlayer("spawn", protocol.Human, protocol.Playing, protocol.Deputy, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	cells := cellsOf(t, e, id)
	for _, c := range cells {
		for _, f := range e.State.Foods {
			if c == f {
				t.Fatal("spawn on food")
			}
		}
	}
	for dy := int32(-2); dy <= 2; dy++ {
		for dx := int32(-2); dx <= 2; dx++ {
			c := e.wrap(protocol.Coord{X: cells[0].X + dx, Y: cells[0].Y + dy})
			if c == (protocol.Coord{X: 0, Y: 0}) || c == (protocol.Coord{X: 1, Y: 0}) {
				t.Fatalf("spawn square intersects snake across boundary: %+v", cells)
			}
		}
	}
	if e.move(cells[0], e.State.Snakes[1].HeadDirection) == cells[1] {
		t.Fatal("spawn faces tail")
	}
}

func TestNoSpawnSquareStillAllowsViewers(t *testing.T) {
	e := newTestEngine(t, 10)
	for id := int32(1); id <= 2; id++ {
		cells := make([]protocol.Coord, 10)
		for x := range cells {
			cells[x] = protocol.Coord{X: int32(x), Y: (id - 1) * 5}
		}
		addFixture(e, id, protocol.Up, cells...)
	}
	if e.CanJoin() {
		t.Fatal("every 5x5 square is obstructed")
	}
	next := e.State.NextPlayerID
	if _, err := e.AddPlayer("p", protocol.Human, protocol.Playing, protocol.Normal, "", 0); err == nil {
		t.Fatal("spawn admitted without square")
	}
	if e.State.NextPlayerID != next {
		t.Fatal("failed spawn consumed ID")
	}
	if _, err := e.AddPlayer("v", protocol.Human, protocol.Viewing, protocol.Normal, "", 0); err != nil {
		t.Fatal(err)
	}
}

func TestScoreAndCounterSaturation(t *testing.T) {
	e := newTestEngine(t, 10)
	addFixture(e, 1, protocol.Left, protocol.Coord{X: 1, Y: 1}, protocol.Coord{X: 2, Y: 1})
	e.State.Players[0].Score = math.MaxInt32
	e.State.Foods = []protocol.Coord{{X: 0, Y: 1}}
	if err := e.Tick(); err != nil {
		t.Fatal(err)
	}
	if e.State.Players[0].Score != math.MaxInt32 {
		t.Fatal("score overflow")
	}
	e.State.StateOrder = math.MaxInt32
	before := e.Snapshot()
	if err := e.Tick(); err == nil {
		t.Fatal("state counter overflow accepted")
	}
	if !reflect.DeepEqual(before, e.State) {
		t.Fatal("failed tick mutated state")
	}
	e.State.NextPlayerID = math.MaxInt32
	if _, err := e.AddPlayer("p", protocol.Human, protocol.Viewing, protocol.Normal, "", 0); err == nil {
		t.Fatal("reserved MaxInt32 ID issued")
	}
}

func TestSnapshotOwnsItsSlices(t *testing.T) {
	e := newTestEngine(t, 10)
	if _, err := e.AddPlayer("p", protocol.Human, protocol.Playing, protocol.Master, "", 0); err != nil {
		t.Fatal(err)
	}
	s := e.Snapshot()
	s.Players[0].Name = "changed"
	s.Snakes[0].Points[0].X = 1000
	s.Foods[0].X = 1000
	if e.State.Players[0].Name != "p" || e.State.Snakes[0].Points[0].X == 1000 || e.State.Foods[0].X == 1000 {
		t.Fatal("snapshot aliases engine")
	}
}

func TestInitialAndPostJoinFoodRespectMinimum(t *testing.T) {
	e, err := New(protocol.Config{Width: 40, Height: 30, FoodStatic: 10, StateDelayMS: 3000}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.State.Foods) != 10 {
		t.Fatalf("initial food=%d", len(e.State.Foods))
	}
	for i := 0; i < 4; i++ {
		if _, err := e.AddPlayer("p", protocol.Human, protocol.Playing, protocol.Normal, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.State.Foods) != 14 {
		t.Fatalf("food after joins=%d", len(e.State.Foods))
	}
	occupied := e.occupied()
	seen := map[protocol.Coord]bool{}
	for _, f := range e.State.Foods {
		if occupied[f] || seen[f] {
			t.Fatalf("invalid food placement %+v", f)
		}
		seen[f] = true
	}
	for i := int32(1); i <= 4; i++ {
		e.RemovePlayer(i)
	}
	if len(e.State.Foods) != 14 {
		t.Fatal("extra food must stay after leave")
	}
}

func TestSimulationMaintainsPublishableState(t *testing.T) {
	e, err := New(protocol.Config{Width: 12, Height: 10, FoodStatic: 10, StateDelayMS: 100}, 71)
	if err != nil {
		t.Fatal(err)
	}
	for i := int32(0); i < 4; i++ {
		role := protocol.Normal
		if i == 0 {
			role = protocol.Master
		} else if i == 1 {
			role = protocol.Deputy
		}
		// Begin as viewers; every iteration may attempt a spawn, including a
		// crowded field where the 5x5 square may not exist.
		if _, err := e.AddPlayer("p", protocol.Human, protocol.Viewing, role, "127.0.0.1", 20000+i); err != nil {
			t.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(92))
	for tick := 0; tick < 1000; tick++ {
		for _, p := range e.State.Players {
			if p.Status == protocol.Viewing {
				_, _ = e.SetStatus(p.ID, protocol.Playing)
			}
			e.Steer(p.ID, protocol.Direction(1+rng.Intn(4)), int64(tick*10)+int64(p.ID))
		}
		if tick%17 == 0 {
			_, _ = e.SetStatus(3, protocol.Viewing)
		}
		if err := e.Tick(); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		if err := protocol.ValidateState(e.State, e.Config); err != nil {
			t.Fatalf("tick %d invalid snapshot: %v; %+v", tick, err, e.State)
		}
		if _, err := protocol.Marshal(protocol.Message{Kind: protocol.StateMsg, Version: 2, Seq: int64(tick), GameName: "simulation", SenderID: protocol.ID(1), ReceiverID: protocol.ID(2), State: &e.State}); err != nil {
			t.Fatalf("tick %d cannot serialize: %v", tick, err)
		}
		if len(e.State.Foods) < int(e.Config.FoodStatic)+len(e.State.Snakes) {
			t.Fatalf("tick %d insufficient food", tick)
		}
	}
}

func TestRestoreRetainsCountersAndOwnsState(t *testing.T) {
	e := newTestEngine(t, 10)
	if _, err := e.AddPlayer("master", protocol.Human, protocol.Playing, protocol.Master, "127.0.0.1", 9194); err != nil {
		t.Fatal(err)
	}
	e.State.StateOrder = 123
	e.State.NextPlayerID = 99 // includes IDs issued to participants who left.
	e.State.Players[0].Score = 45
	snapshot := e.Snapshot()
	restored, err := Restore(e.Config, snapshot, 2)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Players[0].Score = 900
	snapshot.Snakes[0].Points[0].X = 999
	if restored.State.Players[0].Score != 45 || restored.State.NextPlayerID != 99 || restored.State.StateOrder != 123 {
		t.Fatalf("restore: %+v", restored.State)
	}
	id, err := restored.AddPlayer("viewer", protocol.Human, protocol.Viewing, protocol.Deputy, "127.0.0.1", 9195)
	if err != nil || id != 99 {
		t.Fatalf("inherited ID: %d %v", id, err)
	}
	if err := restored.Tick(); err != nil {
		t.Fatal(err)
	}
	if restored.State.StateOrder != 124 {
		t.Fatal("state_order did not continue")
	}
}

package protocol

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestExampleSnakeAndWraps(t *testing.T) {
	c := Config{10, 10, 1, 100}
	s := testState().Snakes[0]
	want := []Coord{{5, 1}, {6, 1}, {7, 1}, {8, 1}, {8, 2}, {8, 3}, {7, 3}, {6, 3}, {5, 3}, {4, 3}}
	cells, e := ExpandSnake(s, c)
	if e != nil || !reflect.DeepEqual(cells, want) {
		t.Fatalf("example: %v %v", cells, e)
	}
	if got := CompressSnake(s.PlayerID, cells, s.HeadDirection, c); !reflect.DeepEqual(got, s) {
		t.Fatalf("compress: %v", got)
	}
	s = Snake{PlayerID: 1, HeadDirection: Right, Points: []Coord{{1, 5}, {-21, 0}}}
	cells, e = ExpandSnake(s, c)
	if e != nil || len(cells) != 22 || cells[21] != (Coord{0, 5}) {
		t.Fatalf("multiple wraps: %v %v", cells, e)
	}
	if got := CompressSnake(1, cells, Right, c); !reflect.DeepEqual(got, s) {
		t.Fatalf("long segment became shortest path: %v", got)
	}
}
func TestSnakeRejectsUnboundedAndInvalidOffsets(t *testing.T) {
	c := DefaultConfig()
	for _, points := range [][]Coord{{{0, 0}}, {{0, 0}, {0, 0}}, {{0, 0}, {1, 1}}, {{0, 0}, {math.MinInt32, 0}}, {{0, 0}, {32, 0}}, {{-1, 0}, {1, 0}}} {
		if _, e := ExpandSnake(Snake{Points: points, HeadDirection: Up}, c); e == nil {
			t.Errorf("accepted %v", points)
		}
	}
}
func TestValidateStateAndLimits(t *testing.T) {
	c := Config{10, 10, 1, 100}
	s := testState()
	if e := ValidateState(s, c); e != nil {
		t.Fatal(e)
	}
	cases := []func(*State){func(s *State) { s.NextPlayerID = 1 }, func(s *State) { s.Players[0].Score = -1 }, func(s *State) { s.Players[0].Name = strings.Repeat("я", 13) }, func(s *State) { s.Players[0].IP = "127.000.0.1"; s.Players[0].Port = 10 }, func(s *State) { s.Players[0].IP = "::ffff:127.0.0.1"; s.Players[0].Port = 10 }, func(s *State) { s.Players[0].Status = Viewing }, func(s *State) { s.Foods = append(s.Foods, s.Foods[0]) }, func(s *State) { s.Foods = append(s.Foods, Coord{5, 1}) }, func(s *State) { s.Snakes[0].HeadDirection = Right }, func(s *State) { s.Snakes[0].Points = []Coord{{0, 0}, {10, 0}} }}
	for i, mutate := range cases {
		s := testState()
		mutate(&s)
		if e := ValidateState(s, c); e == nil {
			t.Errorf("invalid case %d accepted", i)
		}
	}
}

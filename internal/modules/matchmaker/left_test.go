package matchmaker

import "testing"

// TestFilterActivePoolDropsLeftPlayers proves a player marked as already
// left never reaches the draw, while everyone else keeps their order.
func TestFilterActivePoolDropsLeftPlayers(t *testing.T) {
	pool := []poolPlayer{
		{ID: "a", Name: "A"}, {ID: "b", Name: "B"}, {ID: "c", Name: "C"},
		{ID: "d", Name: "D"}, {ID: "e", Name: "E"},
	}

	got := filterActivePool(pool, map[string]bool{"b": true, "e": true})
	want := []string{"a", "c", "d"}
	if len(got) != len(want) {
		t.Fatalf("expected %d active players, got %d", len(want), len(got))
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Errorf("position %d: expected %s, got %s", i, id, got[i].ID)
		}
	}
}

// TestFilterActivePoolNoLeftUntouched proves events without any departure
// marker keep the exact pool they had before.
func TestFilterActivePoolNoLeftUntouched(t *testing.T) {
	pool := []poolPlayer{{ID: "a"}, {ID: "b"}}

	if got := filterActivePool(pool, nil); len(got) != 2 {
		t.Fatalf("expected the pool untouched, got %d players", len(got))
	}
}

// TestValidateDrawRejectsLeftPlayer proves a pasted/AI draw that still lists
// a departed player is rejected: the validator resolves against the active
// pool, so the left player's ID is simply not in it.
func TestValidateDrawRejectsLeftPlayer(t *testing.T) {
	s := &Service{}
	pool := []poolPlayer{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	v := &genValidator{
		pool: pool, seen: map[string]bool{}, softSeen: map[string]bool{},
		rest: map[string]bool{}, coverageN: 4, wavesPerRound: 3,
		playedCounts: map[string]int{}, borrowAllow: map[string]bool{},
	}

	_, err := s.validateDraw(v, []aiMatchup{
		{Team1: []string{"a", "b"}, Team2: []string{"c", "gone"}},
	}, 0, false)
	if err == nil {
		t.Fatal("expected a draw naming a departed player to be rejected")
	}
}

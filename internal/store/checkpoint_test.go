package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func testCheckpoints(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	const player = "checkpoint-test"
	if err := s.IssueTicket(ctx, player, hash("checkpoint-ticket"), time.Minute); err != nil {
		t.Fatal(err)
	}
	hero, err := s.CreateCharacter(ctx, player, NewCharacter{
		Region: "sg", Name: "CheckHero", MapID: "MAP_001", ClassID: "HERO_001", Slots: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := WorldOwner{player, hero.ID, "sg"}
	open := func() WorldState {
		t.Helper()
		w, err := s.OpenWorld(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	conflict := func(o WorldOwner, cp WorldCheckpoint) {
		t.Helper()
		if _, err := s.CheckpointWorld(ctx, o, cp); !errors.Is(err, ErrWorldConflict) {
			t.Fatalf("expected world conflict, got %v", err)
		}
	}
	save := func(cp WorldCheckpoint, want int64) {
		t.Helper()
		rev, err := s.CheckpointWorld(ctx, owner, cp)
		if err != nil || rev != want {
			t.Errorf("checkpoint rev=%d want %d, err=%v", rev, want, err)
		}
	}
	state := open()
	state.Save = `{"position":40}`
	state.Level = 4
	state.MapID = "MAP_002"
	first := WorldCheckpoint{WorldState: state, GameplayRevision: 40}
	conflict(WorldOwner{"other", hero.ID, "sg"}, first)
	conflict(WorldOwner{player, hero.ID, "eu"}, first)
	invalid := first
	invalid.GameplayRevision = 0
	conflict(owner, invalid)

	// Semua pengulangan yang identik harus mendapat versi yang sama.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); save(first, 2) }()
	}
	wg.Wait()
	for _, change := range []func(*WorldCheckpoint){
		func(c *WorldCheckpoint) { c.Save = "{}" },
		func(c *WorldCheckpoint) { c.Level++ },
		func(c *WorldCheckpoint) { c.MapID = "MAP_003" },
		func(c *WorldCheckpoint) { c.GameplayRevision++ },
	} {
		other := first
		change(&other)
		conflict(owner, other)
	}
	second := first
	second.Revision = 2
	conflict(owner, second)
	second.GameplayRevision = 39
	conflict(owner, second)
	if _, err := s.SaveWorld(ctx, owner, second.WorldState); !errors.Is(err, ErrWorldConflict) {
		t.Fatal("legacy writer bypassed checkpoint ordering", err)
	}
	second.GameplayRevision = 70
	second.Save = `{"position":70}`
	save(second, 3)
	conflict(owner, first)
	recovered := open()
	if recovered.Revision != 4 || recovered.Save != second.Save || recovered.MapID != second.MapID || recovered.Level != second.Level {
		t.Fatalf("unexpected recovery: %+v", recovered)
	}
	conflict(owner, second)
	late := second
	late.Revision = 3
	late.GameplayRevision = 71
	conflict(owner, late)
	next := WorldCheckpoint{WorldState: recovered, GameplayRevision: 1}
	save(next, 5)
	legacy := open()
	if rev, err := s.SaveWorld(ctx, owner, legacy); err != nil || rev != 7 {
		t.Fatalf("legacy reconnect rev=%d err=%v", rev, err)
	}
	next.WorldState = open()
	if err := s.DeleteCharacter(ctx, player, hero.ID); err != nil {
		t.Fatal(err)
	}
	conflict(owner, next)
}

package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testWorld(t *testing.T, s Store) {
	t.Helper()
	t.Run("checkpoints", func(t *testing.T) { testCheckpoints(t, s) })
	ctx := context.Background()
	const player = "server-world-test"
	if err := s.IssueTicket(ctx, player, hash("world-test"), time.Minute); err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateCharacter(ctx, player, NewCharacter{Region: "sg", Name: "WorldCheck", MapID: "MAP_001", ClassID: "HERO_001", Slots: 2})
	if err != nil {
		t.Fatal(err)
	}
	o := WorldOwner{player, c.ID, "sg"}
	w, err := s.OpenWorld(ctx, o)
	if err != nil || w.Save != "" || w.Revision != 1 {
		t.Fatal(w, err)
	}
	w.Save = `{"format":1}`
	w.Level = 3
	w.MapID = "MAP_002"
	for _, other := range []WorldOwner{{"other", c.ID, "sg"}, {player, c.ID, "eu"}} {
		if _, err = s.OpenWorld(ctx, other); !errors.Is(err, ErrNoCharacter) {
			t.Fatal(err)
		}
		if _, err = s.SaveWorld(ctx, other, w); !errors.Is(err, ErrWorldConflict) {
			t.Fatal(err)
		}
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := s.SaveWorld(ctx, o, w); e == nil {
				ok.Add(1)
			} else if !errors.Is(e, ErrWorldConflict) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatal("duplicate save", ok.Load())
	}
	loaded, err := s.OpenWorld(ctx, o)
	if err != nil || loaded.Save != w.Save || loaded.MapID != w.MapID || loaded.Level != 3 || loaded.Revision != 3 {
		t.Fatal(loaded, err)
	}
	w.Revision = 2
	if _, err = s.SaveWorld(ctx, o, w); !errors.Is(err, ErrWorldConflict) {
		t.Fatal("old connection", err)
	}
	if err = s.DeleteCharacter(ctx, player, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveWorld(ctx, o, loaded); !errors.Is(err, ErrWorldConflict) {
		t.Fatal(err)
	}
}

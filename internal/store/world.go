package store

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
)

type WorldOwner struct {
	PlayerID    string `json:"player_id"`
	CharacterID string `json:"character_id"`
	Region      string `json:"region"`
}
type WorldState struct {
	Revision int64  `json:"revision"`
	Save     string `json:"save"`
	Level    int    `json:"level"`
	MapID    string `json:"map_id"`
}

var ErrWorldConflict = errors.New("stale or missing character world")

func (m *Memory) OpenWorld(_ context.Context, o WorldOwner) (WorldState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.characters[o.PlayerID] {
		c := &m.characters[o.PlayerID][i]
		if c.ID != o.CharacterID || c.region != o.Region {
			continue
		}
		c.played = m.Now()
		c.world.Revision++
		c.gameplayRevision = 0
		c.world.Level, c.world.MapID = c.Level, c.MapID
		return c.world, nil
	}
	return WorldState{}, ErrNoCharacter
}
func (m *Memory) SaveWorld(_ context.Context, o WorldOwner, w WorldState) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.characters[o.PlayerID] {
		c := &m.characters[o.PlayerID][i]
		if c.ID == o.CharacterID && c.region == o.Region && w.Revision > 0 && c.world.Revision == w.Revision && c.gameplayRevision == 0 {
			w.Revision++
			c.world = w
			c.Level, c.MapID = w.Level, w.MapID
			return w.Revision, nil
		}
	}
	return 0, ErrWorldConflict
}

func (p *Postgres) OpenWorld(ctx context.Context, o WorldOwner) (WorldState, error) {
	var w WorldState
	err := p.pool.QueryRow(ctx, `UPDATE characters SET world_revision=world_revision+1,world_gameplay_revision=0,last_played_at=now()
 WHERE id=$1::text::uuid AND player_id=$2 AND region_id=$3 AND deleted_at IS NULL
 RETURNING world_revision,world_save,level,map_id`, o.CharacterID, o.PlayerID, o.Region).Scan(&w.Revision, &w.Save, &w.Level, &w.MapID)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorldState{}, ErrNoCharacter
	}
	return w, err
}
func (p *Postgres) SaveWorld(ctx context.Context, o WorldOwner, w WorldState) (int64, error) {
	var rev int64
	err := p.pool.QueryRow(ctx, `UPDATE characters SET world_save=$5,level=$6,map_id=$7,world_revision=world_revision+1
 WHERE id=$1::text::uuid AND player_id=$2 AND region_id=$3 AND deleted_at IS NULL AND world_revision=$4 AND world_revision>0 AND world_gameplay_revision=0
 RETURNING world_revision`, o.CharacterID, o.PlayerID, o.Region, w.Revision, w.Save, w.Level, w.MapID).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrWorldConflict
	}
	return rev, err
}

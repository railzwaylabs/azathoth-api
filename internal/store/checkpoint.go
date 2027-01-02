package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// WorldCheckpoint memuat snapshot lengkap. Revision adalah versi penyimpanan
// terakhir yang dikonfirmasi API. GameplayRevision boleh melompati banyak aksi.
type WorldCheckpoint struct {
	WorldState
	GameplayRevision int64 `json:"gameplay_revision"`
}

func (m *Memory) CheckpointWorld(_ context.Context, o WorldOwner, cp WorldCheckpoint) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.characters[o.PlayerID] {
		c := &m.characters[o.PlayerID][i]
		if c.ID != o.CharacterID || c.region != o.Region || cp.Revision <= 0 || cp.GameplayRevision <= 0 {
			continue
		}
		if c.world.Revision == cp.Revision && cp.GameplayRevision > c.gameplayRevision {
			cp.Revision++
			c.world = cp.WorldState
			c.gameplayRevision = cp.GameplayRevision
			c.Level, c.MapID = cp.Level, cp.MapID
			return c.world.Revision, nil
		}
		// Respons pertama bisa hilang. Hanya ulangi sukses untuk isi yang identik.
		if c.world.Revision-1 == cp.Revision && c.gameplayRevision == cp.GameplayRevision &&
			c.world.Save == cp.Save && c.Level == cp.Level && c.MapID == cp.MapID {
			return c.world.Revision, nil
		}
		break
	}
	return 0, ErrWorldConflict
}

func (p *Postgres) CheckpointWorld(ctx context.Context, o WorldOwner, cp WorldCheckpoint) (int64, error) {
	if cp.Revision <= 0 || cp.GameplayRevision <= 0 {
		return 0, ErrWorldConflict
	}
	args := []any{o.CharacterID, o.PlayerID, o.Region, cp.Revision, cp.GameplayRevision, cp.Save, cp.Level, cp.MapID}
	var rev int64
	err := p.pool.QueryRow(ctx, `UPDATE characters
 SET world_save=$6, level=$7, map_id=$8, world_gameplay_revision=$5, world_revision=world_revision+1
 WHERE id=$1::text::uuid AND player_id=$2 AND region_id=$3 AND deleted_at IS NULL
 AND world_revision=$4 AND world_gameplay_revision < $5
 RETURNING world_revision`, args...).Scan(&rev)
	if !errors.Is(err, pgx.ErrNoRows) {
		return rev, err
	}

	// Baca ulang sesudah UPDATE agar retry paralel melihat commit pemenang.
	// Jangan menulis ulang baris atau menaikkan versi untuk retry identik.
	err = p.pool.QueryRow(ctx, `SELECT world_revision FROM characters
 WHERE id=$1::text::uuid AND player_id=$2 AND region_id=$3 AND deleted_at IS NULL
 AND world_revision-1=$4 AND world_gameplay_revision=$5 AND world_save=$6 AND level=$7 AND map_id=$8`,
		args...).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrWorldConflict
	}
	return rev, err
}

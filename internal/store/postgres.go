package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Postgres struct{ pool *pgxpool.Pool }

// OpenPostgres menyambung lalu menjalankan migrasi yang belum pernah jalan.
func OpenPostgres(ctx context.Context, url string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrasi: %w", err)
	}
	return &Postgres{pool}, nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Dua instance API yang menyala bersamaan mengantre di sini, bukan menjalankan migrasi dua kali.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727001)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		files, err := fs.Glob(migrations, "migrations/*.sql") // sudah terurut menurut nama
		if err != nil {
			return err
		}
		for _, file := range files {
			tag, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1) ON CONFLICT DO NOTHING`, file)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			sql, err := migrations.ReadFile(file)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		}
		return nil
	})
}

func (p *Postgres) IssueTicket(ctx context.Context, playerID string, hash [32]byte, ttl time.Duration) error {
	banned := false
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Upsert ini juga mengunci baris pemain, jadi dua login bersamaan dari akun yang sama berjalan bergantian.
		err := tx.QueryRow(ctx, `
			INSERT INTO players (id) VALUES ($1)
			ON CONFLICT (id) DO UPDATE SET last_login_at = now()
			RETURNING coalesce(banned_until > now(), false)`, playerID).Scan(&banned)
		if err != nil {
			return err
		}
		if banned {
			_, err = tx.Exec(ctx, `DELETE FROM login_tickets WHERE player_id = $1`, playerID)
			return err
		}
		// Waktu dihitung jam database, supaya jam beberapa instance API yang berbeda tidak berpengaruh.
		_, err = tx.Exec(ctx, `
			INSERT INTO login_tickets (player_id, ticket_hash, expires_at)
			VALUES ($1, $2, now() + $3 * interval '1 millisecond')
			ON CONFLICT (player_id) DO UPDATE
			SET ticket_hash = excluded.ticket_hash, expires_at = excluded.expires_at`,
			playerID, hash[:], ttl.Milliseconds())
		return err
	})
	if err == nil && banned {
		return ErrBanned
	}
	return err
}

func (p *Postgres) RedeemTicket(ctx context.Context, hash [32]byte, region string) (string, []Character, error) {
	var playerID string
	var characters []Character
	banned := false

	// Satu transaksi: kalau membaca karakter gagal, tiketnya tidak ikut hangus.
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// DELETE ... RETURNING bersifat atomik, jadi tiket yang sama tidak bisa dipakai dua kali.
		err := tx.QueryRow(ctx, `
			DELETE FROM login_tickets t USING players p
			WHERE t.ticket_hash = $1 AND t.expires_at > now() AND p.id = t.player_id
			RETURNING p.id, coalesce(p.banned_until > now(), false)`, hash[:]).Scan(&playerID, &banned)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTicketInvalid
		}
		if err != nil || banned {
			return err
		}

		characters, err = charactersOf(ctx, tx, playerID, region)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	if banned {
		return "", nil, ErrBanned
	}
	return playerID, characters, nil
}

// charactersOf tidak pernah mengembalikan nil, supaya JSON-nya [] dan bukan null.
func charactersOf(ctx context.Context, tx pgx.Tx, playerID, region string) ([]Character, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, name, class_id, level, map_id
		FROM characters WHERE player_id = $1 AND region_id = $2 AND deleted_at IS NULL
		ORDER BY created_at, id`, playerID, region)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]Character{}, rows, pgx.RowToStructByPos[Character])
}

func (p *Postgres) CreateCharacter(ctx context.Context, playerID string, c NewCharacter) (Character, error) {
	var made Character
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Mengunci baris pemain: permintaan kedua dari akun yang sama menunggu, lalu ikut menghitung karakter pertama.
		var id string
		err := tx.QueryRow(ctx, `SELECT id FROM players WHERE id = $1 FOR UPDATE`, playerID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownPlayer
		}
		if err != nil {
			return err
		}

		own, err := charactersOf(ctx, tx, playerID, c.Region)
		if err != nil {
			return err
		}
		var done bool
		if made, done, err = checkSlots(own, c); done || err != nil {
			return err
		}

		return tx.QueryRow(ctx, `
			INSERT INTO characters (player_id, region_id, name, class_id, map_id) VALUES ($1, $2, $3, $4, $5)
			RETURNING id::text, name, class_id, level, map_id`, playerID, c.Region, c.Name, c.ClassID, c.MapID).
			Scan(&made.ID, &made.Name, &made.ClassID, &made.Level, &made.MapID)
	})
	// Nama dijaga index unik di database, bukan diperiksa dulu: dua pemain bisa memilih nama yang sama bersamaan.
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.ConstraintName == "characters_name_key" {
		return Character{}, ErrNameTaken
	}
	if err != nil {
		return Character{}, err
	}
	return made, nil
}

func (p *Postgres) Regions(ctx context.Context, playerID string) ([]RegionSummary, error) {
	banned := false
	err := p.pool.QueryRow(ctx, `SELECT coalesce(banned_until > now(), false) FROM players WHERE id = $1`, playerID).Scan(&banned)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if banned {
		return nil, ErrBanned
	}
	rows, err := p.pool.Query(ctx, `
		SELECT region_id, count(*)::int, coalesce(max(last_played_at), 'epoch')
		FROM characters WHERE player_id = $1 AND deleted_at IS NULL
		GROUP BY region_id ORDER BY 3 DESC, 1`, playerID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]RegionSummary{}, rows, pgx.RowToStructByPos[RegionSummary])
}

func (p *Postgres) EnterWorld(ctx context.Context, playerID, characterID, region string) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE characters SET last_played_at = now()
		WHERE id = $2::text::uuid AND player_id = $1 AND region_id = $3 AND deleted_at IS NULL`, playerID, characterID, region)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNoCharacter
	}
	return err
}

func (p *Postgres) DeleteCharacter(ctx context.Context, playerID, characterID string) error {
	// Barisnya tetap ada, jadi karakter yang terhapus tidak sengaja masih bisa dikembalikan admin.
	tag, err := p.pool.Exec(ctx, `
		UPDATE characters SET deleted_at = coalesce(deleted_at, now())
		WHERE id = $2::text::uuid AND player_id = $1`, playerID, characterID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNoCharacter
	}
	return err
}

func (p *Postgres) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }
func (p *Postgres) Close()                         { p.pool.Close() }

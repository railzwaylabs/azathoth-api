package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// lockIdentities membuat semua urusan pada akun yang sama mengantre sampai transaksi selesai, termasuk akun yang
// barisnya belum ada. Urutannya selalu sama, jadi dua permintaan tidak bisa saling menunggu.
func lockIdentities(ctx context.Context, tx pgx.Tx, who ...Identity) error {
	keys := make([]string, 0, len(who))
	for _, i := range who {
		keys = append(keys, i.key())
	}
	slices.Sort(keys)
	for _, key := range slices.Compact(keys) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 727003))`, key); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) Login(ctx context.Context, who Identity, s NewSession, create bool) (playerID string, created bool, err error) {
	banned := false
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := lockIdentities(ctx, tx, who); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			UPDATE player_identities SET last_used_at = now(),
				display_name = coalesce(nullif($3, ''), display_name), avatar_url = coalesce(nullif($4, ''), avatar_url)
			WHERE provider = $1 AND external_id = $2
			RETURNING coalesce(last_player_id, player_id)`, who.Provider, who.ExternalID, who.Name, who.Avatar).Scan(&playerID)
		if errors.Is(err, pgx.ErrNoRows) {
			if !create {
				return ErrUnknownIdentity
			}
			created = true
			if playerID, err = insertPlayer(ctx, tx); err == nil {
				err = insertIdentity(ctx, tx, who, playerID)
			}
		}
		if err != nil {
			return err
		}

		if err := touchPlayer(ctx, tx, playerID, s.Platform, s.AppVersion, &banned); err != nil {
			return err
		}
		if banned {
			_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE player_id = $1`, playerID)
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO sessions (session_hash, player_id, provider, external_id, platform, app_version, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, now() + $7 * interval '1 millisecond')`,
			s.Hash[:], playerID, who.Provider, who.ExternalID, s.Platform, s.AppVersion, s.TTL.Milliseconds()); err != nil {
			return err
		}
		return pruneSessions(ctx, tx, playerID, s.Hash)
	})
	if err != nil {
		return "", false, err
	}
	if banned {
		return "", false, ErrBanned
	}
	return playerID, created, nil
}

func insertPlayer(ctx context.Context, tx pgx.Tx) (string, error) {
	for range 20 {
		id := newPlayerID()
		tag, err := tx.Exec(ctx, `INSERT INTO players (id) VALUES ($1) ON CONFLICT DO NOTHING`, id)
		if err != nil || tag.RowsAffected() == 1 {
			return id, err
		}
	}
	return "", errors.New("tidak menemukan PlayerId yang kosong")
}

func insertIdentity(ctx context.Context, tx pgx.Tx, who Identity, playerID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO player_identities (provider, external_id, player_id, display_name, avatar_url)
		VALUES ($1, $2, $3, nullif($4, ''), nullif($5, ''))`, who.Provider, who.ExternalID, playerID, who.Name, who.Avatar)
	return err
}

// touchPlayer mengunci baris pemain, mencatat perangkatnya, dan membaca blokirnya.
func touchPlayer(ctx context.Context, tx pgx.Tx, playerID, platform, version string, banned *bool) error {
	return tx.QueryRow(ctx, `
		UPDATE players SET last_login_at = now(), platform = $2, app_version = $3 WHERE id = $1
		RETURNING coalesce(banned_until > now(), false)`, playerID, platform, version).Scan(banned)
}

func pruneSessions(ctx context.Context, tx pgx.Tx, playerID string, keep [32]byte) error {
	// Sesi yang sedang dikunci permintaan lain dilewati, supaya dua perpindahan akun tidak saling menunggu.
	_, err := tx.Exec(ctx, `
		DELETE FROM sessions WHERE session_hash IN (
			SELECT session_hash FROM sessions WHERE player_id = $1 AND (expires_at <= now() OR session_hash NOT IN (
				SELECT session_hash FROM sessions WHERE player_id = $1
				ORDER BY (session_hash = $2) DESC, last_used_at DESC LIMIT $3))
			FOR UPDATE SKIP LOCKED)`, playerID, keep[:], maxSessions)
	return err
}

func (p *Postgres) Session(ctx context.Context, hash [32]byte, ttl time.Duration) (string, error) {
	var playerID string
	banned := false
	err := p.pool.QueryRow(ctx, `
		UPDATE sessions s SET last_used_at = now(), expires_at = now() + $2 * interval '1 millisecond'
		FROM players p WHERE s.session_hash = $1 AND s.expires_at > now() AND p.id = s.player_id
		RETURNING p.id, coalesce(p.banned_until > now(), false)`, hash[:], ttl.Milliseconds()).Scan(&playerID, &banned)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", ErrSessionInvalid
	case err != nil:
		return "", err
	case banned:
		return "", ErrBanned
	}
	return playerID, nil
}

func (p *Postgres) Links(ctx context.Context, playerID string) ([]AccountLink, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT provider, coalesce(display_name, ''), coalesce(avatar_url, '')
		FROM player_identities WHERE player_id = $1 AND provider <> 'guest' ORDER BY linked_at, provider, external_id`, playerID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]AccountLink{}, rows, pgx.RowToStructByPos[AccountLink])
}

func (p *Postgres) Link(ctx context.Context, hash [32]byte, who Identity, switchTo string) (LinkResult, error) {
	var result LinkResult
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var device Identity
		var current, platform, version string
		read := func(suffix string) error {
			err := tx.QueryRow(ctx, `SELECT player_id, provider, external_id, platform, app_version FROM sessions
				WHERE session_hash = $1 AND expires_at > now()`+suffix, hash[:]).
				Scan(&current, &device.Provider, &device.ExternalID, &platform, &version)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrSessionInvalid
			}
			return err
		}
		// Urutannya selalu: sesi, lalu akun, lalu baris tabel. Hanya fungsi ini yang mengganti akun sebuah sesi, jadi
		// selama sesinya terkunci akun yang dibaca di sini tidak bisa berubah. Dibaca ulang karena sesinya masih bisa
		// dihapus (blokir, perangkat keenam) selagi menunggu kunci akun.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727004, hashtext(encode($1::bytea, 'hex')))`, hash[:]); err != nil {
			return err
		}
		if err := read(""); err != nil {
			return err
		}
		if err := lockIdentities(ctx, tx, who, device); err != nil {
			return err
		}
		if err := read(" FOR UPDATE"); err != nil {
			return err
		}

		banned := false
		if err := tx.QueryRow(ctx, `SELECT coalesce(banned_until > now(), false) FROM players WHERE id = $1`, current).Scan(&banned); err != nil {
			return err
		}
		if banned {
			return ErrBanned
		}

		var owner string
		err := tx.QueryRow(ctx, `SELECT player_id FROM player_identities WHERE provider = $1 AND external_id = $2`,
			who.Provider, who.ExternalID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			owner, err = current, insertIdentity(ctx, tx, who, current)
		}
		if err != nil {
			return err
		}
		result.PlayerID = owner

		if owner != current {
			if switchTo != owner {
				if result.Current, err = summaryOf(ctx, tx, current); err == nil {
					result.Other, err = summaryOf(ctx, tx, owner)
				}
				if err != nil {
					return err
				}
				return ErrLinkedToOther
			}
			if err := touchPlayer(ctx, tx, owner, platform, version, &banned); err != nil {
				return err
			}
			if banned {
				return ErrOtherAccountBanned
			}
			if _, err := tx.Exec(ctx, `UPDATE sessions SET player_id = $2, last_used_at = now() WHERE session_hash = $1`, hash[:], owner); err != nil {
				return err
			}
			// Perangkat ini mulai sekarang membuka pemain tujuan, juga setelah game dipasang ulang.
			if err := openWith(ctx, tx, device, owner); err != nil {
				return err
			}
			if err := pruneSessions(ctx, tx, owner, hash); err != nil {
				return err
			}
			result.Switched = true
		}

		if !who.onDevice() {
			return nil
		}
		// Akun platform baru saja terbukti ada di perangkat ini, jadi mulai sekarang dipakai untuk login.
		if err := openWith(ctx, tx, who, owner); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET provider = $2, external_id = $3 WHERE session_hash = $1`,
			hash[:], who.Provider, who.ExternalID); err != nil {
			return err
		}
		if device.Provider == ProviderGuest && who.Provider != ProviderGuest && !result.Switched {
			// Tamu sudah naik menjadi akun tetap. Kunci tamunya tidak boleh tertinggal sebagai pintu kedua.
			_, err = tx.Exec(ctx, `DELETE FROM player_identities WHERE provider = $1 AND external_id = $2 AND player_id = $3`,
				device.Provider, device.ExternalID, owner)
		}
		return err
	})
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.ConstraintName == "player_identities_one_unity" {
		return LinkResult{}, ErrAlreadyLinked
	}
	if err != nil && !errors.Is(err, ErrLinkedToOther) {
		return LinkResult{}, err
	}
	return result, err
}

// openWith mencatat pemain mana yang dibuka lewat akun ini. NULL berarti pemiliknya sendiri.
func openWith(ctx context.Context, tx pgx.Tx, who Identity, playerID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE player_identities SET last_player_id = nullif($3, player_id), last_used_at = now(),
			display_name = coalesce(nullif($4, ''), display_name), avatar_url = coalesce(nullif($5, ''), avatar_url)
		WHERE provider = $1 AND external_id = $2`, who.Provider, who.ExternalID, playerID, who.Name, who.Avatar)
	return err
}

func summaryOf(ctx context.Context, tx pgx.Tx, playerID string) (AccountSummary, error) {
	rows, err := tx.Query(ctx, `
		SELECT name, class_id, region_id FROM characters WHERE player_id = $1 AND deleted_at IS NULL
		ORDER BY last_played_at DESC NULLS LAST, created_at, id LIMIT 20`, playerID)
	if err != nil {
		return AccountSummary{}, err
	}
	characters, err := pgx.AppendRows([]CharacterName{}, rows, pgx.RowToStructByPos[CharacterName])
	return AccountSummary{playerID, characters}, err
}

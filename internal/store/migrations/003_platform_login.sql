-- Login lewat akun platform. PlayerId sekarang dibuat API ini, bukan lagi oleh Unity Authentication.
ALTER TABLE players ADD COLUMN platform text;      -- perangkat terakhir: android, ios, editor
ALTER TABLE players ADD COLUMN app_version text;

-- Akun di luar game yang membuka seorang pemain. Satu pemain boleh punya beberapa.
CREATE TABLE player_identities (
    provider       text NOT NULL,       -- google_play_games, apple_game_center, unity, guest
    external_id    text NOT NULL,       -- ID di penyedia itu; untuk guest: SHA-256 dari kunci tamu
    player_id      text NOT NULL REFERENCES players (id) ON DELETE CASCADE,  -- pemiliknya, tidak pernah berganti
    -- Pemain yang terakhir dibuka lewat akun ini, kalau berbeda dari pemiliknya. Terisi setelah pemain pindah
    -- akun lewat Akun Unity, supaya HP itu langsung membuka akun yang sama walau game dipasang ulang.
    last_player_id text REFERENCES players (id) ON DELETE SET NULL,
    display_name   text,
    avatar_url     text,
    linked_at      timestamptz NOT NULL DEFAULT now(),
    last_used_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, external_id)
);
CREATE INDEX player_identities_player_id_idx ON player_identities (player_id);
-- Akun Unity adalah kunci antar platform, jadi satu pemain hanya punya satu.
CREATE UNIQUE INDEX player_identities_one_unity ON player_identities (player_id) WHERE provider = 'unity';

-- Satu baris per perangkat.
CREATE TABLE sessions (
    session_hash bytea PRIMARY KEY,     -- SHA-256; session_id aslinya tidak pernah disimpan
    player_id    text NOT NULL REFERENCES players (id) ON DELETE CASCADE,
    provider     text NOT NULL,         -- akun platform yang dipakai perangkat ini
    external_id  text NOT NULL,
    platform     text NOT NULL,
    app_version  text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    FOREIGN KEY (provider, external_id) REFERENCES player_identities (provider, external_id) ON DELETE CASCADE
);
CREATE INDEX sessions_player_id_idx ON sessions (player_id);
CREATE INDEX sessions_identity_idx ON sessions (provider, external_id);

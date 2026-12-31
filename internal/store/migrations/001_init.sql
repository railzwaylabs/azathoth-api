-- Pemain. id = PlayerId dari Unity Authentication, jadi tidak perlu tabel pemetaan akun.
CREATE TABLE players (
    id            text PRIMARY KEY,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz NOT NULL DEFAULT now(),
    banned_until  timestamptz,          -- 'infinity' = permanen
    ban_reason    text
);

-- Primary key di player_id membuat satu pemain paling banyak punya satu tiket aktif,
-- dan tabel ini tidak bisa membengkak walau tombol login ditekan terus.
CREATE TABLE login_tickets (
    player_id   text PRIMARY KEY REFERENCES players (id) ON DELETE CASCADE,
    ticket_hash bytea NOT NULL UNIQUE,  -- SHA-256; tiket aslinya tidak pernah disimpan
    expires_at  timestamptz NOT NULL
);

CREATE TABLE characters (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    player_id  text NOT NULL REFERENCES players (id),
    name       text NOT NULL,
    class_id   text NOT NULL,           -- ID ScriptableObject hero
    level      integer NOT NULL DEFAULT 1 CHECK (level >= 1),
    map_id     text NOT NULL,           -- ID ScriptableObject peta
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX characters_player_id_idx ON characters (player_id);
CREATE UNIQUE INDEX characters_name_key ON characters (lower(name));  -- "Kael" dan "kael" dianggap sama

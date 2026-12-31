-- Beberapa karakter per pemain. Setiap karakter terikat ke satu region; karakter yang sudah ada dibuat di server
-- pertama, yaitu Singapore. Sesudah ini game server selalu mengirim region-nya, jadi tidak ada nilai bawaan.
ALTER TABLE characters ADD COLUMN region_id text NOT NULL DEFAULT 'sg';
ALTER TABLE characters ALTER COLUMN region_id DROP DEFAULT;
ALTER TABLE characters ADD COLUMN last_played_at timestamptz;

-- Karakter yang dihapus tetap disimpan supaya admin masih bisa mengembalikannya; namanya langsung bebas dipakai.
ALTER TABLE characters ADD COLUMN deleted_at timestamptz;

DROP INDEX characters_name_key;
CREATE UNIQUE INDEX characters_name_key ON characters (lower(name)) WHERE deleted_at IS NULL;

DROP INDEX characters_player_id_idx;
CREATE INDEX characters_player_id_idx ON characters (player_id, region_id) WHERE deleted_at IS NULL;

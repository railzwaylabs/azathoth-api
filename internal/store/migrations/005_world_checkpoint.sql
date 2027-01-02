-- Urutan aksi FishNet sejak open terakhir. Nol berarti belum ada checkpoint.
ALTER TABLE characters
    ADD COLUMN world_gameplay_revision bigint NOT NULL DEFAULT 0
    CHECK (world_gameplay_revision >= 0);

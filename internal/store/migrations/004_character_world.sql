-- The revision is also the session fence. Opening a character invalidates older writers.
ALTER TABLE characters
    ADD COLUMN world_revision bigint NOT NULL DEFAULT 0 CHECK (world_revision >= 0),
    ADD COLUMN world_save text NOT NULL DEFAULT '' CHECK (octet_length(world_save) <= 1048576);

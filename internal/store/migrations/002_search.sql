ALTER TABLE chunks ADD COLUMN section TEXT NOT NULL DEFAULT '';
ALTER TABLE chunks ADD COLUMN page INTEGER NOT NULL DEFAULT 0;
ALTER TABLE chunks ADD COLUMN input_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE chunks ADD COLUMN overlap INTEGER NOT NULL DEFAULT 0;
CREATE INDEX chunks_position ON chunks(document_id,chunk_index);
CREATE TABLE index_config(model TEXT NOT NULL, dimensions INTEGER NOT NULL);
PRAGMA user_version=2;

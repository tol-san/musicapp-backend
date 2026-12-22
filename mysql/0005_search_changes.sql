-- +goose NO TRANSACTION
-- +goose Up
-- One pending row per document, including deleted records. The revision
-- protects changes committed while a previous version is being indexed.
CREATE TABLE IF NOT EXISTS search_changes (
  kind ENUM('tracks','artists','albums') NOT NULL,
  entity_id BIGINT NOT NULL,
  revision BIGINT NOT NULL DEFAULT 1,
  queued_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (kind,entity_id),
  INDEX pending (queued_at,kind,entity_id)
);

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS search_track_insert AFTER INSERT ON tracks FOR EACH ROW
BEGIN
  INSERT INTO search_changes(kind,entity_id) VALUES ('tracks',NEW.id) ON DUPLICATE KEY UPDATE revision=revision+1;
  IF NEW.album_id IS NOT NULL THEN
    INSERT INTO search_changes(kind,entity_id) VALUES ('albums',NEW.album_id) ON DUPLICATE KEY UPDATE revision=revision+1;
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS search_track_update AFTER UPDATE ON tracks FOR EACH ROW
BEGIN
  INSERT INTO search_changes(kind,entity_id) VALUES ('tracks',NEW.id) ON DUPLICATE KEY UPDATE revision=revision+1;
  IF NEW.album_id IS NOT NULL THEN
    INSERT INTO search_changes(kind,entity_id) VALUES ('albums',NEW.album_id) ON DUPLICATE KEY UPDATE revision=revision+1;
  END IF;
  IF OLD.album_id IS NOT NULL AND NOT (NEW.album_id <=> OLD.album_id) THEN
    INSERT INTO search_changes(kind,entity_id) VALUES ('albums',OLD.album_id) ON DUPLICATE KEY UPDATE revision=revision+1;
  END IF;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS search_track_delete AFTER DELETE ON tracks FOR EACH ROW
BEGIN
  INSERT INTO search_changes(kind,entity_id) VALUES ('tracks',OLD.id) ON DUPLICATE KEY UPDATE revision=revision+1;
  IF OLD.album_id IS NOT NULL THEN
    INSERT INTO search_changes(kind,entity_id) VALUES ('albums',OLD.album_id) ON DUPLICATE KEY UPDATE revision=revision+1;
  END IF;
END;
-- +goose StatementEnd

CREATE TRIGGER IF NOT EXISTS search_credit_insert AFTER INSERT ON track_artists FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('tracks',NEW.track_id) ON DUPLICATE KEY UPDATE revision=revision+1;
CREATE TRIGGER IF NOT EXISTS search_credit_update AFTER UPDATE ON track_artists FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('tracks',OLD.track_id),('tracks',NEW.track_id) ON DUPLICATE KEY UPDATE revision=revision+1;
CREATE TRIGGER IF NOT EXISTS search_credit_delete AFTER DELETE ON track_artists FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('tracks',OLD.track_id) ON DUPLICATE KEY UPDATE revision=revision+1;

CREATE TRIGGER IF NOT EXISTS search_artist_insert AFTER INSERT ON artists FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('artists',NEW.id) ON DUPLICATE KEY UPDATE revision=revision+1;
CREATE TRIGGER IF NOT EXISTS search_artist_delete AFTER DELETE ON artists FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('artists',OLD.id) ON DUPLICATE KEY UPDATE revision=revision+1;

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS search_artist_update AFTER UPDATE ON artists FOR EACH ROW
BEGIN
  IF NOT (OLD.name <=> NEW.name) THEN
    INSERT INTO search_changes(kind,entity_id) VALUES ('artists',NEW.id) ON DUPLICATE KEY UPDATE revision=revision+1;
    INSERT INTO search_changes(kind,entity_id) SELECT 'tracks',track_id FROM track_artists WHERE artist_id=NEW.id
      ON DUPLICATE KEY UPDATE revision=revision+1;
    INSERT INTO search_changes(kind,entity_id) SELECT 'albums',id FROM albums WHERE artist_id=NEW.id
      ON DUPLICATE KEY UPDATE revision=revision+1;
  END IF;
END;
-- +goose StatementEnd

CREATE TRIGGER IF NOT EXISTS search_album_insert AFTER INSERT ON albums FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('albums',NEW.id) ON DUPLICATE KEY UPDATE revision=revision+1;
CREATE TRIGGER IF NOT EXISTS search_album_delete AFTER DELETE ON albums FOR EACH ROW
  INSERT INTO search_changes(kind,entity_id) VALUES ('albums',OLD.id) ON DUPLICATE KEY UPDATE revision=revision+1;

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS search_album_update AFTER UPDATE ON albums FOR EACH ROW
BEGIN
  INSERT INTO search_changes(kind,entity_id) VALUES ('albums',NEW.id) ON DUPLICATE KEY UPDATE revision=revision+1;
  IF NOT (OLD.title <=> NEW.title) OR NOT (OLD.published_at <=> NEW.published_at) THEN
    INSERT INTO search_changes(kind,entity_id) SELECT 'tracks',id FROM tracks WHERE album_id=NEW.id
      ON DUPLICATE KEY UPDATE revision=revision+1;
  END IF;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS search_album_update;
DROP TRIGGER IF EXISTS search_album_delete;
DROP TRIGGER IF EXISTS search_album_insert;
DROP TRIGGER IF EXISTS search_artist_update;
DROP TRIGGER IF EXISTS search_artist_delete;
DROP TRIGGER IF EXISTS search_artist_insert;
DROP TRIGGER IF EXISTS search_credit_delete;
DROP TRIGGER IF EXISTS search_credit_update;
DROP TRIGGER IF EXISTS search_credit_insert;
DROP TRIGGER IF EXISTS search_track_delete;
DROP TRIGGER IF EXISTS search_track_update;
DROP TRIGGER IF EXISTS search_track_insert;
DROP TABLE IF EXISTS search_changes;

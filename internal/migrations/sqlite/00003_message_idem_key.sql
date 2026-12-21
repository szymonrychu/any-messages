-- +goose Up

ALTER TABLE messages ADD COLUMN idem_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX messages_idem_key ON messages (channel_id, idem_key) WHERE idem_key <> '';

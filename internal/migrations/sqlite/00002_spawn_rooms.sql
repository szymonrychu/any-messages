-- +goose Up

ALTER TABLE channels ADD COLUMN creator_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channels ADD COLUMN members_only INTEGER NOT NULL DEFAULT 0 CHECK (members_only IN (0, 1));

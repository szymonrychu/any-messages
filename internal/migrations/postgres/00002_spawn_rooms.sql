-- +goose Up

ALTER TABLE channels ADD COLUMN creator_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channels ADD COLUMN members_only BOOLEAN NOT NULL DEFAULT false;

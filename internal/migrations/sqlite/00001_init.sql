-- +goose Up

-- next_seq is the tenant's next event seq. A writer takes it with a row-locked
-- update inside its transaction, so seqs commit in seq order and a reader
-- reading after its last seq never skips a late commit.
CREATE TABLE tenant_counters (
    tenant_id TEXT PRIMARY KEY,
    next_seq  INTEGER NOT NULL
);

CREATE TABLE channels (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id   TEXT NOT NULL,
    name        TEXT NOT NULL,
    topic       TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'archived')),
    kind        TEXT NOT NULL DEFAULT 'channel' CHECK (kind IN ('channel', 'dm')),
    created_by  TEXT NOT NULL,
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    archived_at TEXT,
    UNIQUE (tenant_id, name),
    UNIQUE (tenant_id, id)
);

CREATE TABLE messages (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id    TEXT NOT NULL,
    channel_id   INTEGER NOT NULL,
    seq          INTEGER NOT NULL,
    sender_kind  TEXT NOT NULL CHECK (sender_kind IN ('person', 'helper', 'agent')),
    sender_id    TEXT NOT NULL,
    sender_name  TEXT NOT NULL,
    sender_admin INTEGER NOT NULL DEFAULT 0 CHECK (sender_admin IN (0, 1)),
    body         TEXT NOT NULL,
    reply_to     INTEGER,
    mentions     TEXT NOT NULL DEFAULT '[]',
    hop          INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, seq),
    FOREIGN KEY (tenant_id, channel_id) REFERENCES channels (tenant_id, id),
    FOREIGN KEY (tenant_id, reply_to) REFERENCES messages (tenant_id, id)
);

CREATE INDEX messages_channel_seq ON messages (tenant_id, channel_id, seq);
CREATE INDEX messages_reply_to ON messages (tenant_id, reply_to) WHERE reply_to IS NOT NULL;

-- Events keep the channel id and name without a foreign key, so they outlive
-- any change to the channel.
CREATE TABLE events (
    tenant_id    TEXT NOT NULL,
    seq          INTEGER NOT NULL,
    kind         TEXT NOT NULL,
    channel_id   INTEGER NOT NULL,
    channel_name TEXT NOT NULL,
    message_id   INTEGER,
    actor        TEXT NOT NULL,
    at           TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (tenant_id, seq)
);

CREATE TABLE rag_cursor (
    tenant_id  TEXT PRIMARY KEY,
    seq        INTEGER NOT NULL,
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE TABLE members (
    tenant_id  TEXT NOT NULL,
    channel_id INTEGER NOT NULL,
    member_id  TEXT NOT NULL,
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('person', 'helper', 'agent')),
    trigger    TEXT NOT NULL DEFAULT 'mention' CHECK (trigger IN ('all', 'mention')),
    first_seen TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    removed_at TEXT,
    PRIMARY KEY (tenant_id, channel_id, member_id),
    FOREIGN KEY (tenant_id, channel_id) REFERENCES channels (tenant_id, id)
);

-- Finds the dms and channels of a member.
CREATE INDEX members_member ON members (tenant_id, member_id);

CREATE TABLE deliveries (
    tenant_id         TEXT NOT NULL,
    channel_id        INTEGER NOT NULL,
    member_id         TEXT NOT NULL,
    last_sent_at      TEXT,
    pending_from_seq  INTEGER NOT NULL DEFAULT 0,
    hour_window_start TEXT,
    hour_count        INTEGER NOT NULL DEFAULT 0,
    last_hop          INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, channel_id, member_id),
    FOREIGN KEY (tenant_id, channel_id) REFERENCES channels (tenant_id, id)
);

CREATE TABLE read_cursors (
    tenant_id  TEXT NOT NULL,
    channel_id INTEGER NOT NULL,
    member_id  TEXT NOT NULL,
    seq        INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, channel_id, member_id),
    FOREIGN KEY (tenant_id, channel_id) REFERENCES channels (tenant_id, id)
);

ALTER TABLE users ADD COLUMN email text, ADD COLUMN avatar_id bigint REFERENCES files(id) ON DELETE SET NULL, ADD COLUMN last_seen_at timestamptz;
CREATE UNIQUE INDEX users_email_unique ON users(lower(email)) WHERE email IS NOT NULL;
ALTER TABLE sessions ADD COLUMN client_name text NOT NULL DEFAULT '', ADD COLUMN created_at timestamptz;
ALTER TABLE chats DROP CONSTRAINT chats_kind_check,
    ADD CHECK (kind IN ('private','group','channel')),
    ADD COLUMN description text NOT NULL DEFAULT '',
    ADD COLUMN public boolean NOT NULL DEFAULT false,
    ADD COLUMN avatar_id bigint REFERENCES files(id) ON DELETE SET NULL,
    ADD COLUMN disappearing_seconds integer NOT NULL DEFAULT 0 CHECK (disappearing_seconds >= 0),
    ADD COLUMN discussion_id bigint REFERENCES chats(id) ON DELETE SET NULL;
ALTER TABLE chat_members DROP CONSTRAINT chat_members_role_check,
    ADD CHECK (role IN ('owner','admin','member')),
    ADD COLUMN delivered_seq bigint NOT NULL DEFAULT 0,
    ADD COLUMN joined_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE messages ADD COLUMN expires_at timestamptz,
    ADD COLUMN forwarded_author text,
    ADD COLUMN thread_id bigint REFERENCES messages(id) ON DELETE SET NULL;
CREATE INDEX messages_expiring ON messages(expires_at) WHERE deleted_at IS NULL AND expires_at IS NOT NULL;
CREATE INDEX messages_search ON messages USING gin (to_tsvector('russian',body)) WHERE deleted_at IS NULL;
CREATE INDEX messages_thread ON messages(chat_id,thread_id,seq) WHERE thread_id IS NOT NULL;

CREATE TABLE contacts (
    owner_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    alias text NOT NULL DEFAULT '',
    PRIMARY KEY (owner_id,user_id),
    CHECK (owner_id<>user_id)
);
CREATE TABLE blocks (
    owner_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (owner_id,user_id),
    CHECK (owner_id<>user_id)
);
CREATE TABLE folders (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title text NOT NULL,
    position int NOT NULL DEFAULT 0,
    UNIQUE (id,user_id)
);
CREATE TABLE chat_settings (
    chat_id bigint NOT NULL,
    user_id bigint NOT NULL,
    pinned boolean NOT NULL DEFAULT false,
    muted boolean NOT NULL DEFAULT false,
    folder_id bigint,
    PRIMARY KEY (chat_id,user_id),
    FOREIGN KEY (chat_id,user_id) REFERENCES chat_members(chat_id,user_id) ON DELETE CASCADE,
    FOREIGN KEY (folder_id,user_id) REFERENCES folders(id,user_id) ON DELETE SET NULL (folder_id)
);
CREATE TABLE reactions (
    message_id bigint NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji text NOT NULL,
    PRIMARY KEY (message_id,user_id,emoji)
);
CREATE TABLE message_pins (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    chat_id bigint NOT NULL,
    message_id bigint NOT NULL,
    user_id bigint REFERENCES users(id) ON DELETE CASCADE,
    UNIQUE NULLS NOT DISTINCT (chat_id,user_id,message_id),
    FOREIGN KEY (chat_id,message_id) REFERENCES messages(chat_id,id) ON DELETE CASCADE
);
CREATE INDEX message_pins_set ON message_pins(chat_id,user_id,id DESC);
CREATE TABLE invitations (
    token_hash bytea PRIMARY KEY,
    chat_id bigint NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    created_by bigint NOT NULL REFERENCES users(id),
    expires_at timestamptz NOT NULL
);
ALTER TABLE files DROP CONSTRAINT files_storage_key_key, DROP CONSTRAINT files_size_check, ADD CHECK (size BETWEEN 1 AND 52428800),
    ADD COLUMN sha256 bytea;
CREATE INDEX files_storage ON files(storage_key);
CREATE INDEX files_sha256 ON files(sha256) WHERE sha256 IS NOT NULL;
CREATE TABLE message_files (
    message_id bigint NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    file_id bigint NOT NULL REFERENCES files(id),
    position int NOT NULL,
    PRIMARY KEY (message_id,file_id),
    UNIQUE (message_id,position)
);
CREATE INDEX message_files_file ON message_files(file_id);
CREATE TABLE upload_parts (
    id text PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name text NOT NULL,
    size bigint NOT NULL CHECK (size BETWEEN 1 AND 52428800),
    offset_bytes bigint NOT NULL DEFAULT 0 CHECK (offset_bytes BETWEEN 0 AND size),
    completed_file_id bigint REFERENCES files(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    login text NOT NULL,
    normalized_login text GENERATED ALWAYS AS (lower(login)) STORED UNIQUE,
    name text NOT NULL,
    password_hash bytea NOT NULL
);
CREATE TABLE sessions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash bytea NOT NULL UNIQUE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device boolean NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE TABLE ws_tickets (
    token_hash bytea PRIMARY KEY,
    session_id bigint NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE TABLE chats (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('private','group')),
    title text NOT NULL DEFAULT '',
    next_seq bigint NOT NULL DEFAULT 1
);
CREATE TABLE private_chats (
    chat_id bigint PRIMARY KEY REFERENCES chats(id) ON DELETE CASCADE,
    first_user bigint NOT NULL REFERENCES users(id),
    second_user bigint NOT NULL REFERENCES users(id),
    CHECK (first_user < second_user),
    UNIQUE (first_user, second_user)
);
CREATE TABLE chat_members (
    chat_id bigint NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id),
    role text NOT NULL DEFAULT 'member' CHECK (role IN ('owner','member')),
    last_read_seq bigint,
    PRIMARY KEY (chat_id, user_id)
);
CREATE INDEX chat_members_user ON chat_members(user_id, chat_id);
CREATE TABLE files (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users(id),
    storage_key text NOT NULL UNIQUE,
    name text NOT NULL,
    size bigint NOT NULL CHECK (size BETWEEN 1 AND 20971520),
    mime text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    chat_id bigint NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    sender_id bigint NOT NULL REFERENCES users(id),
    seq bigint NOT NULL,
    client_message_id uuid NOT NULL,
    body text NOT NULL,
    reply_id bigint,
    file_id bigint UNIQUE REFERENCES files(id),
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    edited_at timestamptz,
    deleted_at timestamptz,
    UNIQUE (chat_id, seq),
    UNIQUE (chat_id, id),
    UNIQUE (chat_id, sender_id, client_message_id),
    FOREIGN KEY (chat_id, reply_id) REFERENCES messages(chat_id, id)
);
ALTER TABLE chat_members ADD CONSTRAINT chat_member_read_message
    FOREIGN KEY (chat_id, last_read_seq) REFERENCES messages(chat_id, seq) DEFERRABLE INITIALLY DEFERRED;

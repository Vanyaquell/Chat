CREATE TABLE push_subscriptions (
    session_id bigint NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('web','fcm')),
    endpoint text NOT NULL,
    auth text,
    p256dh text,
    PRIMARY KEY (session_id,kind),
    UNIQUE (kind,endpoint)
);

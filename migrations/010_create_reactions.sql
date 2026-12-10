-- Направленные реакции (лайки): одна строка на направление (from -> to).
CREATE TABLE reactions (
    from_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    to_user_id   BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reactions_pkey PRIMARY KEY (from_user_id, to_user_id),
    CONSTRAINT reactions_no_self CHECK (from_user_id <> to_user_id)
);

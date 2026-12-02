-- Направленные лайки: одна строка на направление (from -> to).
CREATE TABLE likes (
    from_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    to_user_id   BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT likes_pkey PRIMARY KEY (from_user_id, to_user_id),
    CONSTRAINT likes_no_self CHECK (from_user_id <> to_user_id)
);

-- Блокировка симметрична и хранится один раз на каноническую пару.
CREATE TABLE pair_blocks (
    first_user_id  BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    second_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pair_blocks_pkey PRIMARY KEY (first_user_id, second_user_id),
    CONSTRAINT pair_blocks_ordered_pair CHECK (first_user_id < second_user_id)
);

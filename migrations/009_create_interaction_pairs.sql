-- Якорная строка канонической пары. Создаётся первой командой над парой
-- (INSERT ... ON CONFLICT DO NOTHING) и блокируется SELECT ... FOR UPDATE
-- на время команды: этим протоколом сериализуются лайк, отзыв лайка
-- и блокировка. blocked — симметричная блокировка пары; match_id — ID
-- сохранённого match (NULL, пока пара ни разу не была взаимной).
CREATE TABLE interaction_pairs (
    first_user_id  BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    second_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    blocked        BOOLEAN     NOT NULL DEFAULT FALSE,
    match_id       BIGINT      REFERENCES matches (id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT interaction_pairs_pkey PRIMARY KEY (first_user_id, second_user_id),
    CONSTRAINT interaction_pairs_ordered_pair CHECK (first_user_id < second_user_id)
);

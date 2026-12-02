-- Match — каноническая пара пользователей: first_user_id < second_user_id.
-- Одна строка на пару (PRIMARY KEY): взаимный лайк активирует её,
-- отзыв лайка или блокировка переводит is_active в FALSE, строка остаётся
-- как история пары.
CREATE TABLE matches (
    first_user_id  BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    second_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    is_active      BOOLEAN     NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT matches_pkey PRIMARY KEY (first_user_id, second_user_id),
    CONSTRAINT matches_ordered_pair CHECK (first_user_id < second_user_id)
);

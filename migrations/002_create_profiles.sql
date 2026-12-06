-- Профили пользователей: одна строка на пользователя.
-- version — оптимистичная блокировка редактирования (postgres.ProfileRepository):
-- UpdateProfile принимает expectedVersion и инкрементирует version при записи,
-- поэтому версии начинаются с 1.
CREATE TABLE profiles (
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    city       TEXT        NOT NULL DEFAULT '',
    available  BOOLEAN     NOT NULL DEFAULT TRUE,
    version    BIGINT      NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT profiles_pkey PRIMARY KEY (user_id)
);

-- Интересы профиля: position фиксирует порядок, заданный пользователем
-- (чтение — ORDER BY position, см. postgres.ProfileRepository).
CREATE TABLE IF NOT EXISTS profile_interests (
    user_id  BIGINT NOT NULL REFERENCES profiles (user_id) ON DELETE CASCADE,
    interest TEXT   NOT NULL CHECK (interest <> ''),
    position INT    NOT NULL CHECK (position >= 0),
    CONSTRAINT profile_interests_pkey PRIMARY KEY (user_id, interest),
    CONSTRAINT profile_interests_position_key UNIQUE (user_id, position)
);

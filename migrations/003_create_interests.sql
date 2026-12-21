CREATE TABLE profile_interests (
    user_id BIGINT NOT NULL REFERENCES profiles(user_id) ON DELETE CASCADE,
    interest TEXT NOT NULL,
    position INTEGER NOT NULL CHECK (position >= 0),
    PRIMARY KEY (user_id, position)
);

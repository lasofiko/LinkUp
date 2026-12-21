-- Привязка реакции к канонической паре: actor (from_user_id) обязан быть
-- участником пары (first_user_id, second_user_id). Внешний ключ на
-- interaction_pairs гарантирует, что реакция существует только внутри
-- зарегистрированной пары, а CHECK запрещает записать реакцию за третьего
-- пользователя. Существующие реакции получают каноническую пару из
-- from/to. Тело миграции — один оператор (DO-блок): Migrate выполняет
-- файл одним Exec поверх pgx extended protocol.
DO $$
BEGIN
	INSERT INTO interaction_pairs (first_user_id, second_user_id)
	SELECT DISTINCT LEAST(from_user_id, to_user_id), GREATEST(from_user_id, to_user_id)
	FROM reactions
	ON CONFLICT (first_user_id, second_user_id) DO NOTHING;

	ALTER TABLE reactions ADD COLUMN first_user_id BIGINT;
	ALTER TABLE reactions ADD COLUMN second_user_id BIGINT;

	UPDATE reactions
	SET first_user_id = LEAST(from_user_id, to_user_id),
		second_user_id = GREATEST(from_user_id, to_user_id);

	ALTER TABLE reactions ALTER COLUMN first_user_id SET NOT NULL;
	ALTER TABLE reactions ALTER COLUMN second_user_id SET NOT NULL;

	ALTER TABLE reactions ADD CONSTRAINT reactions_ordered_pair
		CHECK (first_user_id < second_user_id);

	ALTER TABLE reactions ADD CONSTRAINT reactions_pair_fkey
		FOREIGN KEY (first_user_id, second_user_id)
		REFERENCES interaction_pairs (first_user_id, second_user_id) ON DELETE CASCADE;

	ALTER TABLE reactions ADD CONSTRAINT reactions_actor_in_pair
		CHECK ((from_user_id = first_user_id AND to_user_id = second_user_id)
			OR (from_user_id = second_user_id AND to_user_id = first_user_id));
END $$;

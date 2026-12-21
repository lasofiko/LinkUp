-- Перенос состояния пар из таблиц sprint-4 (likes, pair_blocks) в таблицы
-- протокола пары (reactions, interaction_pairs) и связывание существующих
-- matches с парами через interaction_pairs.match_id. Без этого переноса
-- ранее заблокированные пары выглядели бы незаблокированными, а match
-- потерял бы связь с парой. Для чистых БД (таблиц sprint-4 не существует)
-- каждый шаг — no-op, а DROP TABLE — IF EXISTS.
-- Тело миграции — один оператор (DO-блок): Migrate выполняет файл одним
-- Exec поверх pgx extended protocol.
DO $$
DECLARE
    schema_name TEXT := current_schema();
BEGIN
	IF to_regclass(format('%I.%I', schema_name, 'likes')) IS NOT NULL THEN
		INSERT INTO reactions (from_user_id, to_user_id, created_at)
		SELECT from_user_id, to_user_id, created_at FROM likes
		ON CONFLICT (from_user_id, to_user_id) DO NOTHING;

		INSERT INTO interaction_pairs (first_user_id, second_user_id, created_at, updated_at)
		SELECT LEAST(from_user_id, to_user_id), GREATEST(from_user_id, to_user_id),
		       MIN(created_at), MAX(created_at)
		FROM likes
		GROUP BY 1, 2
		ON CONFLICT (first_user_id, second_user_id) DO NOTHING;
	END IF;

	IF to_regclass(format('%I.%I', schema_name, 'matches')) IS NOT NULL THEN
		INSERT INTO interaction_pairs (first_user_id, second_user_id, blocked, match_id, created_at, updated_at)
		SELECT first_user_id, second_user_id, FALSE, id, created_at, updated_at FROM matches
		ON CONFLICT (first_user_id, second_user_id) DO NOTHING;

		UPDATE interaction_pairs p
		SET match_id = m.id
		FROM matches m
		WHERE p.first_user_id = m.first_user_id
		  AND p.second_user_id = m.second_user_id
		  AND p.match_id IS DISTINCT FROM m.id;
	END IF;

	IF to_regclass(format('%I.%I', schema_name, 'pair_blocks')) IS NOT NULL THEN
		INSERT INTO interaction_pairs (first_user_id, second_user_id, blocked, created_at, updated_at)
		SELECT first_user_id, second_user_id, TRUE, created_at, created_at FROM pair_blocks
		ON CONFLICT (first_user_id, second_user_id)
		DO UPDATE SET blocked = TRUE, updated_at = GREATEST(interaction_pairs.updated_at, EXCLUDED.updated_at);
	END IF;

	-- Таблицы sprint-4 больше не нужны: новое хранилище читает reactions
	-- и interaction_pairs.
	EXECUTE format('DROP TABLE IF EXISTS %I.likes', schema_name);
	EXECUTE format('DROP TABLE IF EXISTS %I.pair_blocks', schema_name);
END $$;

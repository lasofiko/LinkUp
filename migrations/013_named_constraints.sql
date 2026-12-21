-- Именованное ограничение положительной версии профиля: по имени constraint
-- прикладной код и диагностика отличают конфликт версии от прочих
-- check_violation (23514). Тело миграции — один оператор (DO-блок).
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_constraint
		WHERE conname = 'profiles_version_positive' AND conrelid = 'profiles'::regclass
	) THEN
		ALTER TABLE profiles DROP CONSTRAINT IF EXISTS profiles_version_check;
		ALTER TABLE profiles ADD CONSTRAINT profiles_version_positive CHECK (version >= 1);
	END IF;
END $$;

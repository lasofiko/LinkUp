# Sprint 4: отзыв лайка и PostgreSQL-хранилище пар

`DELETE /v1/me/likes/{targetID}` отзывает лайк актора из `X-Demo-User`.
Положительные ID обязательны, тело и query пусты. Неизвестный участник —
404 `not_found`, неверный ввод — 400 `invalid_request`, отзыв лайка у себя —
409 `invalid_transition`. Успех: `200 {"target_id":2,"liked":false,"liked_by":true,"mutual":false,"blocked":false,"match_id":null}`.

Зафиксированное поведение:

- повторный отзыв и отзыв при отсутствии реакции — успешный no-op:
  200 с текущим состоянием пары, новых записей нет;
- на заблокированной паре отзыв отклоняется — 403 `pair_blocked`,
  состояние не меняется (как и новый лайк);
- реакция второй стороны сохраняется всегда; match при отзыве не удаляется,
  а деактивируется (`is_active = FALSE`), повторный взаимный лайк
  реактивирует его.

## Протокол защиты пары

Все команды над парой (лайк `ReactService`, блокировка `BlockService`,
отзыв `UnlikeService`) идут через один протокол — `PairCommander.Update`
по канонической `interaction.Pair` (first < second). PostgreSQL-реализация
(`internal/repository/postgres.PairStore`) выполняет каждую команду в одной
транзакции, первым действием беря `pg_advisory_xact_lock` с BIGINT-ключом,
вычисленным из канонической пары через `hashtextextended`. Это поддерживает
полный диапазон BIGINT идентификаторов; все команды используют один ключ.
Блокировка снимается при COMMIT/ROLLBACK, порядок захвата всегда одинаковый,
вторая блокировка в транзакции не берётся — поэтому команды над одной парой
сериализуются без циклического захвата блокировок пар.

## Транзакция отзыва

Отзыв в одной транзакции удаляет направленный лайк из `likes` и
деактивирует `matches.is_active`. Ошибка между этими шагами откатывает оба
изменения — это проверяется интеграционным тестом с триггером, падающим
на `UPDATE matches` (`TestPGUnlikeRollbackOnMatchUpdateFailure`).
Конкурентный отзыв против встречного лайка сериализуется протоколом:
итог совпадает с одной из двух допустимых последовательностей команд
(`TestPGConcurrentUnlikeVersusCounterLike`).

## Схема хранилища

- `users` — якорь внешних ключей; при старте сервера заполняется фикстурой
  demoUsers (`ON CONFLICT DO NOTHING`).
- `likes(from_user_id, to_user_id)` — направленные лайки, PK направления,
  `CHECK (from <> to)`.
- `pair_blocks(first_user_id, second_user_id)` — симметричная блокировка,
  одна строка на каноническую пару, `CHECK (first < second)`.
- `matches(first_user_id, second_user_id, is_active)` — одна строка на пару
  (PK), `CHECK (first < second)`; история пары сохраняется.

Все внешние ключи — `ON DELETE CASCADE`; NOT NULL на всех рабочих колонках.

## Запуск и тесты

```bash
make db-up            # PostgreSQL: БД linkup и тестовая linkup_test
make run              # сервер с LINKUP_STORE=postgres (миграции при старте)
make test             # все тесты; PG-тесты пропускаются без доступной БД
make db-reset-test    # пересоздать ТОЛЬКО тестовую БД linkup_test
```

Конфигурация: `LINKUP_STORE` (`memory`|`postgres`, по умолчанию `memory`),
`DATABASE_URL`, `MIGRATIONS_DIR` (по умолчанию `migrations`),
`LINKUP_TEST_DATABASE_URL` для тестов (имя БД должно оканчиваться на `_test`;
при явной настройке недоступность БД приводит к ошибке теста). Миграции применяются сервером и
тестами автоматически; учёт — таблица `schema_migrations`, пустые файлы
пропускаются до их наполнения. Пул соединений один на процесс и закрывается
при graceful shutdown после остановки HTTP-сервера.

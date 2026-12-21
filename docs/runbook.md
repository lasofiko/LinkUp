# Runbook стенда LinkUp (ЛР5–6)

Стенд состоит из четырёх сервисов в одном Compose-проекте: `postgres`,
`profile-api`, `ranking`, `backend`. Миграции (`migrate`) и фикстуры
(`fixtures`) — отдельные одноразовые команды: backend никогда не меняет
схему и не заполняет данные автоматически при старте.

## 1. Запуск стенда

```bash
cp .env.example .env   # задать свой POSTGRES_PASSWORD
make stack-up          # запустить стенд, применить миграции и загрузить демопользователей 1–5
make fixtures          # дополнительно загрузить фикстуры приёмки 101–106
make ready             # GET /live -> 200, GET /ready -> 200
```

Образы фиксированы (`golang:1.27.1-alpine`, `alpine:3.21`, `postgres:17.2-alpine`).
Внутри Compose backend обращается к сервисам по внутренним адресам:
`postgres:5432`, `http://profile-api:8081`, `ranking:8082`.
Порты стенда на хосте доступны через `127.0.0.1`.
Все процессы запущены через exec-form `ENTRYPOINT`, поэтому `SIGTERM`
от `docker compose stop` попадает напрямую в приложение.

## 2. Миграции и обновление БД

- Применить миграции: `make migrate`.
- Только проверить схему без изменений: `make migrate-check`
  (возвращает ненулевой код, если схемы ещё нет).
- Проверка пустой БД: запустите `docker compose up -d --build backend`. До `make migrate` `GET /live` возвращает `200`,
  а `GET /ready` — `503 not_ready`: `Ping` к PostgreSQL успешен, но таблиц
  схемы нет. После `make migrate` монитор подтверждает готовность после
  двух успешных проверок (~1 с).
- Обновление копии схемы ЛР4: `004` уже записана в `schema_migrations`
  и пропускается; `007_alter_matches_add_id` добавляет `matches.id`,
  а `011_migrate_pair_state` переносит лайки, блокировки и связывает
  существующие match с парами. Прежние записи в `schema_migrations`
  сохраняются (`TestUpgradeFromSprint4Schema`).
- Сброс ограничен выбранными тестовыми данными: `make db-reset-test`
  пересоздаёт только `linkup_test`; acceptance-тесты работают в изолированных
  схемах `accept_*` и не трогают рабочие данные `linkup`.

## 3. Основной сценарий приёмки через API

После `make fixtures` проверяйте выдачу за пользователя `101`:

- подходящий `103` (нет реакций) виден в выдаче `GET /v1/me/discovery`;
- недоступный `102`, активный match `105` и заблокированный `106` исключаются из выдачи;
- `104` остаётся в выдаче, потому что его лайк входящий.

Команды взаимодействия работают для любых пользователей из общей таблицы
`users`: демопользователи `1–5` (после `make stack-up`) и фикстурные
`101–106` (после `make fixtures`). Наличие участников команды проверяется
по `users` в PostgreSQL, профили — через Profile API.

- `PUT /v1/me/likes/{id}` — лайк; повтор — no-op; взаимный лайк создаёт match;
- `DELETE /v1/me/likes/{id}` — Revoke: удаляет только свой лайк, сохраняет
  чужой, деактивирует match; повтор без своей реакции — no-op;
  **отзыв после блока разрешён** (блок остаётся в силе);
- `PUT /v1/me/blocks/{id}` — блокировка, деактивирует match;
- `GET /v1/me/pairs/{id}` — чтение текущего состояния пары.

Автоматическая проверка сценария, который создаёт данные через API:

```bash
make accept-mvp
```

## 4. Отказ и восстановление PostgreSQL

1. Остановите БД: `docker compose stop postgres`.
2. Процесс backend остаётся живым: `GET /live` → `200`.
3. Не позднее интервала проверки (1 с) + TTL (3 с) снимок становится
   неготовым: `GET /ready` → `503 not_ready`, бизнес-операции →
   `503 not_ready` (ищите `request_id` в логах `docker compose logs backend`).
4. Реальные SQL-ошибки в момент сбоя обрабатываются до обновления снимка:
   повторяемые сбои сериализации → `503 transaction_retryable`, потерянное
   подтверждение COMMIT → `503 commit_unconfirmed` (сначала перечитайте
   состояние пары через `GET /v1/me/pairs/{id}`). Отмена запроса
   одновременно с потерей подтверждения COMMIT классифицируется так же:
   COMMIT мог быть выполнен, слепой повтор недопустим. Оба сценария
   покрыты приёмкой `make accept-mvp`.
5. Восстановите БД: `docker compose start postgres`. После двух подряд
   успешных проверок `GET /ready` снова возвращает `200`, данные на месте.

При `LINKUP_RANKING_FALLBACK=true` отказ `ranking` не закрывает readiness:
выдача переключается на локальный `MatchCandidates`.

## 5. Пересоздание backend без seed

```bash
docker compose stop backend
docker compose up -d backend   # стартует без migrate и без fixtures
```

Состояние хранится в именованном volume `linkup-pgdata`. Конкретный match,
профиль и версия профиля сохраняются; повторный лайк или отзыв работают
как продолжение существующего состояния (`TestPersistenceWithoutSeed`).

## 6. Остановка и восстановление стенда

- Порядок остановки backend: `Drain` (новые запросы отклоняются, очередь
  отменяется) → ожидание активных handlers до 10 с → принудительная
  отмена соединений → ожидание выхода handlers → остановка monitor →
  закрытие клиентов и пула БД.
- Внешний срок остановки контейнера: `stop_grace_period: 15s` — запас
  5 с поверх 10 с graceful-окна на завершение cleanup.
- Остановить всё с сохранением данных: `docker compose down`.
- Полное удаление данных стенда: `docker compose down -v`.
- Восстановление из резервной копии (пример):

  ```bash
  docker compose up -d --wait postgres
  docker compose exec -T postgres pg_restore -U postgres -d linkup --clean --if-exists < linkup.dump
  make migrate
  make ready
  ```

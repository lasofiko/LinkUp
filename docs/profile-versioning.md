# LinkUp: редактирование профиля по версии и Profile API

## Источник данных и границы ответственности

В PostgreSQL-режиме таблицы `profiles` и `profile_interests` — источник истины о
городе, интересах, доступности и версии профиля. `ProfileService` в `cmd/linkup`
обрабатывает GET и PUT профиля, а `postgres.ProfileRepository` читает и сохраняет
состояние. Отдельный процесс `cmd/profile-api` предоставляет **только чтение** тех
же данных через `GET /v1/profiles/{userID}`. Он не принимает команды редактирования.

Существующий `profilemock.NewHandler()` с демонстрационными данными остаётся
тестовой заглушкой; **в рабочем `cmd/profile-api` используется**
`profilemock.NewHandlerWithSource(postgres.NewProfileRepository(db))`. Сервис
читает профили из PostgreSQL. Режимы `ok`, `missing`, `error`, `slow`, `large`
доступны в тестовой заглушке для управляемых проверок HTTP-зависимости.

При установке лайка backend обращается к Profile API, чтобы сохранить HTTP-
контракт и проверку режимов отказа, и читает локальный профиль из PostgreSQL
(при `LINKUP_STORE=postgres`). Отказ внешнего HTTP-вызова не заменяется
успешным ответом. Изменяемые сведения, полученные по HTTP, сами по себе не
защищены транзакцией PostgreSQL; решение о строгих запретах для пары должно
приниматься в общей транзакции команд пары по её актуальному состоянию.

## Контракт GET/PUT backend

Все бизнес-маршруты backend используют учебную идентичность `X-Demo-User`,
которую проверяет `IdentityMiddleware`. ID профиля в пути должен быть
положительным десятичным числом без ведущих нулей. GET допускает чтение
профиля другого пользователя; PUT — **только собственного**.

- `GET /v1/profiles/{userID}` возвращает `user_id`, `city`, `interests`,
  `available`, `version`. Неизвестный профиль — HTTP 404 `not_found`.
- `PUT /v1/profiles/{userID}` принимает JSON `expected_version`, `city`,
  `interests`. Успешный ответ содержит обновлённый профиль и новую версию.
- Только `city` и `interests` доступны для редактирования. Поле `available`
  остаётся полем фикстуры и не принимается в JSON PUT.
- Версия начинается с 1 и увеличивается на 1 при каждом успешном PUT.
  Город обрезается по краям, интересы нормализуются и проверяются на повторы.
- При редактировании допускается до 100 интересов и до 128 байт на интерес
  после удаления пробелов по краям и приведения к нижнему регистру.

Пример (PowerShell, backend на `127.0.0.1:8080`, профиль 1 имеет версию 1):

```powershell
$headers = @{ 'X-Demo-User' = '1' }
$profile = Invoke-RestMethod -Method Get -Uri 'http://127.0.0.1:8080/v1/profiles/1' -Headers $headers
$payload = @{
    expected_version = $profile.version
    city = 'Paris'
    interests = @('Go', 'Music')
} | ConvertTo-Json
Invoke-RestMethod -Method Put -Uri 'http://127.0.0.1:8080/v1/profiles/1' -Headers $headers -ContentType 'application/json' -Body $payload
```

Нельзя заранее предполагать, что текущая версия равна 1: её следует
получать из GET. HTTP-ответы об ошибках имеют вид
`{"code":"version_conflict","message":"profile has a newer version"}`.

| HTTP | `code` | Что означает |
| --- | --- | --- |
| 400 | `invalid_request` | Неверный ID, JSON, поля, версия или интересы |
| 403 | `forbidden` | Actor не владелец редактируемого профиля |
| 404 | `not_found` | Профиль отсутствует |
| 409 | `version_conflict` | Состояние изменилось после исходного GET |
| 500 | `internal_error` | Ошибка операции хранения или другая внутренняя ошибка |

### Что делать клиенту после HTTP 409

1. Получить актуальный профиль повторным GET, включая новую `version`.
2. Сравнить новую редакцию с несохранёнными правками пользователя.
3. Показать различия пользователю или согласовать слияние изменений.
4. Только после согласования отправить новую команду с новой версией.

**Запрещено** автоматически подставлять свежую версию в старую форму и
повторять тот же набор устаревших данных: это снова создаст потерянную правку.

## Атомарность PostgreSQL

`ProfileRepository.UpdateProfile` начинает транзакцию, читает строку
`profiles ... FOR UPDATE`, проверяет `expected_version`, делает условный
`UPDATE ... WHERE version = expected_version` с увеличением версии, а затем
заменяет `profile_interests` (`DELETE` и упорядоченные `INSERT`). Все эти SQL-
операции выполняются через одну транзакцию. Ошибка на шагах SQL до COMMIT
откатывает город, версию и интересы **вместе**. Сбой непосредственно во время
COMMIT может оставить исход неподтверждённым; клиенту нужно перечитать
состояние перед повторной правкой. Команда не выполняет HTTP-запрос под
блокировкой строки профиля.

`GetProfile` читает профиль и интересы в одной read-only транзакции с
`REPEATABLE READ`, чтобы избежать смеси двух версий в одном ответе.

Интеграционные тесты в `internal/repository/postgres/` проверяют две правки
одной версии, сохранность первой, ошибки доступа/отсутствия, HTTP 403/404/409
и инъекцию ошибки при вставке интереса с полным откатом.

## Запуск Profile API с общей БД

1. Задать пароль в `.env` и запустить PostgreSQL через `make db-up`.
2. Применить миграции командой `docker compose run --build --rm --no-deps migrate`.
   Демопрофили загружаются через `docker compose run --build --rm --no-deps fixtures -demo-only`.
3. Запустить `cmd/profile-api` с `DATABASE_URL` **той же рабочей базы**.
   Если URL не содержит пароль, передать его через `PGPASSWORD`.
   `LINKUP_TEST_DATABASE_URL` используется только для тестов.
4. Для простого локального запуска backend можно выбрать
   `LINKUP_RANKING_ADDR=local` вместо отдельного RPC-процесса.

В `cmd/profile-api` необходимо задать `DATABASE_URL`. Адрес HTTP-сервера
задаётся `PROFILE_API_ADDR` (по умолчанию `127.0.0.1:8081`). Параметры
`PROFILE_API_READ_HEADER_TIMEOUT` (2s), `PROFILE_API_READ_TIMEOUT` (5s),
`PROFILE_API_WRITE_TIMEOUT` (5s), `PROFILE_API_IDLE_TIMEOUT` (30s) и
`PROFILE_API_SHUTDOWN_TIMEOUT` (10s) читаются из окружения при запуске.
`PROFILE_TIMEOUT` (500ms по умолчанию) относится **к HTTP-клиенту backend**,
а не к таймауту сервера Profile API.

Тестовая заглушка переключает режимы через `PUT /__admin/mode/{mode}`:
`missing` возвращает 404, `error` — 500, `slow` задерживает ответ на 2s
с учётом отмены запроса, `large` возвращает тело больше клиентского лимита,
`ok` возвращает профиль из тестовых данных. В backend HTTP-ошибки
Profile API классифицируются как 404, 502 (`dependency_failure`) или 504
(`dependency_timeout`); предел тела и строгий JSON проверяются клиентом.

Проверка (PowerShell, после настройки тестовой БД):

```powershell
$env:PGPASSWORD = '<пароль из .env>'
$env:LINKUP_TEST_DATABASE_URL = 'postgres://postgres@127.0.0.1:5432/linkup_test?sslmode=disable'
go test ./internal/repository/postgres -run '^TestPGProfile' -count=1 -v
go test ./internal/profileclient ./internal/profilemock ./cmd/linkup -count=1
go vet ./...
go build ./...
```

Если тесты выдают `SKIP` из-за недоступности PostgreSQL, это **не** успешная
проверка интеграции. Не направляйте тесты в рабочую БД `linkup`: тестовая
функция `testDB()` очищает таблицы перед сценарием.

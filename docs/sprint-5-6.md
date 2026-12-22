# ЛР5–6: лимитер и приёмка MVP

## Лимитер backend

Один `handler.Admission` на весь backend: два канала ограничивают общее число
принятых запросов (`N+Q`) и число активных (`N`). Сначала занимает общее место,
затем активное. Каждый выход освобождает занятые места. Перед выполнением
повторно проверяется context. Бюджет `LINKUP_COMMAND_TIMEOUT` начинается до очереди.

| Переменная | По умолчанию |
|---|---|
| `LINKUP_ACTIVE_REQUESTS` | `4` |
| `LINKUP_QUEUED_REQUESTS` | `8` |
| `LINKUP_COMMAND_TIMEOUT` | `800ms` |
| `LINKUP_RANKING_ADDR` | `127.0.0.1:8082` |
| `LINKUP_RANKING_FALLBACK` | `false` |
| `RANKING_ADDR` | `127.0.0.1:8082` |

`GET /livez` и `GET /readyz` обходят лимитер и проверку X-Demo-User.
Фоновый монитор проверяет PostgreSQL и актуальность схемы (если выбран postgres).
В строгом режиме монитор также проверяет ranking через RPC Ping. При
`LINKUP_RANKING_FALLBACK=true` выдача использует локальное ранжирование при
сбое ranking, а readiness зависит от обязательных зависимостей. Readiness и
допуск бизнес-операций читают один снимок монитора. HTTP Profile API
остаётся зависимостью команды Like: его старые режимы `ok/missing/error/slow/large`
сохраняют отдельные HTTP-ошибки.

При SIGINT/SIGTERM `Drain()` закрывает приём, отменяет ожидающих. Активные
запросы получают время `LINKUP_SHUTDOWN_TIMEOUT`; по истечении срока
`Server.Close()` отменяет HTTP context, а RPC-клиент закрывает своё соединение.
Ranking — отдельный небольшой TCP RPC-сервис на `net/rpc`; алгоритм остаётся
`matching.MatchCandidates`. В памяти доступен прежний режим `LINKUP_RANKING_ADDR=local`.

## HTTP-ошибки

Все ответы сохраняют `X-Request-ID` и JSON `{ "code": "...", "message": "..." }`.

| Код | HTTP | Значение |
|---|---:|---|
| `not_ready` | 503 | БД/ranking недоступны или начался drain |
| `overloaded` | 503 | Заняты все активные и ожидающие места |
| `transaction_retryable` | 503 | PostgreSQL вернул `40001` или `40P01`; команду можно повторить |
| `commit_unconfirmed` | 503 | Подтверждение COMMIT потеряно; сначала перечитать состояние |

При неизвестном результате COMMIT ответ не обещает откат. Существующие бизнес-
ошибки и таймауты сохранены. В логах ошибок есть `request_id`, HTTP status и `error_code`.
`TestAcceptMVP` проверяет HTTP-ответ и запись лога на SQLSTATE `40001`, который
PostgreSQL возвращает из отложенного триггера при COMMIT. При `sslmode=disable`
тестовый прокси также теряет подтверждение успешного COMMIT. Тест проверяет
`503 commit_unconfirmed`, лог по `X-Request-ID` и сохранённую блокировку при перечитывании.

## Приёмка

```sh
make db-up
PGPASSWORD='<пароль из .env>' make accept-mvp \
  LINKUP_TEST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/linkup_test?sslmode=disable'
```

`accept-mvp` требует настоящую БД `linkup_test`. Можно задать другой тестовый
URL через `LINKUP_TEST_DATABASE_URL`; имя БД должно оканчиваться на `_test`.
Тест `TestAcceptMVP` создаёт свою временную схему; рабочие данные не затрагиваются.
RPC и Profile API запускаются внутри теста на реальных локальных TCP/HTTP-сокетах.

Проверки:

- Выдача, лайк и повтор, ответный лайк, чтение одного и того же `match_id` с обеих сторон.
- Отзыв лайка, повторная взаимность, блокировка, сохранение старых реакций, отсутствие активного match и скрытие пары.
- Старая карточка: другой участник блокирует пару, запоздалый лайк получает `pair_blocked` без записи.
- GET/PUT профиля и конфликт `expected_version`; сохранение изменений после пересоздания backend.
- Сбой соединения с PostgreSQL и восстановление (тестовый TCP-прокси), сбой ranking и перезапуск RPC-сервиса.
- При включённом fallback выдача содержит кандидатов, а `/ready` отдаёт `200` при отключённом ranking.
- Для сбоя БД: `503 not_ready`, readiness `503` и запись лога с тем же request ID.
- `TestRPCShutdown`: реальный активный RPC, успешное завершение в срок и принудительная отмена по истечении grace period.
- `TestAdmissionQueueCancellation`: N=1, Q=1, третий запрос `overloaded`, отмена второго, приём следующего.
- `TestRuntimeHTTPDependencyModes` и старые тесты всех спринтов.

GitHub Actions и GitLab CI выполняют gofmt, build, test, vet и `make accept-mvp`
(race). В обязательных PostgreSQL-проверках недоступная БД — ошибка, а не skip.
Обычный `go test ./...` без явного URL по-прежнему удобен для старых unit-тестов.

## Конкурентность и замер discovery

`GetProfile` текущего пользователя и `ListProfiles` независимы, поэтому выполняются
двумя горутинами через `errgroup.WithContext`. Ошибка одного чтения отменяет другое;
число дополнительных операций ограничено двумя. Однотипные чтения интересов и пар
не распараллеливаются по кандидатам: `ListProfiles` использует один `LEFT JOIN`,
а фильтрация пар — один `DiscoveryExclusions`. `TestRecommendReadsProfilesConcurrently`
и `TestPairCandidatesUsesBatchExclusions` фиксируют оба решения.

Для сравнения стратегий предусмотрены benchmarks:

```sh
go test ./internal/matching -run '^$' \
  -bench BenchmarkRecommendProfileReads -benchmem -count=10

PGPASSWORD='<пароль из .env>' \
  LINKUP_TEST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/linkup_test?sslmode=disable' \
  go test ./internal/repository/postgres -run '^$' \
  -bench BenchmarkDiscoveryRepositoryReads -benchmem -count=10
```

Первый benchmark моделирует задержку 1 мс у каждого независимого чтения и сравнивает
последовательное выполнение с конкурентным. На macOS arm64 (Apple M5, Go 1.27.1)
медиана трёх запусков составила 2,32 мс/операцию последовательно и
1,16 мс/операцию конкурентно. Это замер с модельной задержкой.

PostgreSQL-бенчмарк создаёт 101 профиль
с двумя интересами и 98 пар. Подтесты сравнивают последовательный N+1, N+1 с лимитом
10 параллельных запросов и batch. Для отчёта фиксируются `ns/op`, `B/op`, `allocs/op`
и число SQL-запросов: у batch один запрос за список профилей с интересами и один за
исключения пар независимо от числа кандидатов. Замеры выполняются на одном наборе
данных и с одинаковыми настройками пула; `-race` для корректности запускается отдельно
от измерения производительности.

В исходном сценарии из [#47](https://github.com/lasofiko/LinkUp/issues/47) при
101 профиле и `limit=1` было зафиксировано 102 запроса для списка профилей с
интересами и 98 вызовов чтения пар. Сейчас соответствующие этапы делают по
одному SQL-запросу. В эти два запроса не входит отдельное чтение профиля
текущего пользователя. Время после изменений следует измерять на том же
стенде приведённым выше PostgreSQL-бенчмарком.

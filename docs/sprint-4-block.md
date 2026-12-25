# Sprint 4: блокировка пользователя

`PUT /v1/me/blocks/{targetID}` берёт actor из `X-Demo-User` middleware.
Положительные ID обязательны, тело и query пусты. Неизвестный участник —
404 `not_found`, неверный ввод — 400 `invalid_request`, блокировка себя —
409 `invalid_transition`. Повтор возвращает 200 без новой записи.
Успех после блокировки взаимной пары:
`{"target_id":2,"liked":true,"liked_by":true,"mutual":false,"blocked":true,"match_id":null}`.

Like, Unlike, Block и GET пары используют один `PairResponse` и accessor
`handler.CurrentUserID`. `liked` и `liked_by` относительны к актору.
`mutual` означает активную взаимность; `match_id` — стабильный строковый
идентификатор канонической пары `"first:second"` (например, `"1:2"`),
поскольку PostgreSQL хранит match по составному первичному ключу.
При отсутствии активной взаимности, включая блокировку, `match_id` равен
`null`. Историческая запись match в БД сохраняется.

Блокировка пары симметрична: после неё никто из двух пользователей не видит
другого в discovery и ни одно направление нового лайка не принимается
(403 `pair_blocked`). Старые направленные лайки остаются для истории, но
`IsMutual()` становится false. У блока нет операции отмены.

Контракт `usecase.BlockStore.Block(ctx, pair)` требует атомарно записать
блокировку и деактивировать match, используя канонический `interaction.Pair`
и тот же протокол блокировки пары, что `ReactService.React`. Текущий
memory-store выполняет это одним изменением состояния под одним lock.
PostgreSQL использует тот же чистый переход `interaction.ApplyBlock` и
одну транзакцию: захват advisory-lock канонической пары, чтение состояния,
вставка строки `pair_blocks` (она означает `blocked=true`), деактивация
`matches.is_active`, COMMIT. При ошибке между INSERT и UPDATE откатятся
оба изменения; старые строки `likes` не изменяются.

## Интеграционные проверки

- `TestPGBlockBeforeMutuality` — блокировка без реакций и после первого лайка.
- `TestPGBlockAfterMutualityAndRepeat` — сохранение обоих лайков,
  неактивный match, отсутствие изменений при повторе.
- `TestPGBlockInvalidInput` — недопустимые ID, отсутствующие участники,
  невалидная каноническая пара без записей в БД.
- `TestPGBlockRollbackOnMatchUpdateFailure` — SQL-триггер прерывает UPDATE
  после INSERT блока; проверяется полный откат и сохранение активного match.
- `TestPGConcurrentLikeVersusBlockBothOrders` — два выделенных соединения,
  барьер после захвата lock первой командой и проверка ожидания второй
  через `pg_locks`. Block → Like: встречный лайк отклоняется; Like → Block:
  созданный match деактивируется. В обоих случаях последующие лайки
  запрещены, HTTP-discovery скрывает обе стороны.

```sh
make db-up
PGPASSWORD='<пароль из .env>' \
  LINKUP_TEST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/linkup_test?sslmode=disable' \
  go test -race ./internal/repository/postgres -run 'TestPG(Block|ConcurrentLikeVersusBlock)' -count=1 -v
```

CI запускает выделенную БД `linkup_test`; при явно указанном
`LINKUP_TEST_DATABASE_URL` недоступность БД считается провалом, а не пропуском.

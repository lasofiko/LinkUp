# Ограничения схемы БД

Каждое ограничение имеет конкретное имя в PostgreSQL: при нарушении драйвер
возвращает SQLSTATE и имя constraint, по которым хранилище отличает ошибку
целостности данных от временного сбоя (`mapError` не оборачивает `23502`,
`23503`, `23505`, `23514` в `ErrTemporary`).

| Таблица | Constraint | SQLSTATE | Какое нарушение запрещено |
|---|---|---|---|
| `users` | `users_pkey` | `23505` | Вставка второго пользователя с тем же `id`. |
| `users` | `users_email_key` | `23505` | Повторение уже занятого `email` (кроме нескольких `NULL`). |
| `users` | `users_name_check` | `23514` | Пустое имя пользователя (`name = ''`). |
| `profiles` | `profiles_pkey` | `23505` | Второй профиль у того же пользователя. |
| `profiles` | `profiles_user_id_fkey` | `23503` | Профиль пользователя, которого нет в `users`. |
| `profiles` | `profiles_version_positive` | `23514` | Нулевая или отрицательная версия профиля (`version < 1`): версии оптимистичной блокировки начинаются с 1. |
| `profile_interests` | `profile_interests_pkey` | `23505` | Повторение одного и того же интереса у одного пользователя. |
| `profile_interests` | `profile_interests_position_key` | `23505` | Две позиции с одинаковым номером `position` у одного профиля (порядок интересов однозначен). |
| `profile_interests` | `profile_interests_user_id_fkey` | `23503` | Интерес, ссылающийся на несуществующий профиль. |
| `profile_interests` | `profile_interests_interest_check` | `23514` | Пустая строка интереса. |
| `profile_interests` | `profile_interests_position_check` | `23514` | Отрицательная позиция (`position < 0`). |
| `interaction_pairs` | `interaction_pairs_pkey` | `23505` | Повторная регистрация той же канонической пары пользователей. |
| `interaction_pairs` | `interaction_pairs_ordered_pair` | `23514` | Неканонический порядок пары (`first_user_id >= second_user_id`): одна пара хранится ровно один раз в виде `(min, max)`. |
| `interaction_pairs` | `interaction_pairs_first_user_id_fkey` / `..._second_user_id_fkey` | `23503` | Ссылка пары на несуществующего пользователя. |
| `interaction_pairs` | `interaction_pairs_match_id_fkey` | `23503` | Ссылка `match_id` на несуществующую строку `matches`. |
| `reactions` | `reactions_pkey` | `23505` | Повторение направленной реакции `(from_user_id, to_user_id)`: один пользователь не может дважды поставить лайк одному и тому же второму. |
| `reactions` | `reactions_no_self` | `23514` | Лайк самого себя (`from_user_id = to_user_id`). |
| `reactions` | `reactions_pair_fkey` | `23503` | Реакция вне зарегистрированной пары `(first_user_id, second_user_id)` или ссылка на несуществующего участника. |
| `reactions` | `reactions_ordered_pair` | `23514` | Неканонический порядок пары в колонках `(first_user_id, second_user_id)`. |
| `reactions` | `reactions_actor_in_pair` | `23514` | **Принадлежность actor паре:** направление `(from_user_id -> to_user_id)` не совпадает ни с `first -> second`, ни с `second -> first` — реакция записана от имени третьего пользователя. |
| `matches` | `matches_pkey` | `23505` | Повторение суррогатного `id` match. |
| `matches` | `matches_pair_key` | `23505` | Вторая строка `matches` для той же канонической пары: взаимность реактивирует существующую строку, а не создаёт дубликат. |
| `matches` | `matches_ordered_pair` | `23514` | Неканонический порядок пары в `matches`. |
| `matches` | `matches_first_user_id_fkey` / `..._second_user_id_fkey` | `23503` | Match для несуществующего пользователя. |
| `matches` | `matches_is_active_not_null` | `23502` | Match без явного статуса активности `is_active`. |

Проверки: `TestConstraints` (`internal/repository/postgres/constraints_test.go`)
для ключевых ограничений проверяет одновременно SQLSTATE и имя constraint.
Протокол транзакций (`BeginTx` → `INSERT ON CONFLICT` → `SELECT ... FOR UPDATE`
→ проверки → diff → `Commit`) и различение неизвестного COMMIT и подтверждённого
отката описаны в [sprint-5-pair-protocol.md](sprint-5-pair-protocol.md).

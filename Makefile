COMPOSE := docker compose

.PHONY: db-up db-down db-reset-test run test

db-up: ## Поднять PostgreSQL (основная БД linkup + тестовая linkup_test)
	$(COMPOSE) up -d --wait

db-down: ## Остановить PostgreSQL (данные сохраняются в volume)
	$(COMPOSE) down

db-reset-test: ## Полностью пересоздать ТОЛЬКО тестовую БД linkup_test
	$(COMPOSE) exec postgres psql -U postgres -d postgres \
		-c "DROP DATABASE IF EXISTS linkup_test" \
		-c "CREATE DATABASE linkup_test"

run: ## Запустить сервер с PostgreSQL-хранилищем пар
	LINKUP_STORE=postgres go run ./cmd/linkup

test: ## Запустить все тесты (PG-тесты пропускаются, если БД недоступна)
	go test ./...

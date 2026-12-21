COMPOSE := docker compose
LINKUP_TEST_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/linkup_test?sslmode=disable

.PHONY: db-up db-down db-reset-test run test accept-mvp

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

test: ## Запустить все тесты (PostgreSQL обязательна)
	LINKUP_TEST_DATABASE_URL='$(LINKUP_TEST_DATABASE_URL)' go test ./...

accept-mvp: ## Полная приёмка на реальной тестовой БД, HTTP и RPC
	LINKUP_TEST_DATABASE_URL='$(LINKUP_TEST_DATABASE_URL)' LINKUP_ACCEPT_MVP=1 go test -race -p 1 ./... -count=1 -v

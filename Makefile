COMPOSE := docker compose
LINKUP_TEST_DATABASE_URL ?= postgres://postgres@127.0.0.1:5432/linkup_test?sslmode=disable

.PHONY: db-up db-down db-reset-test migrate fixtures migrate-check ready stack-up stack-down run test accept-mvp proto

db-up: ## Поднять только PostgreSQL (основная БД linkup + тестовая linkup_test)
	$(COMPOSE) up -d --wait postgres

db-down: ## Остановить стенд (данные сохраняются в volume)
	$(COMPOSE) down

db-reset-test: ## Полностью пересоздать ТОЛЬКО тестовую БД linkup_test
	$(COMPOSE) exec postgres psql -U postgres -d postgres \
		-c "DROP DATABASE IF EXISTS linkup_test" \
		-c "CREATE DATABASE linkup_test"

stack-up: ## Поднять стенд с миграциями и демопользователями
	$(COMPOSE) up -d --build --wait postgres profile-api
	$(COMPOSE) run --build --rm --no-deps migrate
	$(COMPOSE) run --build --rm --no-deps fixtures -demo-only
	$(COMPOSE) up -d --build --wait backend
	$(COMPOSE) up -d --build --wait ranking

migrate: ## Применить миграции отдельной командой
	$(COMPOSE) run --rm --no-deps migrate

migrate-check: ## Проверить наличие схемы без применения миграций
	$(COMPOSE) run --rm --no-deps migrate -check

fixtures: ## Загрузить фикстуры приёмки (подходящий/исключаемые, лайк, match, блок)
	$(COMPOSE) run --rm --no-deps fixtures

ready: ## Проверить /live и /ready запущенного backend
	@curl -fsS http://127.0.0.1:8080/live && echo
	@curl -fsS http://127.0.0.1:8080/ready && echo

run: ## Запустить backend локально (миграции заранее: make migrate)
	LINKUP_STORE=postgres go run ./cmd/linkup

test: ## Запустить все тесты (PostgreSQL обязательна)
	LINKUP_TEST_DATABASE_URL='$(LINKUP_TEST_DATABASE_URL)' go test ./...

accept-mvp: ## Полная приёмка на реальной тестовой БД, HTTP и RPC
	LINKUP_TEST_DATABASE_URL='$(LINKUP_TEST_DATABASE_URL)' LINKUP_ACCEPT_MVP=1 go test -race -p 1 ./... -count=1 -v

proto: ## Regenerate version-pinned ranking Protobuf Go bindings (needs protoc + bash)
	bash scripts/gen-ranking-proto.sh

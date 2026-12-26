TEST_DB = postgres://postgres:test@127.0.0.1:55432/postgres

.PHONY: up down samples test test-backend test-frontend
up: ; docker compose up -d --build
down: ; docker compose down
samples: ; docker compose exec backend traceagent-replay
test: test-backend test-frontend
test-backend:
	docker run -d --rm --name traceagent-test-db -e POSTGRES_PASSWORD=test -p 127.0.0.1:55432:5432 --tmpfs /var/lib/postgresql/data postgres:15
	cd backend && go vet ./... && TEST_DATABASE_URL=$(TEST_DB) go test -race -count=1 ./...; s=$$?; docker stop traceagent-test-db; exit $$s
test-frontend: ; cd frontend && npm run typecheck && npm test

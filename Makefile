COMPOSE := docker-compose -f deploy/docker/docker-compose.yml
SOFA_TEST_DATABASE_URL ?= postgres://sofa:sofa@127.0.0.1:5432/sofa_test?sslmode=disable

.PHONY: infra-up infra-down infra-status infra-config test test-go test-web build-web build dev

infra-config:
	$(COMPOSE) config -q

infra-up:
	$(COMPOSE) up -d --wait

infra-down:
	$(COMPOSE) down

infra-status:
	$(COMPOSE) ps

test-go: build-web
	SOFA_TEST_DATABASE_URL="$(SOFA_TEST_DATABASE_URL)" go test -v -race ./...

test-web:
	cd web && npm test -- --run

test: test-go test-web

build-web:
	cd web && (test -x node_modules/.bin/tsc || npm ci) && npm run build

build: build-web
	go build -o bin/sofa ./cmd/sofa

dev:
	go run ./cmd/sofa serve

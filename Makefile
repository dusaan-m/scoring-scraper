TEMPL := $(shell command -v templ || echo "mise x -- templ")
TAILWIND := $(shell command -v tailwindcss || echo "./bin/tailwindcss")

.PHONY: dev templ tailwind tailwind-build assets test test-race vet build build-linux clean docker docker-up docker-down

dev:
	go run ./cmd/server

templ:
	$(TEMPL) generate

tailwind:
	$(TAILWIND) -i ./internal/web/assets/css/input.css -o ./internal/web/assets/css/output.css --watch

tailwind-build:
	$(TAILWIND) -i ./internal/web/assets/css/input.css -o ./internal/web/assets/css/output.css --minify

assets: templ tailwind-build

test:
	go test ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

build:
	mkdir -p bin
	go build -o bin/scoring-scraper ./cmd/server

build-linux:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/scoring-scraper ./cmd/server

clean:
	rm -rf bin tmp coverage.out

docker:
	docker build -f deploy/Dockerfile -t scoring-scraper .

docker-up:
	docker compose --env-file .env -f deploy/docker-compose.yml up -d --build

docker-down:
	docker compose --env-file .env -f deploy/docker-compose.yml down

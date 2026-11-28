.PHONY: dev templ tailwind test test-race vet build build-linux clean docker

dev:
	go run ./cmd/server

templ:
	templ generate

tailwind:
	tailwindcss -i ./internal/web/assets/css/input.css -o ./internal/web/assets/css/output.css --watch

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
	docker build -t scoring-scraper .

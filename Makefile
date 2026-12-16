.PHONY: check go-check lint test cover sim mongo record trace

check: go-check

go-check: lint test

lint:
	gofmt -l . | (! grep .)
	go vet ./...
	golangci-lint run ./...

test:
	go test -race ./...

cover:
	go test -race -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

mongo:
	docker compose up -d --wait

# Re-records model answers through the signed-in claude CLI; the site replays them for free.
record:
	go run ./cmd/record

trace:
	go run ./cmd/trace

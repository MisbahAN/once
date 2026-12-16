.PHONY: check go-check lint test cover sim mongo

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

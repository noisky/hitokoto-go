APP_NAME := hitokoto-go
BIN_DIR := bin

.PHONY: run build build-linux build-linux-arm64 test tidy docker-build docker-up

run:
	go run ./cmd/server

build:
	go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME) ./cmd/server

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME) ./cmd/server

build-linux-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME) ./cmd/server

test:
	go test -v -count=1 ./...

tidy:
	go mod tidy

docker-build:
	docker build -t $(APP_NAME)-runtime:latest .

docker-up:
	docker compose up -d

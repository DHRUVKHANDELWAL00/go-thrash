.PHONY: 
	run build test lint fmt

run:
	go run ./cmd/server

build:
	go build -o bin/server ./cmd/server

test:
	 go test -race ./...

lint:
	golangci-lint run

fmt: 
	golangci-lint fmt
	

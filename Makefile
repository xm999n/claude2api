.PHONY: build clean run

build:
	go build -ldflags="-s -w" -o claude2api ./cmd/server

run:
	go run ./cmd/server

clean:
	rm -f claude2api

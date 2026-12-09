.PHONY: build clean run

BINARY ?= claude2api
LDFLAGS ?= -s -w

build:
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/server

run:
	go run ./cmd/server

clean:
	rm -f $(BINARY)
.PHONY: build test run clean docker

BINARY := opencode-proxy-server

build:
	go build -ldflags "-s -w" -o $(BINARY) .

test:
	go test ./...

run: build
	./$(BINARY) -config config.json

clean:
	rm -f $(BINARY)

docker:
	docker build -t opencode-proxy-server:latest .

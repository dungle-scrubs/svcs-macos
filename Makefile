.PHONY: build test vet smoke clean

BIN := svcs
PKG := ./cmd/svcs

build:
	go build -o $(BIN) $(PKG)

test:
	go test ./...

vet:
	go vet ./...

# Smoke: build, then verify --help exits 0 and lists all 8 commands.
smoke: build
	@./scripts/smoke-help.sh

clean:
	rm -f $(BIN)

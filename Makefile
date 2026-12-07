.PHONY: all build check test clean validate-up validate-smoke validate-all validate-down validate-ps validate-logs

all: build

# Validate strict .gsx components and run Go vet
check:
	go vet ./...
	@if command -v gosx >/dev/null 2>&1; then gosx check ./internal/gosxui/gsxsrc/chrome.gsx; fi

# Run full Go test suite (API, Graft/Git wire protocols, dynamic bespoke grammars, GoSX UI)
test:
	TMPDIR=/tmp go test -race ./...

# Build the single pure-Go GoSX Orchard binary (UI + API + Graft + Git + MCP)
build:
	CGO_ENABLED=0 go build -ldflags="-s -w" -o orchard ./cmd/orchard

clean:
	rm -rf orchard

validate-up:
	./scripts/validate-isolated.sh up

validate-smoke:
	./scripts/validate-isolated.sh smoke

validate-all:
	./scripts/validate-isolated.sh all

validate-down:
	./scripts/validate-isolated.sh down

validate-ps:
	./scripts/validate-isolated.sh ps

validate-logs:
	./scripts/validate-isolated.sh logs

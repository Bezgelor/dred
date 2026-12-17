# DRED: build, test and lint. Needs Go 1.26 or newer; no cgo.
GO      ?= go
GOFLAGS ?=

.PHONY: all build test test-race lint fmt e2e run stub clean

all: lint test build

build:
	CGO_ENABLED=0 $(GO) build $(GOFLAGS) -trimpath -o bin/dred ./cmd/dred
	CGO_ENABLED=0 $(GO) build $(GOFLAGS) -trimpath -o bin/oidcstub ./cmd/oidcstub

test:
	$(GO) test $(GOFLAGS) -count=1 ./...

# The race detector needs cgo and a C compiler.
test-race:
	CGO_ENABLED=1 $(GO) test $(GOFLAGS) -race -count=1 ./...

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet $(GOFLAGS) ./...

fmt:
	gofmt -w .

# End to end with the real binaries and the stub provider (needs curl).
e2e: build
	sh scripts/e2e.sh

# Local trial: the stub provider in one terminal (make stub), DRED in another (make run).
run: build
	DRED_CONFIG=dred.example.json bin/dred serve

stub: build
	bin/oidcstub -addr 127.0.0.1:9000

clean:
	$(GO) clean
	rm -f bin/dred bin/oidcstub

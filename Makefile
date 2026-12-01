GO      ?= go
VERSION ?= dev
LDFLAGS  = -s -w -X main.version=$(VERSION)
BUILD    = CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)"

.PHONY: build build-windows build-linux vet test test-race clean

build:
	$(BUILD) -o bin/wakelet ./cmd/wakelet

build-windows:
	GOOS=windows GOARCH=amd64 $(BUILD) -o dist/wakelet-windows-amd64.exe ./cmd/wakelet

build-linux:
	GOOS=linux GOARCH=amd64 $(BUILD) -o dist/wakelet-linux-amd64 ./cmd/wakelet

vet:
	$(GO) vet ./...
	GOOS=windows $(GO) vet ./...

test-race:
	CGO_ENABLED=1 $(GO) test -race ./...

test:
	@CC="$$($(GO) env CC)"; \
	if command -v "$$CC" >/dev/null 2>&1 || command -v gcc >/dev/null 2>&1 || command -v cc >/dev/null 2>&1; then \
		CGO_ENABLED=1 $(GO) test -race ./...; \
	else \
		echo "race detector skipped: no C compiler"; \
		$(GO) test ./...; \
	fi

clean:
	rm -rf bin dist

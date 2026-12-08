VERSION ?= dev
IMAGE ?= bookorbit-reconciler:$(VERSION)

.PHONY: build test vet fmt image e2e up down spec snapshot schema all clean

all: fmt vet test build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/bookorbit-reconciler ./cmd/bookorbit-reconciler

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w cmd internal e2e

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

up:
	./tools/spec/fresh.sh

down:
	docker compose -f tools/spec/compose.yml down -v

e2e:
	BOOKORBIT_E2E=1 go test ./e2e/ -count=1 -timeout 25m -v

spec: up
	go run ./cmd/bookorbit-spec

snapshot: up
	go run ./cmd/bookorbit-capture
	$(MAKE) schema

schema: build
	./bin/bookorbit-reconciler schema > schema/config.schema.json

clean:
	rm -rf bin

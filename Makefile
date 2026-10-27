GO ?= go
.PHONY: build test up down demo bench
build:
	mkdir -p bin
	$(GO) build -buildvcs=false -o bin/recoflow ./cmd/recoflow
test:
	$(GO) test -race ./...
	cd ranker && python3 -m unittest -v
up:
	docker compose up --build -d
down:
	docker compose down
demo:
	python3 scripts/demo.py
bench:
	docker compose run --rm load

# Makefile: shortcuts for the commands we run all the time.
# Usage:   make <target>      for example:   make test
#
# NOTE: the indented lines under each target MUST start with a TAB, not spaces.

# .PHONY says "these are command names, not real files".
.PHONY: all test test-v fmt fmt-check vet build check smoke

# `make` with no target runs the first one: the full check.
all: check

# Run every test in every package (the ./... means "this folder and all below").
# Go runs different packages in parallel automatically.
test:
	go test ./...

# Same, but force a real re-run (ignore the cache) and print each test name.
test-v:
	go test -count=1 -v ./...

# Fix formatting in place.
fmt:
	gofmt -w ./cmd ./internal

# List files that are badly formatted (prints nothing when all is fine).
fmt-check:
	gofmt -l ./cmd ./internal

# Look for suspicious code the compiler allows.
vet:
	go vet ./...

# Make sure everything compiles.
build:
	go build ./...

# The one command to run before every commit: format list, vet, build, test.
check: fmt-check vet build test

# End-to-end check of a RUNNING server with real HTTP requests (the curl tests).
# Start the server first in another terminal:  go run ./cmd/mo-server
smoke:
	powershell -NoProfile -ExecutionPolicy Bypass -File scripts/smoke.ps1
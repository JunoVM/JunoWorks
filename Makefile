# Copyright 2026, Dario Casalinuovo.
# SPDX-License-Identifier: LGPL-2.1-or-later

GO ?= go
JUNO_BIN ?= $(CURDIR)/.testbin/juno
JUNO_INIT ?= $(CURDIR)/.testbin/juno-init
JUNOCODE_BIN ?= $(CURDIR)/.testbin/junocode

.PHONY: build test test-it vet clean demo

build:
	$(GO) build -o bin/ ./cmd/...

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

# integration tests start real cells: they need juno (and juno-init) built
# elsewhere; copy them to .testbin/ or pass JUNO_BIN and JUNO_INIT
test-it:
	JUNOWORKS_IT=1 JUNOCODE_BIN=$(JUNOCODE_BIN) JUNO_BIN=$(JUNO_BIN) JUNO_INIT=$(JUNO_INIT) $(GO) test -count=1 ./...

clean:
	$(GO) clean -testcache

# local demo: needs juno, juno-init and junocode in .testbin/ (or JUNO_BIN,
# JUNO_INIT, JUNOCODE_BIN); the key stays in your junocode secrets directory
demo:
	sh scripts/demo.sh

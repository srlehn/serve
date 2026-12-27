# serve - file server with QR-code transfer.
#
# The browser decoders are compiled to wasm and embedded in the binary.

# Go toolchain: an explicit $GO, otherwise go. Exported so
# wasm/generate.go picks the same toolchain for the wasm build and the
# matching wasm_exec.js it copies out.
GO ?= go
export GO

# jabcode's SIMD decode kernels sit behind the goexperiment.simd build
# tag (scalar fallback otherwise); GOEXPERIMENT=simd enables them in the
# host serve binary. Exported so every go invocation here agrees (the
# wasm build carries it inertly - SIMD is arch-gated off js/wasm).
GOEXPERIMENT ?= simd
export GOEXPERIMENT

UPX ?= upx
WASM_OPT ?= wasm-opt
export WASM_OPT

# Flags for every final/release Go build: strip the symbol table and
# DWARF debug info (-s -w) and drop absolute build paths for a
# reproducible binary (-trimpath). CGO_ENABLED=0 (set per recipe)
# links a static, dependency-free executable. The embedded wasm is
# built with the same -trimpath/-s/-w in wasm/generate.go.
GOFLAGS_RELEASE := -trimpath -ldflags='-s -w'

# Keep the host, scanner WASM and standalone sender on the same color modes.
JAB_TAGS := jabcode_non_iso_encode,jabcode_high_color
WASM     := wasm/qrstream.wasm wasm/jabstream.wasm wasm/wasm_exec.js

.PHONY: all wasm build build-compressed run serve test static-html clean

all: build-compressed

# An untagged go generate can leave ISO-only assets at the same paths.
wasm:
	$(GO) generate -tags=$(JAB_TAGS)

build: wasm
	CGO_ENABLED=0 $(GO) build $(GOFLAGS_RELEASE) -tags=$(JAB_TAGS) -o serve .

build-compressed: build
	$(UPX) --ultra-brute serve

run: wasm
	$(GO) run -tags=$(JAB_TAGS) . webui

# A session with all diagnostics on. Only a build with the serve_debug tag has
# them, so it is a binary of its own beside the one of build. Each run gets a
# directory of its own under $SERVE_RUN_DIR, and with $SERVE_RUN_SCRIPT it
# leads test runs. It offers the scripts in $SERVE_RUN_LISTS to an app
# that leads its own. It serves $SERVE_DIR, as whoever reaches it can replace
# any served file, and in the checkout that is this one too. Uploads that name no
# folder, such as the results of runs that an app led, go to $SERVE_UPLOAD_DIR if
# it is set. .env may set all five, and the environment wins. The run's mkdir goes
# without -p so that it fails on a directory that exists, and no run writes into
# the files of another. With pipefail the target fails if serve does, and not only
# if tee does.
serve: SHELL := bash
serve: wasm
	CGO_ENABLED=0 $(GO) build $(GOFLAGS_RELEASE) -tags=$(JAB_TAGS),serve_debug -o serve-debug .
	@set -o pipefail; served=$$SERVE_DIR; uploads=$$SERVE_UPLOAD_DIR; dir=$$SERVE_RUN_DIR; script=$$SERVE_RUN_SCRIPT; lists=$$SERVE_RUN_LISTS; [ ! -f .env ] || . ./.env; \
	served=$${served:-$$SERVE_DIR}; uploads=$${uploads:-$$SERVE_UPLOAD_DIR}; SERVE_RUN_DIR=$${dir:-$$SERVE_RUN_DIR}; script=$${script:-$$SERVE_RUN_SCRIPT}; lists=$${lists:-$$SERVE_RUN_LISTS}; \
	checkout=$$PWD; absolute() { case $$1 in ''|/*) echo "$$1";; *) echo "$$checkout/$$1";; esac; }; \
	script=$$(absolute "$$script"); lists=$$(absolute "$$lists"); served=$$(absolute "$${served:-.}"); uploads=$$(absolute "$$uploads"); \
	[ -d "$$served" ] || { echo "SERVE_DIR: $$served is no directory" >&2; exit 1; }; \
	mkdir -p "$${SERVE_RUN_DIR:?must name the directory that takes the runs}" $${uploads:+"$$uploads"} && \
	time=$$(date +%Y.%m.%d_%T) && run="$$(absolute "$$SERVE_RUN_DIR")/$$time" && mkdir "$$run" && mkdir "$$run/log" && cd "$$served" && \
	"$$checkout/serve-debug" webui --browser-log --tls-key ~/.config/serve/tls/key.pem --tls-cert ~/.config/serve/tls/cert.pem --decoder-diag "$$run/diag/" --store-frames "$$run/frames/" $${script:+--run-script "$$script"} $${lists:+--run-lists "$$lists"} $${uploads:+--upload-dir "$$uploads"} 2>&1 | tee "$$run/log/serve_session_$$time.log"

test: wasm
	$(GO) vet -tags=$(JAB_TAGS) ./...
	$(GO) test -tags=$(JAB_TAGS) ./...
	$(GO) vet -tags=$(JAB_TAGS),serve_debug .
	$(GO) test -tags=$(JAB_TAGS),serve_debug .

static-html:
	$(GO) run -tags=$(JAB_TAGS) ./standalone

clean:
	rm -f -- serve serve-debug serve.upx serve.[0-9][0-9][0-9] $(WASM) wasm/send.wasm serve.html

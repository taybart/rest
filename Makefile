rest:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o rest ./cmd/rest

linux-amd64:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o rest-linux-amd64 ./cmd/rest

install:
	CGO_ENABLED=0 go install -trimpath -ldflags="-s -w" ./cmd/rest

wasm:
	GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/rest.wasm ./cmd/wasm
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" web/

serve-wasm: wasm
	go run ./cmd/rest -s -d ./web -a localhost:8000

# Update the corvid that's in rest (corvid = true) from a build of ../corvid
corvid:
	rm -f corvid/js/*.js.gz
	for f in ../corvid/dist/*.js; do gzip -9nc "$$f" > "corvid/js/$$(basename "$$f").gz"; done

# Regenerate gomod2nix.toml after changing go.mod/go.sum
# (uses nix if installed, otherwise a python equivalent that only needs go)
nix-lock:
	@if command -v nix >/dev/null 2>&1; then \
		nix run .#gomod2nix -- generate; \
	else \
		python3 -I scripts/gomod2nix.py; \
	fi

.PHONY: rest linux-amd64 wasm serve-wasm corvid nix-lock

default: rest

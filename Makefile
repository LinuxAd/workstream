# Vite needs a newer Node than some machines have on the PATH. Use an nvm copy if so.
NODE_OK := $(shell node -e 'const [a,b]=process.versions.node.split(".").map(Number);console.log(a>22||(a==22&&b>=12)?1:0)' 2>/dev/null)
ifneq ($(NODE_OK),1)
NODE_BIN := $(lastword $(sort $(wildcard $(HOME)/.local/share/nvm/v2[2-9].*/bin $(HOME)/.nvm/versions/node/v2[2-9].*/bin)))
export PATH := $(NODE_BIN):$(PATH)
endif

.PHONY: build run install test smoke dev clean

build: web/node_modules ## Build the single binary
	cd web && npm run build
	touch web/dist/.gitkeep
	go build -o workstream .

run: build ## Build and start
	./workstream

install: build ## Put workstream in ~/.local/bin
	mkdir -p $(HOME)/.local/bin
	install -m 755 workstream $(HOME)/.local/bin/workstream

test: web/node_modules
	go vet ./...
	go test -race ./...
	cd web && npx tsc --noEmit && npm test

smoke: build ## Load the main pages in headless Chrome, using a separate copy of the app
	node scripts/smoke.mjs

dev: web/node_modules ## Frontend with live reload on :5173, using the server on :4400
	cd web && npm run dev

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci --no-fund --no-audit
	touch web/node_modules

clean:
	rm -rf workstream web/node_modules web/dist/*

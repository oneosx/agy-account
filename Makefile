.PHONY: build build-all test install-bin install-plugin validate clean

BIN_DIR := bin
INSTALL_BIN ?= $(HOME)/.local/bin/agy-account
PLUGIN_DIR ?= $(HOME)/.gemini/config/plugins/agy-account

build:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o $(BIN_DIR)/agy-account ./cmd/agy-account

build-all:
	./scripts/build.sh

test:
	go test -v -race ./...

install-bin: build
	@mkdir -p $(dir $(INSTALL_BIN))
	cp $(BIN_DIR)/agy-account $(INSTALL_BIN).tmp
	chmod 0755 $(INSTALL_BIN).tmp
	mv -f $(INSTALL_BIN).tmp $(INSTALL_BIN)

install-plugin: build-all
	@mkdir -p $(PLUGIN_DIR)/bin
	rm -rf $(PLUGIN_DIR)/skills $(PLUGIN_DIR)/assets
	cp -R plugin.json mcp_config.json hooks.json skills scripts assets $(PLUGIN_DIR)/
	@for f in $(BIN_DIR)/*; do \
		base=$$(basename "$$f"); \
		cp "$$f" "$(PLUGIN_DIR)/bin/$$base.tmp" && \
		chmod 0755 "$(PLUGIN_DIR)/bin/$$base.tmp" && \
		mv -f "$(PLUGIN_DIR)/bin/$$base.tmp" "$(PLUGIN_DIR)/bin/$$base"; \
	done

validate:
	agy plugin validate --strict .

clean:
	rm -rf $(BIN_DIR)

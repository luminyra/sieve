GO ?= go
COVER_MIN ?= 95
COUNT ?= 10
FUZZTIME ?= 5s
MODULES := . integration
export GOWORK := off

.DEFAULT_GOAL := help
.PHONY: help fmt fmt-check tidy vet fix test cover fuzz check vuln bench integration

help: ## List targets
	@awk 'BEGIN { FS = ":.*## " } /^[a-z-]+:.*## / { printf "  %-12s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

define in_modules
	@set -e; for module in $(MODULES); do (cd "$$module" && $(1)); done
endef

fmt: ## Format Go files
	gofmt -w .

fmt-check: ## Check formatting
	@test -z "$$(gofmt -l .)"

TIDY = GOWORK=off $(GO) mod tidy -diff

tidy: ## Verify module metadata against the selected dependencies
	$(call in_modules,$(TIDY))

vet: ## Run static analysis in every module
	$(call in_modules,$(GO) vet ./...)

fix: ## Fail if go fix would change a file in any module (the CI gate)
	@status=0; for mod in $$(find . -name go.mod -not -path './.git/*' | sort); do \
		dir=$$(dirname "$$mod"); out=$$(cd "$$dir" && $(GO) fix -diff ./...) || status=1; \
		if [ -n "$$out" ]; then printf '%s\n' "$$out"; status=1; fi; \
	done; exit $$status

test: ## Run tests
	$(call in_modules,$(GO) test -count=1 ./...)

# The integration module compares the SQL with matching in memory on SQLite.
cover: ## Verify coverage of the root module, and test every module, with randomized race tests
	@set -eu; tmp=$$(mktemp -d); trap 'rm -r "$$tmp"' EXIT; \
	$(GO) test -race -shuffle=on -count=1 -coverpkg=. -coverprofile="$$tmp/cover" .; \
	$(GO) tool cover -func="$$tmp/cover" | awk -v min="$(COVER_MIN)" '/^total:/ { print; exit ($$NF+0 < min) }'; \
	cd integration && $(GO) test -race -shuffle=on -count=1 ./...

# Shortening each new input would take most of a short run.
fuzz: ## Fuzz parsing and compiling for FUZZTIME each
	$(GO) test -run='^$$' -fuzz='^FuzzParse$$' -fuzztime=$(FUZZTIME) -fuzzminimizetime=10x .
	$(GO) test -run='^$$' -fuzz='^FuzzCompile$$' -fuzztime=$(FUZZTIME) -fuzzminimizetime=10x .

integration: ## Run the differential suites on SQLite, PostgreSQL and MySQL in disposable containers
	GO="$(GO)" ./scripts/integration.sh

vuln: ## Scan for reachable vulnerabilities
	$(call in_modules,govulncheck ./...)


check: fmt-check tidy vet fix cover fuzz ## Run the repository checks

bench: ## Benchmark compiling and matching
	$(GO) test -run='^$$' -bench=. -benchmem -count=$(COUNT) .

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
	@files="$$(gofmt -l .)" || exit 1; \
	test -z "$$files" || { echo "Run gofmt on:"; echo "$$files"; exit 1; }

TIDY = GOWORK=off $(GO) mod tidy -diff

tidy: ## Verify module metadata against the selected dependencies
	$(call in_modules,$(TIDY))

vet: ## Run static analysis in every module
	$(call in_modules,$(GO) vet ./...)

fix: ## Fail if go fix would change a file in any module (the CI gate)
	@test -f go.mod && find . -name go.mod -not -path './.git/*' -exec sh -c ' \
		status=0; for mod do \
			dir=$${mod%/*}; out=$$(cd "$$dir" && $(GO) fix -diff ./...) || status=1; \
			if [ -n "$$out" ]; then printf "%s\n" "$$out"; status=1; fi; \
		done; exit $$status' sh {} +

test: ## Run tests
	$(call in_modules,$(GO) test -count=1 ./...)

# The integration module compares the SQL with matching in memory on SQLite.
# Combining -race and -cover forces costly atomic counters in hot loops.
cover: ## Run shuffled race tests in every module and verify root coverage
	$(GO) test -race -shuffle=on -count=1 .
	@set -eu; tmp=$$(mktemp -d); trap 'rm -r "$$tmp"' EXIT; \
	$(GO) test -shuffle=on -count=1 -coverpkg=. -coverprofile="$$tmp/cover" .; \
	$(GO) tool cover -func="$$tmp/cover" > "$$tmp/report"; \
	awk -v min="$(COVER_MIN)" '/^total:/ { print; ok = ($$NF+0 >= min) } END { exit !ok }' "$$tmp/report"; \
	cd integration && $(GO) test -race -shuffle=on -count=1 ./...

# Shortening each new input would take most of a short run.
# Discover targets in the compiled test binary. Go only warns for unmatched -fuzz.
fuzz: export FUZZ_RUN = sh -ec 'names=$$("$$1" -test.list=^Fuzz); \
	[ -n "$$names" ] || { echo "No fuzz targets found" >&2; exit 1; }; \
	for name in $${FUZZ:-$$names}; do \
		echo "$$names" | grep -Fx -- "$$name" || { echo "Unknown fuzz target $$name" >&2; exit 1; }; \
		"$$@" -test.fuzz="^$$name$$"; \
	done' fuzz
fuzz: ## Fuzz parsing and compiling for FUZZTIME each
	$(GO) test -exec="$$FUZZ_RUN" -run='^$$' -fuzz=. -fuzztime=$(FUZZTIME) -fuzzminimizetime=10x .

integration: ## Run the differential suites on SQLite, PostgreSQL and MySQL in disposable containers
	GO="$(GO)" ./scripts/integration.sh

vuln: ## Scan for reachable vulnerabilities
	$(call in_modules,govulncheck ./...)


check: fmt-check tidy vet fix cover fuzz ## Run the repository checks

bench: ## Benchmark compiling and matching
	$(GO) test -run='^$$' -bench=. -benchmem -count=$(COUNT) .

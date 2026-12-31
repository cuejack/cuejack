GO ?= go
CHECK_GO = env GO="$(GO)" scripts/go-check.sh
PYTHON ?= python3
# The date of the last release, and the commit of a build after it.
VERSION ?= $(shell scripts/version.sh 2>/dev/null || echo dev)

# Development checks take a slot in one of two machine-wide lanes that
# every checkout and worktree of this repository shares (scripts/heavyslot;
# `make help` prints the rule). The lane follows the cost:
#   light (one slot for each 3 CPUs, at least three): make check, a RUN-filtered make test, menubar-shots;
#   heavy (one slot for each 6 CPUs and 20 GiB of memory, at least one;
#     with two or more, each holder's Go gets half the CPUs): make test of
#     whole packages or the module, make race, smoke and any timed measurement.
# LANE=light|heavy overrides the default of make test and make race. A
# waiter prints its place and who holds the lane when it starts to wait and
# each minute. URGENT=1 puts a waiter ahead of every waiter that is not
# urgent (it never stops a holder). Each hold has a bound (HOLD, per target
# below); past it the helper ends the command's own process group, frees
# the slot and says so to the waiters. HEAVY_CHECK_PARALLEL=1 runs without
# a slot. The helper is built (cached) and run directly, so the check's exit
# status passes through. A prerequisite takes
# and frees its slot before its dependent takes one.
URGENT_FLAG = $(if $(filter 1,$(URGENT)),-urgent)
HOLD ?= 30m
# A heavy hold first checks the Go build cache: above GOCACHE_MAX_MIB it
# removes the entries no go command used for 12 hours.
GOCACHE_MAX_MIB ?= 40960
CACHE_FLAG = -gocache-max-mib $(GOCACHE_MAX_MIB)
SLOT = bin/heavyslot -target $@ -lane heavy -max-hold $(HOLD) $(CACHE_FLAG) $(URGENT_FLAG) --
LIGHT_SLOT = bin/heavyslot -target $@ -lane light -max-hold $(HOLD) $(URGENT_FLAG) --
# Hold bounds from measured runs:
# make check took up to 378 s, a fresh make test 520 s at load 99, a fresh
# make race 1068 s; each bound is about twice the longest, and the package
# timeouts end a hung test before it.
check: HOLD = 15m
test: HOLD = 20m
race: HOLD = 40m
# make test and make race take a package list, PKGS="./internal/task
# ./internal/executor" (default: the whole module), and a test name
# pattern, RUN=TestX. A package's time limit only ends a hang: make test has
# go's 10 minutes, make race its own, which internal/local needed under load.
PKGS ?= ./...
RUN ?=
RUN_FLAG = $(if $(RUN),-run '$(RUN)')
TEST_LANE = $(or $(LANE),$(if $(RUN),light,heavy))
RACE_TIMEOUT = 1200s
# The work loop (a worker or reviewer before it reports) uses Go's test
# cache: a package whose code and Go-visible inputs did not change since it
# passed is not run again, so a whole-module make test finds what a change
# breaks in other packages at the cost of the packages it touches. The
# cache does not see what a child process inherits (environment, files
# outside the module, the tool's own version): a cached pass is not proof.
# GATE_FRESH=1 runs every package again (-count=1).
FRESH_FLAG = $(if $(filter 1,$(GATE_FRESH)),-count=1)
# COUNT=N runs the selected tests N times in one process (-count=N), the
# repeat form for a flaky test: make race PKGS=./internal/x RUN=TestY COUNT=50.
COUNT_FLAG = $(if $(COUNT),-count=$(COUNT))
# go test -json goes through the helper, which shows it as go test's text.
# A failed package is printed with its wall time and load; it is marked as
# failed under load only when Go reported that it timed out and the load
# was above twice the CPUs, with the command that reruns it alone; it
# reruns nothing itself.
GOTEST_SLOT = bin/heavyslot -target $@ -json -max-hold $(HOLD) $(CACHE_FLAG) -rerun "make $@ LANE=heavy PKGS="

.PHONY: help heavyslot build sign app fmt check test race smoke relay-test menubar-shots archmap
# The lanes by cost, for agents that choose a command.
help:
	@echo 'Lanes (scripts/heavyslot), by cost:'
	@echo '  light (one slot for each 3 CPUs, at least three): make check; make test PKGS=... RUN=TestX (a RUN-filtered set); menubar-shots'
	@echo '  heavy (one slot for each 6 CPUs and 20 GiB of memory): make test of whole packages or ./...; make race; smoke; timed measurements'
heavyslot:
	$(CHECK_GO) build -o bin/heavyslot ./scripts/heavyslot
build:
	$(CHECK_GO) build -ldflags "-X main.version=$(VERSION)" -o bin/cuejack ./cmd/cuejack
# The deployed build: signed (scripts/sign.sh says with which identity)
# with the stable identifier dev.cuejack.mac, so macOS keeps its
# permissions.
sign: build
	scripts/sign.sh bin/cuejack
# Signed with $(APP_SIGN_IDENTITY), else the team's Developer ID, else the
# local identity (scripts/build-app.sh says which); APP_SIGN=0 signs nothing.
app:
	GO="$(GO)" VERSION="$(VERSION)" scripts/build-app.sh
fmt:
	gofmt -w cmd internal integrations scripts
# The check's commands. The
# script tests are not here: scripts/affected.py CHECK_SCRIPTS lists them,
# and --run-check-scripts runs them ($(1): its arguments).
CHECK_RECIPE = test -z "$$(gofmt -l cmd internal integrations scripts)"; \
	$(CHECK_GO) vet ./...; \
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(CHECK_GO) vet ./...; \
	$(PYTHON) scripts/check-docs.py; \
	GO="$(GO)" $(PYTHON) scripts/notices.py --check; \
	$(PRIVATE_CHECKS) \
	$(CHECK_GO) run ./scripts/archmap -check; \
	$(CHECK_GO) test -run "^Test((Popover|Phone)CardsAreTheTables|HarnessLogosAreThePlugins)$$" ./internal/menubar/appkit ./internal/cli; \
	$(PYTHON) scripts/check-signals.py; \
	$(PYTHON) scripts/check-lanes.py; \
	$(PYTHON) scripts/affected.py --check-declared; \
	GO="$(GO)" scripts/check-deps.sh; \
	$(PYTHON) scripts/affected.py --run-check-scripts$(1); \
	echo "check: passed"
# make check runs every script test; no variable narrows it.
check: heavyslot
	$(LIGHT_SLOT) sh -ec '$(call CHECK_RECIPE)'
# Packages run in parallel and slow each other: alone (-p 1, load 14-25)
# the slowest took 63 s (mcp) and 44 s (service); inside the full run
# (load 15 rising to 58) mcp and service took 137 s, task 119 s and
# executor 117 s. Beside two or more heavy runs service reached 300 s,
# so the limit is go's default of 10
# minutes, below HOLD.
test: heavyslot
	$(GOTEST_SLOT) -lane $(TEST_LANE) $(URGENT_FLAG) -- $(CHECK_GO) test -json $(FRESH_FLAG) $(COUNT_FLAG) $(RUN_FLAG) $(PKGS)
# Under -race a package's wall time is about its CPU time times load/cores:
# task needs 68 s of CPU and host 65-80 s, so at load 30 task alone took
# 204 s, and inside make race at load 33-45 task and host reached 300 s
# while still advancing (the running test had started 2 s before). On
# 2026-10-29 rc and task passed 600 s inside make race at load 70-90, and
# task took 675 s beside host and rc at load 3-30. 1200 s keeps load from
# failing them; a hang still ends at the package timeout.
race: heavyslot
	$(GOTEST_SLOT) -lane $(or $(LANE),heavy) $(URGENT_FLAG) -- $(CHECK_GO) test -json -race $(FRESH_FLAG) $(COUNT_FLAG) -timeout $(RACE_TIMEOUT) $(RUN_FLAG) $(PKGS)
# The build runs outside the slot.
smoke: build heavyslot
	$(SLOT) sh -c '$(CHECK_GO) test -c -o bin/fake-acp ./internal/host && $(PYTHON) scripts/smoke.py'
# Screenshots of the menu bar popover in both appearances, with their
# checks, from synthetic models (scripts/menubar-shots.sh; needs Node and a
# browser, testenv.R70). SHOTS_DIR names the output.
menubar-shots:
	GO="$(GO)" scripts/menubar-shots.sh
# The architecture map as interactive HTML (scripts/archmap -archify, then
# Archify's finalize per candidate): an overview and one page per
# component, in a new folder ARCHMAP_OUT (default under bin/, not
# committed). Needs Node and the Archify skill (ARCHIFY); a browser check
# runs per page, so it takes the light lane. Not part of check.
ARCHIFY ?= $(HOME)/.claude/skills/archify/bin/archify.mjs
ARCHMAP_OUT ?= bin/archmap/$(shell date +%Y%m%d-%H%M%S)
archmap: heavyslot
	$(LIGHT_SLOT) sh -ec 'out="$(ARCHMAP_OUT)"; repo="$$(pwd)"; \
		$(CHECK_GO) run ./scripts/archmap -archify "$$out"; \
		cd "$$out"; out="$$(pwd)"; \
		for candidate in *.candidate.json; do \
			name="$${candidate%.candidate.json}"; \
			node "$(ARCHIFY)" finalize architecture "$$candidate" "$$name.html" --repo-root "$$repo" --quality standard >"$$name.finalize.log" 2>&1 \
				|| { echo "archmap: $$name.html failed; see $$out/$$name.finalize.log"; exit 1; }; \
		done; \
		echo "archmap: $$out/index.html"'
# The Cloudflare relay (relay/README.md), locally only: its type check and
# its tests in the Workers runtime, then the Go connector against `wrangler
# dev` on loopback in temporary state. It needs Node and npm; `npm ci`
# installs the pinned tools when the lockfile changes. Nothing reaches a
# Cloudflare account. Not part of check.
relay/node_modules/.package-lock.json: relay/package-lock.json
	cd relay && npm ci --no-audit --no-fund
relay-test: relay/node_modules/.package-lock.json
	cd relay && npx tsc --noEmit && npx vitest run
	CUEJACK_RELAY_WORKER_DIR="$(CURDIR)/relay" $(CHECK_GO) test -count=1 -run "^TestCloudflareWorker" ./internal/relay/connector

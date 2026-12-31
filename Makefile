GO ?= go
export PATH := /usr/local/go/bin:$(PATH)

# Which Rulo a build is (#223). The git tag is the source of truth, so a
# tagged build reports the tag and a build between tags reports how far past
# it is; --dirty marks a build from a checkout with uncommitted changes, which
# is most of them during development and should never be mistaken for a
# release. Outside a checkout these come out empty and the binary answers from
# what Go recorded in it instead (internal/version).
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null)
BUILT_AT ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS  := -X main.buildVersion=$(VERSION) -X main.buildCommit=$(COMMIT) -X main.buildTime=$(BUILT_AT)

.PHONY: build dev test race itest itest-gvisor perf-docker lint secret-scan workflow-lint fakeclaude egress hook vet vet-darwin e2e-context e2e-m1 ui ui-dev ui-shots site-shots ui-smoke ui-align demo site-video image image-multiarch site clean

build: ui
	$(MAKE) server

# backend-only build (uses whatever is in web/dist, placeholder included).
# bin/spool, bin/spool-hook and bin/spool-github are links to the rulo
# builds until 1.1 (ADR-0074): a v0.9 hub's `spool upgrade --from-source`
# runs make build and installs bin/spool, and a unit that runs a checkout's
# own bin/spool keeps running the new build under the name it has.
server:
	$(GO) build -ldflags "$(LDFLAGS)" -o bin/rulo ./cmd/rulo
	$(GO) build -o bin/rulo-hook ./cmd/rulo-hook
	$(GO) build -o bin/rulo-github ./cmd/rulo-github
	ln -sfn rulo bin/spool
	ln -sfn rulo-hook bin/spool-hook
	ln -sfn rulo-github bin/spool-github

fakeclaude:
	$(GO) build -o bin/fakeclaude ./cmd/fakeclaude

# The egress proxy (ADR-0028), built static and arch-suffixed: its image is
# FROM scratch and picks the binary by TARGETARCH, so one Dockerfile serves
# both the local build and the multi-arch one.
egress:
	CGO_ENABLED=0 GOOS=linux GOARCH=$$($(GO) env GOARCH) \
	    $(GO) build -o bin/rulo-egress-$$($(GO) env GOARCH) ./cmd/rulo-egress

# The PreToolUse hook (ADR-0042) and rulo-github (#1054) for the workstation
# image, built static, for Linux, and arch-suffixed as the egress proxy is.
# bin/rulo-hook and bin/rulo-github, built with the hub, are the host's own
# for bare loops.
hook:
	CGO_ENABLED=0 GOOS=linux GOARCH=$$($(GO) env GOARCH) \
	    $(GO) build -o bin/rulo-hook-$$($(GO) env GOARCH) ./cmd/rulo-hook
	CGO_ENABLED=0 GOOS=linux GOARCH=$$($(GO) env GOARCH) \
	    $(GO) build -o bin/rulo-github-$$($(GO) env GOARCH) ./cmd/rulo-github

# tier 2 (docs/QUALITY.md): real binary + fakeclaude over HTTP. The docker
# workstation suites run against a real daemon and the fakeclaude image;
# without a reachable daemon they self-skip with a notice.
#
# The timeout is a net under a hung test, not a budget for a slow one. At
# 600s it had stopped being one: the suite lands within a few seconds of it,
# so a run was lost to the clock rather than to a defect, and the panic it
# prints reads like a product failure. Raised with room to grow; a suite
# that gets near 1200s wants cutting, not a bigger number.
#
# Tests that share nothing call t.Parallel() (#182); ITEST_PARALLEL caps how
# many run at once. The docker rows share the daemon, so they run in series
# as TestDockerRows, and that series is the longest thing in the suite. It
# gets a go test of its own, started beside the rest: inside one run it
# would start whenever the scheduler reached it, and the suite would take
# that long plus the series.
ITEST_PARALLEL ?= 4
ITEST = $(GO) test -tags integration -count=1 -timeout 1200s
itest: server fakeclaude egress
	@if docker version >/dev/null 2>&1; then \
		docker build -q -t spool-workstation-itest -f itest/testdata/workstation/Dockerfile bin >/dev/null; \
		docker build -q -t spool-egress-itest -f docker/egress/Dockerfile bin >/dev/null; \
		docker tag spool-egress-itest spool-egress-itest-docker; \
	else echo "docker daemon unreachable — docker workstation itests will skip"; fi
	@$(ITEST) -run '^TestDockerRows$$' ./itest/ & docker_rows=$$!; \
	status=0; \
	$(ITEST) -skip '^TestDockerRows$$' -parallel $(ITEST_PARALLEL) ./itest/... ./internal/runtime/docker/ || status=1; \
	wait $$docker_rows || status=1; \
	exit $$status

# The docker runtime's suite with every workstation under gVisor (#2099). It
# needs gVisor registered with docker as runsc-rulo (ADR-0077), and fails
# without it. CI's `itest` job runs it before `make itest`.
itest-gvisor: server fakeclaude egress
	docker build -q -t spool-workstation-itest -f itest/testdata/workstation/Dockerfile bin >/dev/null
	docker build -q -t spool-egress-itest -f docker/egress/Dockerfile bin >/dev/null
	docker tag spool-egress-itest spool-egress-itest-docker
	RULO_ITEST_CONTAINMENT=gvisor $(ITEST) ./internal/runtime/docker/

# The perf smoke on docker workstations (#445): a hundred of them, so it is
# not part of itest. It needs a daemon whose address pools hold a hundred
# networks (site/content/run-a-hub/service.md), and runs in the perf workflow, weekly on main and
# on dispatch (#1135).
perf-docker: server fakeclaude egress
	docker build -q -t spool-workstation-itest -f itest/testdata/workstation/Dockerfile bin >/dev/null
	docker build -q -t spool-egress-itest -f docker/egress/Dockerfile bin >/dev/null
	RULO_PERF_DOCKER=1 $(ITEST) -v -run '^TestPerfSmokeOnDockerWorkstations$$' ./itest/

# Build the workstation image. `image` builds for the host architecture and loads
# it into the local Docker daemon, so it can be run directly. `image-multiarch`
# builds amd64 and arm64 together for pushing to a registry (one-time setup:
# `docker buildx create --use`); a multi-arch build can't be loaded into the local
# daemon, so it's for publishing rather than local use.
#
# Both reinstall Claude Code on every run, so a rebuild picks up a new CLI
# release (#304); the layers above it stay cached. Fix the value to reuse the
# installed CLI instead, e.g. `make image CLAUDE_CODE_CACHEBUST=keep` offline.
CLAUDE_CODE_CACHEBUST ?= $(shell date +%s)
# Empty installs whatever the repo serves. A release pins the CLI to the
# version in docker/workstation/claude-code.version (#1223):
# scripts/release-images.sh passes it, and so can a build of your own.
CLAUDE_CODE_VERSION ?=
# The images are named as the hub's --workstation-image and --egress-image
# defaults are (ADR-0074). `rulo upgrade` names the one the hub runs as in
# IMAGE_NAME. Unset, the images are tagged under both names until 1.1: a
# v0.9 hub's `spool upgrade --from-source` runs a bare make image and goes
# on using spool-*, and a hub run as rulo prefers rulo-*, so one build
# must refresh both.
IMAGE_NAME ?=
IMAGE_NAMES = $(if $(IMAGE_NAME),$(IMAGE_NAME),rulo spool)

image: egress hook
	docker build $(foreach name,$(IMAGE_NAMES),-t $(name)-workstation) -f docker/workstation/Dockerfile \
	    --build-arg CLAUDE_CODE_CACHEBUST=$(CLAUDE_CODE_CACHEBUST) \
	    --build-arg CLAUDE_CODE_VERSION=$(CLAUDE_CODE_VERSION) .
	docker build $(foreach name,$(IMAGE_NAMES),-t $(name)-egress) -f docker/egress/Dockerfile bin

image-multiarch:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -o bin/rulo-egress-amd64 ./cmd/rulo-egress
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -o bin/rulo-egress-arm64 ./cmd/rulo-egress
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -o bin/rulo-hook-amd64 ./cmd/rulo-hook
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -o bin/rulo-hook-arm64 ./cmd/rulo-hook
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -o bin/rulo-github-amd64 ./cmd/rulo-github
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -o bin/rulo-github-arm64 ./cmd/rulo-github
	docker buildx build --platform linux/amd64,linux/arm64 \
	    $(foreach name,$(IMAGE_NAMES),-t $(name)-workstation) -f docker/workstation/Dockerfile \
	    --build-arg CLAUDE_CODE_CACHEBUST=$(CLAUDE_CODE_CACHEBUST) \
	    --build-arg CLAUDE_CODE_VERSION=$(CLAUDE_CODE_VERSION) .
	docker buildx build --platform linux/amd64,linux/arm64 \
	    $(foreach name,$(IMAGE_NAMES),-t $(name)-egress) -f docker/egress/Dockerfile bin

# gofmt (fails on diff) + vet + golangci-lint when installed (CI pins it)
lint:
	@fmtout=$$(gofmt -l cmd internal itest); if [ -n "$$fmtout" ]; then echo "gofmt needed:"; echo "$$fmtout"; exit 1; fi
	$(GO) vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else echo "golangci-lint not installed — skipped (CI runs it)"; fi
	@bash scripts/comment-refs.sh
	@$(GO) run ./scripts/shortnames
	@$(MAKE) -s vet-darwin

# macOS is a supported platform, and CI builds on Linux only: type-check
# every package, tier 2's included, as darwin sees it (#497). Rulo is pure
# Go, so this is the build a Mac does, short of linking.
vet-darwin:
	GOOS=darwin GOARCH=arm64 $(GO) vet ./...
	GOOS=darwin GOARCH=arm64 $(GO) vet -tags integration ./itest/

ui:
	cd web && npm install --silent && npm run build

ui-dev:
	cd web && npm run dev

# The docs site (ADR-0071), built into site/public with the pinned Hugo and
# checked to load nothing from another origin. `hugo server --source site`
# serves it live, with the same Hugo on PATH.
site:
	bash scripts/site-build.sh

# The control room's standard screenshot set, against a fixture store (#248).
# A screenshot in a PR is fixture-driven, never the live fleet (CONVENTIONS.md
# "Screenshots come from fixtures"); this is the path that makes that true by
# construction rather than by the care of whoever took the shot. The script
# starts a throwaway hub on a directory cmd/uifixture wrote seconds earlier,
# and deletes both whatever happens.
ui-shots: build
	bash scripts/fixture-hub.sh node scripts/ui-shots.mjs

# The shots the docs site shows, from the same fixture run, copied into
# site/static/shots/ to be committed: the site's build runs no browser
# (ADR-0071, #1700).
site-shots: build
	bash scripts/site-shots.sh

# A browser walk of the room on the same kind of hub: login, each page, the
# stream (#356). CI runs it on a web change. A failure leaves its Playwright
# trace at web/smoke-trace.zip.
ui-smoke: build
	bash scripts/fixture-hub.sh npm run -s test:smoke

# Alignment report (#1549): every glyph off its control's centre and every
# row of controls with mismatched heights or tops, over 0.5px, on the
# fixture hub. A report, not a gate: it exits 0, and a PR that changes
# rendered layout attaches it (CONVENTIONS.md, Web).
ui-align: build
	bash scripts/fixture-hub.sh node scripts/measure-alignment.mjs

# The README demo video (#447): record control-room footage from a fixture
# hub, like ui-shots, then compose and render it with Remotion. web/demo is a
# package of its own so the control room never ships its dependencies. The
# mp4s land in web/demo/out and are uploaded to GitHub, never committed:
# rulo-demo.mp4, cloud-demo.mp4, the cloud loop one (#1126), and
# import-demo.mp4, the prompts.chat import (#1326). The committed videos,
# the docs site's own clips, are `make site-video`'s.
demo: build
	cd web/demo && npm install --silent
	bash scripts/fixture-hub.sh node demo/record.mjs
	cd web/demo && npm run -s render && npm run -s render -- CloudDemo && npm run -s render -- ImportDemo

# The docs site's clips, committed under site/static/media/: the home page's
# (#1693) and Quick start's (#1698). `bash scripts/site-video.sh setup`
# retakes one alone.
site-video: build
	bash scripts/site-video.sh

dev: server
	./bin/rulo --listen 127.0.0.1:8080 --data-dir ./.data

test:
	$(GO) test ./...

# Tier 1 under the race detector, as CI's `race` job runs it (#1269). It
# needs cgo, so a C compiler on the PATH; CI's runner has one. Under -race
# a package runs about 25 times slower, most of it in the pure-Go SQLite
# every test database migrates through, so internal/httpapi and
# internal/store/sqlite take 6 to 10 minutes on CI's runner and go test's
# default 10m timeout failed a pull request on time alone (#1960). 30m
# leaves three times the slowest run seen; a race or a failing test still
# fails, and a hung test still ends.
RACE_TIMEOUT ?= 30m
race:
	CGO_ENABLED=1 $(GO) test -race -timeout $(RACE_TIMEOUT) ./...

vet:
	$(GO) vet ./...

# What CI runs on every PR, against the same base. Run it before you push if
# a change went anywhere near a credential. Both guards' tests run first:
# they share a pattern list, so either one can break the other.
secret-scan:
	@bash scripts/secret-scan-test.sh >/dev/null
	@bash scripts/secret-redact-test.sh >/dev/null
	@bash scripts/secret-redact-body-test.sh >/dev/null
	bash scripts/secret-scan.sh

# The rules CI's `workflows` job applies, runnable before you push. Cheap
# enough to run on any change to .github/workflows or scripts.
workflow-lint:
	bash scripts/workflow-lint-test.sh
	bash scripts/community-welcome-test.sh
	bash scripts/community-pr-test.sh
	bash scripts/community-stale-test.sh
	bash scripts/ci-health-test.sh
	bash scripts/diff-coverage-test.sh
	bash scripts/test-failures-test.sh
	bash scripts/comment-refs-test.sh
	bash scripts/other-half-test.sh
	bash scripts/release-gate-test.sh
	bash scripts/claude-code-watch-test.sh
	bash scripts/security-paths-test.sh
	bash scripts/spool-backup-test.sh
	bash scripts/langfuse-setup-test.sh
	bash scripts/release-smoke-test.sh
	bash scripts/bridge-measure-test.sh
	bash scripts/gh-body-guard-test.sh
	bash scripts/fleet-mention-test.sh
	bash scripts/issue-rewrite-test.sh
	bash scripts/issue-headings-test.sh
	bash scripts/epic-close-test.sh
	bash scripts/epic-landed-flag-test.sh
	bash scripts/commit-subjects-test.sh

e2e-m1: server
	bash scripts/e2e/m1.sh

e2e-context: server
	bash scripts/e2e/context.sh

e2e-m2: server
	bash scripts/e2e/m2.sh

e2e-m4: server
	bash scripts/e2e/m4.sh

e2e-m5: server
	bash scripts/e2e/m5.sh

e2e-m6: server
	bash scripts/e2e/m6.sh

clean:
	rm -rf bin web/dist/assets web/dist/index.html

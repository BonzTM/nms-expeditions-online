# The gate of the Go program. The Makefile can include this file, or call it alone:
#
#   make -f go.mk go-verify
#
# Each target and each variable has the prefix go- or GO_, and nothing here changes the
# shell of other recipes. The recipes come from golang/templates/Makefile in
# https://github.com/BonzTM/coding-handbook.

GO_MK := $(lastword $(MAKEFILE_LIST))
GO_VERSION_STRING ?= dev
GO_DIST := dist/go
GO_COMMAND := ./cmd/nms-expeditions-online
GO_LINUX := $(GO_DIST)/nms-expeditions-online
GO_WINDOWS := $(GO_DIST)/NMSExpeditionsOnline.exe
GO_ARCHIVE := $(GO_DIST)/nms-expeditions-online-linux.tar.gz
GO_SYSO := cmd/nms-expeditions-online/rsrc_windows_amd64.syso
GO_WINRES := cmd/nms-expeditions-online/winres
# The checks write here. Git ignores dist/, and each run overwrites the files.
GO_CHECK := $(GO_DIST)/check

# Tools have their own module, so a tool upgrade cannot change the application.
GO_TOOL := go tool -modfile=tools/go.mod

# The commit is not in the file, so a source archive gives the same bytes as a clone.
GO_RELEASE_FLAGS := -trimpath -buildvcs=false -ldflags "-X main.version=$(GO_VERSION_STRING)"

go-%: SHELL := bash
go-%: .SHELLFLAGS := -eu -o pipefail -c
# -modfile does not work in workspace mode.
go-%: export GOWORK := off
# The oldest x86-64 processors. Another value on the build computer would stop the program
# on some of them, and give other bytes.
go-%: export GOAMD64 := v1

.PHONY: go-tidy go-tidy-check go-fmt go-fmt-check go-gen go-gen-check go-lint go-boundary-check \
	go-vet go-test go-race go-integration go-vuln go-build go-package go-artifact-check go-reproducible-check \
	go-static go-verify go-verify-runtime

go-tidy: ## Update both go.mod files.
	go mod tidy
	cd tools && go mod tidy

go-tidy-check: ## Fail if go mod tidy would change a file.
	go mod tidy -diff
	cd tools && go mod tidy -diff
	go mod verify

go-fmt: ## Format the Go files.
	$(GO_TOOL) golangci-lint fmt

go-fmt-check: ## Fail if a Go file is not formatted or the formatter fails.
	@out="$$($(GO_TOOL) golangci-lint fmt --diff)" || { echo "$$out"; exit 1; }; \
	if [ -n "$$out" ]; then echo "$$out"; echo "not formatted; run: make -f go.mk go-fmt"; exit 1; fi

go-gen: ## Rebuild the Windows resources: manifest and file description.
	$(GO_TOOL) goversioninfo -64 -manifest $(GO_WINRES)/app.manifest -o $(GO_SYSO) $(GO_WINRES)/versioninfo.json

go-gen-check: ## Fail if the Windows resources are stale.
	@mkdir -p $(GO_CHECK)
	@$(MAKE) --no-print-directory -f $(GO_MK) go-gen GO_SYSO=$(GO_CHECK)/new.syso >/dev/null
	@cmp $(GO_CHECK)/new.syso $(GO_SYSO) || { echo "$(GO_SYSO) is stale; run: make -f go.mk go-gen"; exit 1; }

# `go tool -n` builds the tool for this system. GOOS then applies only to what it reads.
go-lint: ## Run golangci-lint for Linux and for Windows.
	@lint="$$($(GO_TOOL) -n golangci-lint)"; \
	for system in linux windows; do echo "lint $$system"; GOOS=$$system CGO_ENABLED=0 "$$lint" run; done

go-boundary-check: ## Prove that the import rules reject every import of the probes.
	@probes="$$(find internal -path '*/boundaryprobe/*.go')"; \
	planted="$$(cat $$probes | grep -c '^	_ "')"; \
	lint="$$($(GO_TOOL) -n golangci-lint)"; \
	out="$$(GOOS=windows CGO_ENABLED=0 "$$lint" run --build-tags boundaryprobe --enable-only depguard \
		--max-issues-per-linter 0 --max-same-issues 0 ./internal/... 2>&1)" || true; \
	found="$$(grep '(depguard)' <<<"$$out" | grep -oE '^[^ ]*boundaryprobe/[^:]+:[0-9]+' | sort -u | wc -l)" || true; \
	if [ "$$planted" -eq 0 ] || [ "$$planted" != "$$found" ]; then \
		echo "$$out"; echo "the import rules rejected $$found of $$planted forbidden imports"; exit 1; \
	fi; \
	echo "the import rules rejected all $$planted forbidden imports"

go-vet: ## Run go vet for Linux and for Windows.
	GOOS=linux go vet ./...
	GOOS=windows go vet ./...
	GOOS=windows go vet -tags machineroot ./internal/truststore/ ./internal/session/

go-test: ## Run the Go tests.
	go test ./...

# The tests of the tools only start builds one after the other, so there is no race to find.
go-race: ## Run the Go tests with the race detector.
	go test -race $$(go list ./... | grep -v /internal/tools/)

# These tests use private namespaces and tools of the system, so they are not in the gate.
# A build with cgo could ask the resolver of the computer. The released files have no cgo.
# The tests with the tag machineroot change the root store of Windows. Only CI runs them.
go-integration: ## Run the tests that need Linux namespaces, OpenSSL, Python and strace.
	CGO_ENABLED=0 go vet -tags integration ./...
	CGO_ENABLED=0 go test -tags integration -count=1 ./...

# A distribution can add a suffix to the Go version, such as go1.27.5-X:nodwarf5.
# govulncheck does not understand it, skips the standard library and reports success.
go-vuln: ## Report known vulnerabilities in reachable code.
	@version="$$(go env GOVERSION | cut -d- -f1)"; \
	if ! [[ "$$version" =~ ^go1\.[0-9]+(\.[0-9]+|rc[0-9]+)?$$ ]]; then \
		echo "cannot check the standard library of Go version $$version"; exit 1; fi; \
	vuln="$$($(GO_TOOL) -n govulncheck)"; \
	for system in linux windows; do \
		echo "govulncheck $$system with the standard library of $$version"; \
		GOOS=$$system CGO_ENABLED=0 GOVERSION="$$version" "$$vuln" ./...; done

go-build: ## Build both release files into dist/go. Set GO_VERSION_STRING for a release.
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(GO_RELEASE_FLAGS) -o $(GO_LINUX) $(GO_COMMAND)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GO_RELEASE_FLAGS) -o $(GO_WINDOWS) $(GO_COMMAND)

go-package: go-build ## Build both release files, the Linux archive and the licenses into dist/go.
	scripts/package-go.sh $(GO_LINUX) $(GO_DIST)

# It does not build the files, so a release can check exactly what it publishes.
go-artifact-check: ## Check the built files: static, Windows DLLs, manifest, version. Needs Linux.
	go run ./internal/tools/artifactcheck $(GO_LINUX) $(GO_WINDOWS)
	@version="$$($(GO_LINUX) -version)"; \
	if [ "$$version" != "$(GO_VERSION_STRING)" ]; then \
		echo "$(GO_LINUX) has version $$version, not $(GO_VERSION_STRING)"; exit 1; fi; \
	echo "PASS $(GO_LINUX): version $$version"

# -a compiles everything again, so the build cache cannot hide a difference. A file that
# you deleted from the source stays in the copy. The check then fails: remove dist/go/check.
go-reproducible-check: ## Fail if a copy of the source in another folder gives other bytes.
	@mkdir -p $(GO_CHECK)/source
	@cp -r go.mod go.sum go.mk cmd internal $(GO_CHECK)/source/
	@$(MAKE) --no-print-directory -C $(GO_CHECK)/source -f go.mk go-build \
		GO_RELEASE_FLAGS='-a $(GO_RELEASE_FLAGS)' >/dev/null
	@for file in $(GO_LINUX) $(GO_WINDOWS); do cmp "$(GO_CHECK)/source/$$file" "$$file"; sha256sum "$$file"; done

go-static: go-tidy-check go-fmt-check go-gen-check go-lint go-boundary-check go-vet go-vuln ## Run the checks of the Go gate that start no test.
	@echo "go-static: OK"

# CI runs the parts of this gate in separate jobs. go-build and go-rebuild have the last three.
go-verify: go-static go-test go-race ## Run the full gate of the Go program.
	@$(MAKE) --no-print-directory -f $(GO_MK) go-build
	@$(MAKE) --no-print-directory -f $(GO_MK) go-artifact-check
	@$(MAKE) --no-print-directory -f $(GO_MK) go-reproducible-check
	@echo "go-verify: OK"

go-verify-runtime: go-package ## Use the Go archive as a player does, in a container without a network.
	scripts/verify-runtime.sh $(GO_ARCHIVE)

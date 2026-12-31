# The gate. CI calls `make verify`. The recipes of this file are single commands for sh,
# because make also runs them on Windows. go.mk has the Go targets, and their gate needs
# Linux, so the Windows job of CI calls `make verify-python`.

.DEFAULT_GOAL := help

PIP_AUDIT_VERSION := 2.10.1
EXPORT := uv export --frozen --quiet --no-emit-project

.PHONY: help lock lock-check requirements-check sync format format-check lint test audit verify \
	verify-python release-test package-linux build verify-runtime

include go.mk

help: ## Show this help.
	@grep -hE '^[a-z-]+:.*?## ' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "} {printf "  %-20s %s\n", $$1, $$2}'

lock: ## Update uv.lock and requirements.txt after a change of pyproject.toml.
	uv lock
	$(EXPORT) --no-default-groups > requirements.txt

lock-check: ## Fail when uv.lock does not match pyproject.toml.
	uv lock --check

requirements-check: ## Fail when requirements.txt does not match uv.lock.
	@$(EXPORT) --no-default-groups | diff --strip-trailing-cr requirements.txt - \
		|| { echo "requirements.txt does not match uv.lock. Run: make lock" >&2; exit 1; }

sync: ## Install the locked environment.
	uv sync --frozen

format: ## Format the Python files.
	uv run --frozen ruff format .

format-check: ## Fail when a Python file is not formatted.
	uv run --frozen ruff format --check .

lint: ## Run Ruff.
	uv run --frozen ruff check .

test: ## Run the unit tests.
	uv run --frozen pytest

audit: ## Fail when a locked package, also a build tool, has a known advisory.
	$(EXPORT) --all-groups --output-file .audit-requirements.txt
	uvx pip-audit==$(PIP_AUDIT_VERSION) --disable-pip --require-hashes --requirement .audit-requirements.txt

verify-python: lock-check requirements-check sync format-check lint test audit ## Run the gate of the Python program.
	@echo "verify-python: OK"

release-test: ## Test the scripts that decide about a release.
	scripts/test-release.sh

verify: verify-python release-test go-verify ## Run the full gate.
	@echo "verify: OK"

package-linux: ## Build the Linux archive.
	scripts/package-linux.sh

build: ## Build the program for this system with PyInstaller. A release uses it on Windows.
	uv run --frozen --group build python build.py

verify-runtime: package-linux ## Use the Linux archive as a player does, in a container without a network.
	scripts/verify-runtime.sh dist/nms-expeditions-online-linux.tar.gz

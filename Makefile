.PHONY: verify verify-go verify-agent-files verify-rule-ids verify-prose test lint proto dev-deps install-hooks agent-setup

GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT ?= $(shell go env GOPATH)/bin/golangci-lint

# Every check a change must pass before it is handed back. GOWORK=off matches how plugins build the SDK, with no go.work.
# Use make -k verify to see every failing check rather than only the first.
verify: verify-go verify-agent-files verify-rule-ids verify-prose
	@echo "verify: all checks passed"

verify-go:
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "gofmt -w needed on:"; echo "$$unformatted"; exit 1; fi
	GOWORK=off go build ./...
	GOWORK=off go vet ./...
	GOWORK=off $(MAKE) --no-print-directory lint
	GOWORK=off go test ./...

test:
	GOWORK=off go test ./...

lint:
	$(GOLANGCI_LINT) run --config=.github/.golangci.yaml ./...

# Regenerates the gRPC code from proto/plugin.proto (R-SDK-3). Commit the generated files with the .proto change.
proto:
	protoc --go_out=. --go_opt=paths=source_relative \
	  --go-grpc_out=. --go-grpc_opt=paths=source_relative \
	  proto/plugin.proto

# golangci-lint at the version verify expects; protoc, protoc-gen-go and protoc-gen-go-grpc come from your package manager or go install.
dev-deps:
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b $$(go env GOPATH)/bin $(GOLANGCI_LINT_VERSION)

# Agent-maintained files hold nothing personal and skills are laid out as RULES.md says (R-AGENT-1 to R-AGENT-5).
verify-agent-files:
	scripts/check-agent-files.sh

# Every rule id is well formed and unique, and every id cited in the repository exists in RULES.md (R-AGENT-6).
verify-rule-ids:
	scripts/check-rule-ids.sh

# Prose lint (R-WRITE-*) with a pinned Vale over the README and agent guidance: the rule cases in tools/vale/fixtures first, then the files. Errors fail; make verify-prose VALE_LEVEL=warning also lists the heuristic warnings.
VALE_VERSION := 3.28.1
VALE ?= bin/tools/vale-$(VALE_VERSION)
VALE_LEVEL ?= error
VALE_CONFIG := tools/vale/vale.ini
PROSE_PATHS = README.md $(wildcard AGENTS.md RULES.md CLAUDE.md CONTRIBUTING.md .agents/skills)

bin/tools/vale-$(VALE_VERSION):
	scripts/install-vale.sh $(VALE_VERSION) bin/tools

verify-prose: $(VALE)
	$(VALE) --config=$(VALE_CONFIG) test --coverage tools/vale/fixtures
	$(VALE) --config=$(VALE_CONFIG) --minAlertLevel=$(VALE_LEVEL) $(PROSE_PATHS)

# Opt-in pre-commit hook (gofmt and the agent-file check on staged files). Undo with git config --unset core.hooksPath.
install-hooks:
	git config core.hooksPath scripts/githooks
	@echo "pre-commit hook installed from scripts/githooks"

# Claude Code reads project skills only from .claude/skills, so link it to .agents/skills locally; the link is gitignored.
agent-setup:
	@mkdir -p .claude
	@if [ -e .claude/skills ] && [ ! -L .claude/skills ]; then echo ".claude/skills exists and is not a link; remove it first"; exit 1; fi
	ln -sfn ../.agents/skills .claude/skills
	@echo "linked .claude/skills to .agents/skills"

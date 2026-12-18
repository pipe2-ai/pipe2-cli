# pipe2-cli developer tasks.
#
# AGENT.md is a generated projection of the embedded SKILL.md prose and the live cobra command tree: never hand-edit it. Run
# 'agent-md' after changing either, and the 'agent-md-check' target gates drift in CI (see .github/workflows/ci.yml).

.PHONY: agent-md agent-md-check build vet test check

# Regenerate AGENT.md from the embedded SKILL.md prose + the live cobra
# command tree.
agent-md:
	go run ./cmd/gen-agent-md

# Drift gate for AGENT.md.
agent-md-check: agent-md
	git diff --exit-code -- AGENT.md

build:
	go build ./...

vet:
	go vet ./...

test:
	go test ./...

# Everything the CI build job enforces, in one shot.
check: build vet test agent-md-check

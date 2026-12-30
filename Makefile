.PHONY: help hooks fmt lint scan vuln docs test
help: ## Show this list
	@grep -E '^[a-z]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*## /\t/' | expand -t 10

hooks: ## Check for secrets before every commit
	git config core.hooksPath .githooks

fmt: ## Format Go and Terraform
	gofmt -l -w .
	terraform fmt -recursive

lint: scan ## Check the code, without a server
	golangci-lint run
	terraform fmt -recursive -check

SCAN_SILENCERS := .gitleaks.toml .gitleaksignore .shellcheckrc shellcheckrc .gitattributes
scan: ## Check the shell scripts, and look for secrets
	@! find . -name .git -prune -o \( $(patsubst %,-name % -o,$(SCAN_SILENCERS)) -false \) -print | grep . || \
		{ echo 'make scan: remove the files above. They can hide a problem from gitleaks or ShellCheck.' >&2; exit 1; }
	gitleaks git --redact --ignore-gitleaks-allow --no-banner --log-level warn --report-format template --report-template .github/gitleaks.tmpl --report-path - .
	shellcheck --norc .githooks/pre-commit tests/run.sh modules/postgres/scripts/*.sh internal/provider/scripts/*.sh

vuln: ## Look for known security holes in the libraries
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

docs: ## Write docs/ from the code and examples/
	go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0 generate --provider-name kilatera

test: ## Run every test on a server in a container; needs Docker
	$(MAKE) -j3 test-provider test-postgres test-rootless test-rootless-stack test-rootless-postgres
test-%:
	tests/run.sh $*

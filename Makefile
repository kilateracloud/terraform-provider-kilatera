.PHONY: help hooks fmt lint scan scan-config semgrep trivy vuln docs test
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

scan: scan-config ## Check the shell scripts, and look for secrets
	gitleaks git --log-opts="--all --full-history --diff-merges=first-parent --text" --redact --ignore-gitleaks-allow --no-banner --log-level warn --report-format template --report-template .github/gitleaks.tmpl --report-path - .
	shellcheck --norc .githooks/pre-commit tests/*.sh modules/postgres/scripts/*.sh internal/provider/scripts/*.sh

scan-config:
	@files="$$(git ls-files --cached --others --exclude-standard)" || exit 1; \
	if printf '%s\n' "$$files" | grep -iE '(^|[/"])(\.gitleaks\.toml|\.gitleaksignore|\.?shellcheckrc|\.gitattributes|\.semgrepignore)"?$$'; then \
		echo 'Remove the files above. They can hide a problem from gitleaks, ShellCheck or Semgrep.' >&2; exit 1; \
	fi

semgrep: ## Look for insecure code; needs Docker
	tests/semgrep.sh

trivy: ## Look for known security holes in the images; needs Docker
	tests/trivy.sh

vuln: ## Look for known security holes in the libraries
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

docs: ## Write docs/ from the code and examples/
	go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0 generate --provider-name kilatera

test: ## Run every test on a server in a container; needs Docker
	$(MAKE) -j3 test-provider test-container test-postgres test-rootless test-rootless-purge test-rootless-stack test-rootless-stack-hang test-rootless-postgres
test-%:
	tests/run.sh $*

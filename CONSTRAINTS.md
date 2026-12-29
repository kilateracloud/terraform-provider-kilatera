# Constraints for terraform-provider-kilatera

Guardrails are hard limits. Guidance is how we prefer to work. Both use MoSCoW: Must, Won't, Should, Could.

## Guardrails

### Must

Required. The owner does not merge a change that misses one.

**Behavior of the provider**

- Passwords are made on the server. Their values never reach the plan, the state, the output or a log.
- A destroy keeps data: a folder goes only when it is empty, and volumes, users and packages stay.
- A plan reads the server, so a change made by hand shows up.
- A script gets values as arguments or on stdin. No value is ever part of the script text.
- A refusal comes before the first change on the server.
- The user of rootless Docker has no root rights: no sudo, and not in the group `docker`.
- A root daemon that has containers is never stopped.

**Code and dependencies**

- Use HashiCorp's plugin libraries and the Go standard library only.
- Pin GitHub Actions to a commit, and the default images of a module to a digest.

**Test first (TDD)**

- Write the test before the code, for every new behavior and every bug fix. No test, no change in behavior.
- See the test fail for the right reason, then write the least code that makes it pass, then clean up while it stays green.
- A bug fix starts with a test that shows the bug.
- The pull request says how the test failed before the change. Checked in review; CI cannot see the order.
- Docs, comments, formatting and a refactor that keeps the behavior need no new test. The tests that are there stay green.

**Checks on a pull request**

| Check | Command | Runs in |
|---|---|---|
| Go lint | `golangci-lint run` | CI job `test`, `make lint` |
| Terraform format | `terraform fmt -recursive -check` | CI job `test`, `make lint` |
| Known security holes | `make vuln` | CI job `test` |
| Docs fit the code | `make docs`, then no difference in `docs/` | CI job `test` |
| Tests on a server in a container | `make test` | CI job `server` |
| Shell scripts | `shellcheck` | `make lint` only |
| Secrets | `gitleaks` | `make lint`, and the pre-commit hook after `make hooks` |

- `README.md` and `CHANGELOG.md` change with what users see. Checked in review.

**This file**

- Change it in its own pull request, with the owner's approval.

### Won't

Prohibited, for people and agents.

- Commit a secret, a Terraform state file, or the name or address of a real server.
- Run the tests on a real server. They use containers only.
- Run `apply`, `destroy`, `import` or a state command on a real server as an agent.
- Push, tag or release as an agent without the owner's request.
- Move or make again a version tag.
- Write the code first and add the test afterwards.
- Weaken this file, a test or a check to make a change pass.
- Claim that a control is enforced when no check or reviewer enforces it.

## Guidance

### Should

The default. Skip one only with a stated reason.

- Make the smallest change that does the job, with one purpose per pull request.
- Follow a nearby resource before starting a new pattern.
- Run every apply twice in a test: the second one changes nothing.
- Comment only a reason the code cannot show, in one line.
- Report checks that were skipped or not available, with the reason.

### Could

Good to have. Nothing waits for it.

- Run ShellCheck and gitleaks in CI.
- Test more than one Ubuntu release.

## Exceptions

None.

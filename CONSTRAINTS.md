# Constraints: guardrails and guidelines

This repository holds a Terraform provider that manages Linux servers over SSH, and a Postgres module. The checks run in `.github/workflows/test.yml` and on your computer.

## Guardrails

### Must

**Behavior of the provider**

- **Passwords and private keys stay on the server.** They never reach the plan, the state, the output or a log: CI job `server`.
- **A destroy keeps data.** It removes a folder only if the folder is empty, and volumes, users and packages stay. The one exception is `purge_on_destroy`, off by default: then a destroy, a replace or a change of user deletes the user, its data and the Docker that the resource installed: CI job `server`.
- **A plan reads the server.** It shows a change that a person made by hand: CI job `server`.
- **A script gets values as arguments or on stdin.** No value is part of the script text: checked in review.
- **A refusal comes before the first change on the server:** CI job `server`, and checked in review.
- **The user of rootless Docker has no root rights.** The user has no sudo, and is not in a group with root rights, such as `docker` or `lxd`: CI job `server`.
- **A root daemon that has containers never stops:** CI job `server`.
- **A folder, file or password is not written, read or deleted through a symbolic link:** `TestAccLinks` and `TestAccLinkedParent` in CI job `server`.
- **Docker runs as the user that owns the rootless socket, not as root.** That user can replace the socket with a link: `TestAccDockerRootlessStack` in CI job `server`.

**Code and dependencies**

- **Use only the plugin libraries of HashiCorp and the Go standard library:** checked in review.
- **Pin GitHub Actions to a commit, and the default images of a module to a digest:** checked in review.

**Test first (TDD)**

- **Write the test before the code,** for each new behavior and each bug fix. Without a test, do not change the behavior: checked in review.
- **See the test fail for the correct reason.** Then write the least code that makes it pass, and clean up while it passes: checked in review.
- **Start a bug fix with a test that shows the bug:** checked in review.
- **Say in the pull request how the test failed before the change.** CI cannot see the order: checked in review.
  - Exception: docs, comments, formatting and a refactor that keeps the behavior need no new test. The tests that exist continue to pass.

**Checks on a pull request**

- **Go lint passes:** `golangci-lint run`, in CI job `test` and `make lint`.
- **The Terraform format is correct:** `terraform fmt -recursive -check`, in CI job `test` and `make lint`.
- **The libraries have no known security holes:** `make vuln`, in CI job `test`.
- **The docs agree with the code:** `make docs` gives no difference in `docs/`, in CI job `test`.
- **The tests on a server in a container pass:** `make test`, in CI job `server`. After a merge and before a release, it also runs the rootless tests on Ubuntu 24.04.
- **The shell scripts pass ShellCheck:** `make scan`, in CI job `test` and `make lint`.
- **The commits contain no secrets:** `make scan`, in CI job `test` and `make lint`, and the pre-commit hook after `make hooks`.
- **`README.md` and `CHANGELOG.md` change with what users see:** checked in review.

**This file**

- **Change this file in its own pull request, with the approval of the owner:** checked in review.

### Won't

These rules are for people and agents. Review checks each rule that names no command.

- Commit a secret, a Terraform state file, or the name or address of a real server: `gitleaks` finds secrets.
- Run the tests on a real server. The tests use containers only.
- Run `apply`, `destroy`, `import` or a state command on a real server as an agent.
- Push, tag or release as an agent, unless the owner asks for it.
- Move or reuse a version tag.
- Write the code first and add the test later.
- Weaken this file, a test or a check to make a change pass.
- Say that a control is enforced when no check or reviewer enforces it.

## Guidelines

### Should

Obey these rules by default. If you do not, give the reason.

- **Make the smallest change that does the job,** with one purpose in each pull request.
- **Follow a resource that exists** before you start a new pattern.
- **Run each apply two times in a test.** The second apply changes nothing.
- **Write a comment only for a reason that the code cannot show,** in one line.
- **Report each check that did not run,** with the reason.

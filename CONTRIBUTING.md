# Contributing to terraform-provider-kilatera

Open a GitHub issue for a bug or an idea before a large change. Never put a password, a key or the address of a server in an issue.

## Branches

The repository is trunk-based: `main` is the next release, and there is no `develop`.

1. Branch from an up-to-date `main`.
2. Open a pull request to `main`.
3. The owner squash merges it, and the branch goes.

Name a branch `<type>/<topic>`, in lowercase with hyphens ([Conventional Branch](https://conventionalbranch.org/#branch-naming-prefixes)):

- `feat/`: a new feature.
- `fix/`: an ordinary bug. It ships with the next release.
- `hotfix/`: an urgent bug or security fix. Release right after the merge.
- `chore/`: refactor, dependencies, docs or CI.

## Before a pull request

Install the [tools](README.md#prerequisites), then turn on the secret check once per clone:

```bash
make hooks
```

Work [test first](#test-first), then run every check:

```bash
make fmt lint docs
make test
```

`make test` starts servers in containers and removes them afterwards. To run one part, use `make test-<part>`: `provider`, `postgres`, `rootless`, `rootless-stack` or `rootless-postgres`. The rootless parts install Docker's packages in an Ubuntu container, so they need the internet.

`docs/` is written by `make docs`, from the descriptions in the code and from `examples/`. Never edit it by hand.

## Test first

TDD is required for every new behavior and every bug fix:

1. **Red:** write one test for the next small step, run it, and see it fail for the right reason. A test that fails on a typo or a missing tool proves nothing.
2. **Green:** write the least code that makes it pass.
3. **Refactor:** clean up while the tests stay green. Then take the next step.

A test of the provider goes in `internal/provider/*_test.go`, and a check of the module in `tests/run.sh`. In the pull request, put the message of the failing test from step 1.

## A new resource

1. Write the first test in `internal/provider/<name>_test.go` and see it fail, because Terraform does not know the resource.
2. Add `internal/provider/<name>.go`, and list it in `provider.go`. Start from a resource that is there, such as `directory.go`.
   Go on test by test: make it, refuse wrong input, repair what was changed by hand, destroy it.
3. Add `examples/resources/kilatera_<name>/resource.tf`, and `import.sh` when it can be imported.
4. Run `make docs`, and add a line to [CHANGELOG.md](CHANGELOG.md).

## Commits and pull requests

- Start the title with a verb and say what changes, such as `Add the kilatera_docker_rootless resource`.
- Keep one purpose in each pull request.
- Say why in the description, how the new test failed before the change, and which checks you ran or skipped.
- Add a line to [CHANGELOG.md](CHANGELOG.md) when users notice the change.

## Review and merge

The owner reviews and merges, after CI has passed. CI does not run ShellCheck or gitleaks, so run `make lint` yourself.

## Rules for this repo

The hard limits, also for agents, are the [guardrails](CONSTRAINTS.md#guardrails).

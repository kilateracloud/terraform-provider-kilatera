# terraform-provider-kilatera

Manages what is on your own Linux servers with Terraform: folders, files, passwords, Docker Compose stacks and rootless Docker. It works over the `ssh` command of your computer and needs no agent on the server.

Version 0.1.0 is not released yet, so the Terraform Registry does not have it. Until then, [build it yourself](#use-a-local-build).

Docs: [Resources and settings](docs/index.md) · [Contributing](CONTRIBUTING.md) · [Constraints](CONSTRAINTS.md) · [Changelog](CHANGELOG.md)

## Capabilities

| Name | What it does |
|---|---|
| [`kilatera_directory`](docs/resources/directory.md) | A folder with an owner and permissions |
| [`kilatera_file`](docs/resources/file.md) | A file with content from Terraform |
| [`kilatera_password`](docs/resources/password.md) | A random password, made on the server |
| [`kilatera_compose_stack`](docs/resources/compose_stack.md) | A Docker Compose stack that is started and healthy |
| [`kilatera_docker_rootless`](docs/resources/docker_rootless.md) | Rootless Docker on Ubuntu, for a user of its own without sudo |
| [`kilatera_path`](docs/data-sources/path.md) (data source) | What is at a path on the server |
| [`modules/postgres`](modules/postgres/README.md) | Postgres 17 with a database per product, dumps and encrypted copies |

- **A destroy never deletes data.** Folders go only when they are empty, and volumes stay.
- **A plan reads the server**, so it shows what somebody changed by hand.
- **Docker as root or rootless.** `docker_host` of a stack and `rootless` of the postgres module take the daemon of `kilatera_docker_rootless`.
- **Not here:** other users, SSH settings, firewalls, other packages, and the API of a cloud.

## Repository layout

```text
terraform-provider-kilatera/
├── .githooks/            # secret check before a commit
├── .github/workflows/    # tests, and the release of a tag
├── docs/                 # written by make docs, never by hand
├── examples/             # examples that go into docs/
├── internal/provider/    # the provider: a file per resource, and its tests
│   └── scripts/          # longer scripts that run on the server
├── modules/
│   └── postgres/         # Postgres with backups, made with this provider
├── tests/                # starts a server in a container and tests on it
├── CHANGELOG.md
├── CONSTRAINTS.md
├── CONTRIBUTING.md
├── Makefile
└── main.go
```

## Quickstart

```hcl
terraform {
  required_providers {
    kilatera = {
      source  = "nandahadymulya/kilatera"
      version = "~> 0.1.0"
    }
  }
}

# A Host alias of ~/.ssh/config, so ports, keys and tunnels stay there.
provider "kilatera" {
  host = "my-server"
  sudo = true
}

resource "kilatera_directory" "app" {
  path = "/srv/app"
}

resource "kilatera_password" "app" {
  path = "${kilatera_directory.app.path}/password"
}
```

`terraform plan` shows what is missing on the server, and `terraform apply` makes it. More examples are in [docs/](docs/index.md) and [examples/](examples).

### Use a local build

Run `go build -o bin/ .` in this repository, and put this in `~/.terraformrc`, with your own path:

```hcl
provider_installation {
  dev_overrides {
    "nandahadymulya/kilatera" = "/path/to/terraform-provider-kilatera/bin"
  }
  direct {}
}
```

Terraform then uses that build and skips `terraform init` for this provider. Remove the block to go back to the registry.

## Prerequisites

**On the server**

- `sh` and the usual Linux commands, such as `stat`, `readlink` and `timeout`. A stack also needs Docker with the Compose plugin.
- A login over SSH with a key: root, or a user with passwordless sudo and `sudo = true` in the provider.
- For `kilatera_docker_rootless`: Ubuntu with systemd, and access to `download.docker.com`.

**On your computer**

- Terraform 1.11 or newer, and `ssh`.
- To work on this repository: Go (the version in [go.mod](go.mod)), Make, Docker, golangci-lint, ShellCheck and gitleaks.

## State and secrets

- `kilatera_password` keeps only the path and a version in the state, never the password.
- The content of `kilatera_file` and `kilatera_compose_stack` **is** in the state. Refer to secret files there, and do not put a secret in the content.
- Keep the state out of Git; `.gitignore` does that here.

## Checks

| Command | What it does |
|---|---|
| `make lint` | Go, Terraform and shell lint, and a search for secrets |
| `make vuln` | Known security holes in the libraries |
| `make docs` | Writes `docs/` from the code and `examples/` |
| `make test` | Every test, on servers in containers |

`make help` shows them all. CI runs on every pull request and on `main`; [CONSTRAINTS.md](CONSTRAINTS.md#must) says which check runs where.

## Releases

Add the version to [CHANGELOG.md](CHANGELOG.md), then push a tag such as `v0.1.0`. The workflow builds and signs it, and the Terraform Registry picks it up. Before the first release:

1. Make a GPG key (RSA; the registry does not take ECC keys) and save it in the repository secrets `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE`.
2. Sign in at registry.terraform.io with GitHub, add the public key, and publish this repository as a provider.

A tag also pins the module: `git::https://github.com/nandahadymulya/terraform-provider-kilatera.git//modules/postgres?ref=vX.Y.Z`.

## Contributing

This repository works [test first](CONTRIBUTING.md#test-first). Read [CONTRIBUTING.md](CONTRIBUTING.md) before a pull request, and [CONSTRAINTS.md](CONSTRAINTS.md) for the required checks.

[MIT](LICENSE)

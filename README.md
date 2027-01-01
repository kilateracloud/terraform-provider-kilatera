# terraform-provider-kilatera

This Terraform provider manages what is on your own Linux servers: folders, files, passwords, certificates, containers, Docker Compose stacks and rootless Docker. It uses the `ssh` command of your computer and needs no agent on the server.

Status: early. A version 0.x can change in a way that breaks your configuration. Read the [changelog](CHANGELOG.md) before you raise the version.

Docs: [Contributing](CONTRIBUTING.md) · [Constraints](CONSTRAINTS.md) · [Resources and settings](docs/index.md) · [Changelog](CHANGELOG.md) · [Security](SECURITY.md)

## Overview

Each name starts with `kilatera_linux_`, because it works on a Linux machine over SSH. Until version 0.2.0 the names were shorter, such as `kilatera_file`. The [changelog](CHANGELOG.md#030) says how to move.

- [`kilatera_linux_directory`](docs/resources/linux_directory.md): a folder with an owner and permissions.
- [`kilatera_linux_file`](docs/resources/linux_file.md): a file with content from Terraform.
- [`kilatera_linux_password`](docs/resources/linux_password.md): a random password, made on the server.
- [`kilatera_linux_certificate`](docs/resources/linux_certificate.md): a private key and a self-signed certificate, made on the server.
- [`kilatera_linux_container`](docs/resources/linux_container.md): a container without Compose, with its config files. It can change without an outage.
- [`kilatera_linux_compose_stack`](docs/resources/linux_compose_stack.md): a Docker Compose stack that is started and healthy.
- [`kilatera_linux_docker_rootless`](docs/resources/linux_docker_rootless.md): rootless Docker on Ubuntu, for a user of its own without sudo.
- [`kilatera_linux_path`](docs/data-sources/linux_path.md) (data source): what is at a path on the server.

How it behaves:

- **A destroy never deletes data.** It removes a folder only if the folder is empty, and volumes stay. The one exception is `purge_on_destroy` of `kilatera_linux_docker_rootless`, which is off by default.
- **A plan reads the server.** It shows what somebody changed by hand.
- **Docker runs as root or rootless.** `docker_host` of a stack takes the daemon of `kilatera_linux_docker_rootless`.
- **A path through a symbolic link is refused** for a folder, a file, a password, a certificate and the config of a container.
- **Not here:** other users, SSH settings, firewalls, other packages, and the API of a cloud.

## Prerequisites

On the server:

- `sh` and the usual Linux commands, such as `stat`, `readlink` and `timeout`.
- A login over SSH with a key: root, or a user with passwordless sudo and `sudo = true` in the provider.
- For a stack: Docker with the Compose plugin.
- For `kilatera_linux_container`: Docker, and the `flock` and `base64` programs. Ubuntu, Debian and Alpine have both programs. With `start_first`, also `nsenter` and `iptables`, so that no connection breaks.
- For `kilatera_linux_certificate`: the `openssl` program.
- For `kilatera_linux_docker_rootless`: Ubuntu with systemd, and access to `download.docker.com`. The tests use Ubuntu 24.04 and 26.04.

On your computer:

- Terraform 1.11 or newer, and `ssh`.
- To work on this repository: Go (the version in [go.mod](go.mod)), Make, Docker, golangci-lint, ShellCheck and gitleaks.

## Install

Terraform 1.11 or newer installs the provider from the [Terraform Registry](https://registry.terraform.io/providers/kilateracloud/kilatera/latest). Add it to `required_providers`, as in [Usage](#usage), and run:

```bash
terraform init
```

There are packages for macOS and Linux, on amd64 and arm64.

### Use your own build

To try a change of the provider itself, build it in a clone of this repository:

```bash
go build -o bin/ .
```

Then put this in `~/.terraformrc`, with your own path:

```hcl
provider_installation {
  dev_overrides {
    "kilateracloud/kilatera" = "/path/to/terraform-provider-kilatera/bin"
  }
  direct {}
}
```

Terraform then uses that build and skips `terraform init` for this provider. To use the registry again, remove the block.

## Usage

```hcl
terraform {
  required_providers {
    kilatera = {
      source  = "kilateracloud/kilatera"
      version = "~> 0.3.0"
    }
  }
}

# A Host alias of ~/.ssh/config, so ports, keys and tunnels stay there.
provider "kilatera" {
  host = "my-server"
  sudo = true
}

resource "kilatera_linux_directory" "app" {
  path = "/srv/app"
}

resource "kilatera_linux_password" "app" {
  path = "${kilatera_linux_directory.app.path}/password"
}
```

`terraform plan` shows what is missing on the server, and `terraform apply` makes it. More examples are in [docs/](docs/index.md) and [examples/](examples).

Keep secrets out of the state:

- `kilatera_linux_password` keeps only the path, the settings and a version in the state, never the password. `kilatera_linux_certificate` does the same for its private key.
- The content of `kilatera_linux_file` and `kilatera_linux_compose_stack`, and the `config` of `kilatera_linux_container`, **is** in the state. Do not put a secret there. Refer to a secret file.
- Keep the state out of Git. `.gitignore` does that in this repository.

## Project Structure

```text
terraform-provider-kilatera/
├── .githooks/            # secret check before a commit
├── .github/              # tests, the release of a tag, updates of libraries, templates
├── docs/                 # written by make docs, never by hand
├── examples/             # examples that go into docs/
├── internal/provider/    # the provider: a file per resource, and its tests
│   └── scripts/          # longer scripts that run on the server
├── templates/            # pages of docs/, with the group of each resource
├── tests/                # starts a server in a container and tests on it, and installs the packages
└── main.go
```

## Test

```bash
make test
```

It runs every test, on servers in containers, and needs Docker. After a merge and before a release, CI runs the rootless tests on Ubuntu 24.04 too. It also builds the packages of a release and installs one with `terraform init`. `make help` shows the other checks. [CONSTRAINTS.md](CONSTRAINTS.md#must) says which check runs where.

## Deployment

A version tag starts `.github/workflows/release.yml`, which runs all the checks of `test.yml`, and builds and signs the provider only if they pass. The Terraform Registry then takes the release.

1. Add the version to [CHANGELOG.md](CHANGELOG.md).
2. Push a tag on a commit of `main`, such as `v0.1.0`.
3. Approve the job `release` on GitHub, only if you pushed this tag and its commit is on `main`.

Before the first release:

1. Make a GPG key of the type RSA. The registry does not take ECC keys.
2. Save it in the secrets `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE` of the environment `release`, not of the repository. Only a `v*` tag can use that environment, and the owner approves each run.
3. Sign in at registry.terraform.io with GitHub, and add the public key.
4. Publish this repository as a provider.

License: [MIT](LICENSE)

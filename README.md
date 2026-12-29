# terraform-provider-kilatera

Manages what is on your own Linux servers with Terraform: folders, files, passwords, Docker Compose stacks and rootless Docker. It works over the `ssh` command of your computer and needs no agent on the server.

- [docs/](docs/index.md): every resource and setting
- [modules/postgres](modules/postgres): Postgres with backups, made with this provider

## Good to know

- **Passwords are made on the server** and are never in the plan, the state or a log. The content of `kilatera_file` and `kilatera_compose_stack` is in the state, so refer to secret files there.
- **A destroy never deletes data.** Folders go only when they are empty, and volumes stay.
- **A plan reads the server**, so it shows what somebody changed by hand.
- The server needs `sh`, `stat` and, for a stack, Docker with the Compose plugin. The login is root, or `sudo = true` with passwordless sudo.
- **Rootless Docker** (`kilatera_docker_rootless`) is for Ubuntu. It makes a user of its own, without sudo, and installs Docker. `kilatera_compose_stack` and the postgres module do not use that daemon yet; they need Docker as root.
- Not here: other users, SSH settings, firewalls, other packages, and the API of a cloud.

## Development

1. `make hooks`, once per clone
2. Change the code, then `make fmt lint docs`
3. `make test` runs everything on a server in a container

It uses only HashiCorp's plugin libraries, and the Go standard library.

## Release

Add the version to [CHANGELOG.md](CHANGELOG.md), then push a tag such as `v0.1.0`. The workflow builds and signs it, and the Terraform Registry picks it up. Before the first release:

1. Make a GPG key (RSA; the registry does not take ECC keys) and save it in the repository secrets `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE`.
2. Sign in at registry.terraform.io with GitHub, add the public key, and publish this repository as a provider.

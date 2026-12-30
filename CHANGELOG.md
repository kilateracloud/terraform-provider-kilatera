# Changelog

## 0.2.0 (not released)

- Resource `kilatera_certificate`: a private key and a self-signed certificate, made on the server with `openssl`. The key is never in the plan or the state
- The module `postgres` offers TLS 1.2 or newer, so applications can use `sslmode=require`. The backup container uses it. Connections without TLS stay possible. The server needs `openssl` and the provider 0.2.0, and the first apply restarts Postgres. `certificate_rotation` renews the certificate, which is valid for 825 days
- `purge_on_destroy` of `kilatera_docker_rootless`: a destroy, a replace or a change of user also deletes the user with all its Docker data. With the last such user, the Docker that this resource installed on a server without Docker goes too, with the images and data of the root daemon. It works only for a user that version 0.2.0 or newer made with a new home, and keeps a Docker that was there before. Helper packages and folders outside the home stay

## 0.1.1

- The provider has a new address, `kilateracloud/kilatera`, and the repository is now in the GitHub organization `kilateracloud`. The Terraform Registry has only the new address. To move a configuration from 0.1.0:
  1. Change `source` in `required_providers` to `kilateracloud/kilatera`, and `ref` of the module `postgres` to `v0.1.1`
  2. Run `terraform state replace-provider nandahadymulya/kilatera kilateracloud/kilatera`
  3. Run `terraform init`

## 0.1.0

- Resources `kilatera_directory`, `kilatera_file`, `kilatera_password` and `kilatera_compose_stack`, and data source `kilatera_path`
- Resource `kilatera_docker_rootless`: rootless Docker on Ubuntu, for a user without root rights. `kilatera_compose_stack` (`docker_host`) and the module `postgres` (`rootless`) can use it
- Module `postgres`: Postgres 17 with a database per product, scheduled dumps and encrypted copies

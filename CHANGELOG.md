# Changelog

## 0.2.0 (not released)

- `purge_on_destroy` of `kilatera_docker_rootless`: a destroy also deletes the user with all its Docker data, and the Docker that this resource installed. It works only for a user that version 0.2.0 or newer made

## 0.1.1

- The provider has a new address, `kilateracloud/kilatera`, and the repository is now in the GitHub organization `kilateracloud`. The Terraform Registry has only the new address. To move a configuration from 0.1.0:
  1. Change `source` in `required_providers` to `kilateracloud/kilatera`, and `ref` of the module `postgres` to `v0.1.1`
  2. Run `terraform state replace-provider nandahadymulya/kilatera kilateracloud/kilatera`
  3. Run `terraform init`

## 0.1.0

- Resources `kilatera_directory`, `kilatera_file`, `kilatera_password` and `kilatera_compose_stack`, and data source `kilatera_path`
- Resource `kilatera_docker_rootless`: rootless Docker on Ubuntu, for a user without root rights. `kilatera_compose_stack` (`docker_host`) and the module `postgres` (`rootless`) can use it
- Module `postgres`: Postgres 17 with a database per product, scheduled dumps and encrypted copies

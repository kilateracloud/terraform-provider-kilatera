# Changelog

## 0.1.1

- The provider has a new address, `kilateracloud/kilatera`, and the repository is now in the GitHub organization `kilateracloud`. The Terraform Registry has only the new address. A state with the old address needs `terraform state replace-provider nandahadymulya/kilatera kilateracloud/kilatera`

## 0.1.0

- Resources `kilatera_directory`, `kilatera_file`, `kilatera_password` and `kilatera_compose_stack`, and data source `kilatera_path`
- Resource `kilatera_docker_rootless`: rootless Docker on Ubuntu, for a user without root rights. `kilatera_compose_stack` (`docker_host`) and the module `postgres` (`rootless`) can use it
- Module `postgres`: Postgres 17 with a database per product, scheduled dumps and encrypted copies

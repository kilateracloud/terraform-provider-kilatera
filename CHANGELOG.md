# Changelog

## 0.1.0 (not released)

- Resources `kilatera_directory`, `kilatera_file`, `kilatera_password` and `kilatera_compose_stack`, and data source `kilatera_path`
- Resource `kilatera_docker_rootless`: rootless Docker on Ubuntu, for a user without root rights. `kilatera_compose_stack` (`docker_host`) and the module `postgres` (`rootless`) can use it
- Module `postgres`: Postgres 17 with a database per product, scheduled dumps and encrypted copies

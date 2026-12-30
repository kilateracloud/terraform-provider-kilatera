# Changelog

## 0.2.0 (not released)

- `purge_on_destroy` of `kilatera_docker_rootless`: a destroy, a replace or a change of user also deletes the user with all its Docker data. With the last such user, the Docker that this resource installed on a server without Docker goes too, with the images and data of the root daemon. It works only for a user that version 0.2.0 or newer made with a new home, and keeps Docker when any of its packages, folders or settings was there before the first apply, even an empty `/var/lib/docker`. Helper packages, the group `docker`, `/etc/docker` and folders outside the home stay
- `kilatera_docker_rootless` tries up to three times to start the systemd manager of its user, and then shows its log

## 0.1.1

- The provider has a new address, `kilateracloud/kilatera`, and the repository is now in the GitHub organization `kilateracloud`. The Terraform Registry has only the new address. To move a configuration from 0.1.0:
  1. Change `source` in `required_providers` to `kilateracloud/kilatera`, and `ref` of the module `postgres` to `v0.1.1`
  2. Run `terraform state replace-provider nandahadymulya/kilatera kilateracloud/kilatera`
  3. Run `terraform init`

## 0.1.0

- Resources `kilatera_directory`, `kilatera_file`, `kilatera_password` and `kilatera_compose_stack`, and data source `kilatera_path`
- Resource `kilatera_docker_rootless`: rootless Docker on Ubuntu, for a user without root rights. `kilatera_compose_stack` (`docker_host`) and the module `postgres` (`rootless`) can use it
- Module `postgres`: Postgres 17 with a database per product, scheduled dumps and encrypted copies

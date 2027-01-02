# Changelog

## 0.3.0

- Resource `kilatera_owl_container`: a container without Docker Compose, so no file on the server has its settings. It writes the config files of the container, tests them before they reach it, and loads them without a restart. With `start_first`, a new container starts next to the old one, and takes over when it is healthy. When something fails, the old container and files come back. A container that Compose or a person made can be imported
- Each resource and data source starts with `kilatera_owl_`, for OWL, the Owner-managed Workload Layer: what runs on your own machines. The table below has the old and new names. The provider, its settings, the behavior and what is on a server stay the same
- `kilatera_owl_secret`, the new name of `kilatera_password`, also stores a secret that you give in `value`, such as a token. It is not in the state, and not in a saved plan when it comes from an `ephemeral` variable
- `kilatera_owl_file` and `kilatera_owl_stack` keep the old file when the connection breaks while they send a new one. Before, a part of it could take its place, and a stack could lose containers
- The module `postgres` is not in this repository any more. It is the module [`sql_postgres`](https://registry.terraform.io/modules/kilateracloud/modules/kilatera/latest/submodules/sql_postgres) of [terraform-kilatera-modules](https://github.com/kilateracloud/terraform-kilatera-modules). The module of 0.2.0 does not work with this version of the provider

To move a configuration from 0.2.0:

1. With version 0.2.0, apply until the plan is empty
2. Change `version` in `required_providers` to `~> 0.3.0`
3. Change the name of each resource and data source, also where the configuration refers to it:

   | 0.2.0 | 0.3.0 |
   |---|---|
   | `kilatera_directory` | `kilatera_owl_directory` |
   | `kilatera_file` | `kilatera_owl_file` |
   | `kilatera_path` (data source) | `kilatera_owl_path` |
   | `kilatera_password` | `kilatera_owl_secret` |
   | `kilatera_certificate` | `kilatera_owl_certificate` |
   | `kilatera_compose_stack` | `kilatera_owl_stack` |
   | `kilatera_docker_rootless` | `kilatera_owl_runtime` |

4. Write a `moved` block for each resource, from the old name to the new one. A data source needs none:

   ```hcl
   moved {
     from = kilatera_directory.app
     to   = kilatera_owl_directory.app
   }
   ```

5. If you use the module `postgres`: in its block, change `source` to `kilateracloud/modules/kilatera//modules/sql_postgres` and add `version = "~> 0.1.0"`. Keep the name of the block. With rootless Docker, also change its input `rootless` to `runtime`. [More about this move](https://github.com/kilateracloud/terraform-kilatera-modules/blob/main/modules/sql_postgres/README.md#first-time-on-a-server)
6. Run `terraform init -upgrade` and `terraform plan`. The plan shows only moves: 0 to add, 0 to change, 0 to destroy. If it shows more, do not apply
7. Apply. Keep the `moved` blocks until each state has moved

## 0.2.0

- The provider has a new address, `kilateracloud/kilatera`, and the repository is now in the GitHub organization `kilateracloud`. The Terraform Registry has only the new address
- Resource `kilatera_certificate`: a private key and a self-signed certificate, made on the server with `openssl`. The key is never in the plan or the state
- The module `postgres` offers TLS 1.2 or newer, so applications can use `sslmode=require`. The backup container uses it. Connections without TLS stay possible. `certificate_rotation` renews the certificate, which is valid for 825 days
- The networks of the module `postgres` have only hyphens: `db-postgres-shop-db` for the database `shop_db`. Nothing changes for a database without an underscore
- `purge_on_destroy` of `kilatera_docker_rootless`: a destroy, a replace or a change of user also deletes the user with all its Docker data. With the last such user, the Docker that this resource installed on a server without Docker goes too, with the images and data of the root daemon. It works only for a user that version 0.2.0 or newer made with a new home, and keeps Docker when any of its packages, folders or settings was there before the first apply, even an empty `/var/lib/docker`. Helper packages, the group `docker`, `/etc/docker` and folders outside the home stay
- `kilatera_docker_rootless` tries up to three times to start the systemd manager of its user, and then shows its log

To move a configuration from 0.1.0:

1. Install `openssl` on the server
2. Change `source` in `required_providers` to `kilateracloud/kilatera` and `version` to `~> 0.2.0`. In the `source` of the module `postgres`, change `nandahadymulya` to `kilateracloud` and `ref` to `v0.2.0`. Where an application in the configuration has the old name of a network, change it too
3. Run `terraform state replace-provider nandahadymulya/kilatera kilateracloud/kilatera`
4. Run `terraform init`
5. Only when a database has an underscore in its name: stop its applications, and run `docker compose down` in the folder of the module, `/mnt/postgres`. For rootless Docker, first type the `docker` function from the [README of the module](https://github.com/kilateracloud/terraform-provider-kilatera/blob/v0.2.0/modules/postgres/README.md#rootless-docker). All databases are down until the next step ends. The data stays
6. Plan and apply. Postgres and its backup container restart
7. Connect each other application to the new name of its network, and start it. If `docker network ls` still shows the old network, remove it with `docker network rm`

## 0.1.0

- Resources `kilatera_directory`, `kilatera_file`, `kilatera_password` and `kilatera_compose_stack`, and data source `kilatera_path`
- Resource `kilatera_docker_rootless`: rootless Docker on Ubuntu, for a user without root rights. `kilatera_compose_stack` (`docker_host`) and the module `postgres` (`rootless`) can use it
- Module `postgres`: Postgres 17 with a database per product, scheduled dumps and encrypted copies

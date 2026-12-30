# postgres

One Postgres server for the applications on the same Docker host. Every database has its own owner and its own network. Dumps are made every 6 hours and copied to Cloudflare R2, encrypted. Every setting is in [variables.tf](variables.tf).

All databases share one server: a restart, a full disk or a lack of memory hits all of them.

```hcl
provider "kilatera" {
  host = "my-server"
}

module "postgres" {
  source = "git::https://github.com/kilateracloud/terraform-provider-kilatera.git//modules/postgres?ref=v0.2.0"

  databases = {
    example_db = { owner = "example_usdb" }
  }
}
```

## First time on a server

The server needs Docker with the Compose plugin, as root or [rootless](#rootless-docker). It also needs the `openssl` program, which makes the [certificate](#tls).

1. Put `rclone.conf` on the server ([Offsite copies](#offsite-copies)). The plan stops without it.
2. Apply. It makes the folders, passwords and certificate, then starts everything and waits until it is healthy.
3. Try a [restore](#restore) before real data goes in.

On the server, in `/mnt/postgres`: `data`, `backups`, `secrets`, and the Compose file and scripts of this module.

## Daily changes

- **Patch:** raise `ref`, or set `image`, tag and digest. `docker buildx imagetools inspect postgres:17-alpine` shows the newest digest. Nothing tells you about a new version yet.
- **New database:** add a line to `databases`. Its password is made on the server.
- **New owner name:** change `owner`; the role is renamed and keeps its tables.
- **New passwords:** change `password_rotation` for all of them. For one, write it into its file and apply. Either way the applications need the new one.
- **Removing a database** from the list leaves its data, but its password file goes. Drop it by hand after a backup.
- **A change to Postgres restarts it.** All databases are away for a few seconds.
- **Version 18** keeps its data in another folder and needs a migration, so the module refuses it.

## Rootless Docker

```hcl
resource "kilatera_docker_rootless" "apps" {
  user = "apps"
}

module "postgres" {
  # source and databases as above
  rootless = kilatera_docker_rootless.apps
}
```

- Choose it **before the first apply**. The files of one kind of daemon do not fit the other: to move, start in an empty `directory` and [restore](#restore) a dump. The same goes for another `user` of the rootless daemon.
- With offsite copies, make the user first: `terraform apply -target=kilatera_docker_rootless.apps`. Then the owner of `rclone.conf` is `subuid_start + 69` and `subgid_start + 69` of that resource, instead of `70:70`. The plan names it when it is wrong.
- Before you use a `docker` command on this page, type this in the shell of root. It runs Docker as the user `apps`, because that user controls the socket: `docker() { runuser -u apps -- env HOME=/home/apps DOCKER_HOST=unix:///run/user/$(id -u apps)/docker.sock docker "$@"; }`
- `directory` and the folders above it must belong to root, without write access for others or a symbolic link in the path.
- An application joins the networks only when it runs on the same daemon.

## Connecting an application

The application joins the network `db-postgres-<database>`, with a hyphen for each underscore, such as `db-postgres-shop-db` for `shop_db`, and uses `postgres://<owner>:<password>@db-postgres:5432/<database>?sslmode=require`. The password is in `/mnt/postgres/secrets/databases/<database>`. No port is published, and the superuser works only inside the container: `docker exec -it db-postgres psql -U postgres`.

## TLS

From version 0.2.0, Postgres accepts TLS 1.2 or newer. The server needs `openssl`. Add `sslmode=require` to the URL of each application. The backup container uses it too.

Connections without TLS stay possible in this version. Thus an application that does not use TLS continues to work after the update.

Some drivers check the certificate also with `sslmode=prefer` or `sslmode=require`. One example is node-postgres. `libpq` does the same with `sslmode=require` when the file `~/.postgresql/root.crt` exists. These drivers refuse the self-signed certificate. For such a driver, use `verify-full` as this section shows, or the setting of the driver that skips the check.

What `sslmode=require` does and does not prove:

- It makes sure that the connection is encrypted. A person who only listens on the network cannot read the data.
- It does not prove that the application talks to this Postgres. The application accepts any certificate, so an attacker on the network path can pretend to be Postgres.
- It applies only to the application that sets it. Other applications can still connect without TLS.

The server makes a private key and a self-signed certificate for the name `db-postgres`. They are in `/mnt/postgres/secrets/tls`, as `server.key` and `server.crt`. The key stays on the server and is not in the Terraform state.

To also check the identity of Postgres, give the application a copy of `server.crt`. Then use `sslmode=verify-full&sslrootcert=<path of the copy>`.

### Renew the certificate

The certificate is valid for 825 days. Nothing renews it automatically, and nothing warns before it expires. `openssl x509 -noout -enddate -in /mnt/postgres/secrets/tls/server.crt` shows the end date.

1. Change `certificate_rotation` to a new text, such as the date.
2. Apply. The server makes a new key and certificate, and Postgres restarts. The passwords stay the same.
3. If an application has a copy of `server.crt`, give it the new copy.

## Offsite copies

Make a private bucket first, with rules that keep a copy longer than the server does. This module never deletes a copy.

1. In the Cloudflare dashboard, make an R2 API token with **Object Read & Write** for that bucket only.
2. On your own computer, make two random passwords, keep both in your password manager, and run each through `rclone obscure -`.
3. Write `/mnt/postgres/secrets/rclone.conf` on the server, owner `70:70` (another one for [rootless Docker](#rootless-docker)), mode `0400`. Make the folder first with `install -d -m 0711 /mnt/postgres /mnt/postgres/secrets`:

```ini
[r2]
type = s3
provider = Cloudflare
access_key_id = <access key id>
secret_access_key = <secret access key>
region = auto
endpoint = https://<account id>.r2.cloudflarestorage.com
no_check_bucket = true

[backup]
type = crypt
remote = r2:<bucket>
password = <obscured password 1>
password2 = <obscured password 2>
```

**Without the two passwords the copies cannot be read**, also not by Cloudflare.

## Restore

Data written after the last dump is lost. Restore into an empty database that is in the list:

```bash
docker exec db-postgres-offsite rclone lsf backup:
docker exec db-postgres-offsite rclone cat backup:<dump> |
  docker exec -i db-postgres pg_restore -U postgres -d <database> \
    --exit-on-error --single-transaction --no-owner --role=<owner>
```

A new server has a new certificate. Give the new `server.crt` to each application that has a copy.

`db-postgres-backup` and `db-postgres-offsite` turn `unhealthy` when a dump or a copy is late. Watch that from the monitoring of the server.

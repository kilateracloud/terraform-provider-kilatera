# One Postgres server for the applications on the same Docker host. Each database has its own network.
# No port is published: an application reaches its database by joining that network.

locals {
  # The postgres user of the Alpine image.
  user = "70:70"
  # The same user as the server sees it: a rootless daemon shifts the numbers of a container.
  owner = var.rootless == null ? local.user : "${var.rootless.subuid_start + 69}:${var.rootless.subgid_start + 69}"
}

resource "kilatera_directory" "root" {
  path = var.directory
  mode = "0711"
}

resource "kilatera_directory" "this" {
  for_each = {
    scripts = { owner = "0:0", mode = "0755" }
    secrets = { owner = "0:0", mode = "0711" }
    data    = { owner = local.owner, mode = "0700" }
    backups = { owner = local.owner, mode = "0700" }
  }

  path  = "${kilatera_directory.root.path}/${each.key}"
  owner = each.value.owner
  mode  = each.value.mode
}

resource "kilatera_directory" "databases" {
  path = "${kilatera_directory.this["secrets"].path}/databases"
  mode = "0711"
}

resource "kilatera_password" "database" {
  for_each = var.databases

  path     = "${kilatera_directory.databases.path}/${each.key}"
  owner    = local.owner
  rotation = var.password_rotation
}

resource "kilatera_password" "backup" {
  path     = "${kilatera_directory.this["secrets"].path}/backup.password"
  owner    = local.owner
  rotation = var.password_rotation
}

resource "kilatera_certificate" "this" {
  path     = "${kilatera_directory.this["secrets"].path}/tls"
  owner    = local.owner
  names    = [var.name]
  rotation = var.certificate_rotation
}

resource "kilatera_file" "script" {
  for_each = fileset("${path.module}/scripts", "*")

  path    = "${kilatera_directory.this["scripts"].path}/${each.key}"
  content = file("${path.module}/scripts/${each.key}")
}

# Holds the keys of the bucket, so it is put on the server by hand and never read here.
data "kilatera_path" "rclone" {
  count = var.offsite != null ? 1 : 0
  path  = "${var.directory}/secrets/rclone.conf"

  lifecycle {
    postcondition {
      condition     = self.exists && self.owner == local.owner && self.mode == "0400"
      error_message = "Put rclone.conf in ${var.directory}/secrets, owner ${local.owner}, mode 0400. The README of the module says how."
    }
  }
}

resource "kilatera_compose_stack" "this" {
  directory    = kilatera_directory.root.path
  content      = local.compose
  docker_host  = try(var.rootless.docker_host, null)
  wait_seconds = 420

  depends_on = [kilatera_directory.this, kilatera_file.script]
}

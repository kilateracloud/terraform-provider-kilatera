locals {
  offsite_interval_minutes = 15

  settings = {
    # 5 above the limits of all databases: 3 for the backup role, the rest for the superuser.
    max_connections                     = max(100, 5 + sum([for db in var.databases : db.connection_limit]))
    shared_buffers                      = "${floor(var.memory_mb / 4)}MB"
    effective_cache_size                = "${floor(var.memory_mb * 3 / 4)}MB"
    maintenance_work_mem                = "${floor(var.memory_mb / 16)}MB"
    work_mem                            = "4MB"
    max_wal_size                        = "1GB"
    wal_compression                     = "on"
    random_page_cost                    = "1.1"
    idle_in_transaction_session_timeout = "60s"
    log_min_duration_statement          = "1s"
    log_lock_waits                      = "on"
    # Values of slow statements may be personal data.
    log_parameter_max_length = "0"
    ssl                      = "on"
    ssl_cert_file            = "/run/secrets/tls/server.crt"
    ssl_key_file             = "/run/secrets/tls/server.key"
    ssl_min_protocol_version = "TLSv1.2"
  }

  # A changed script or password has to restart the containers that read it.
  script_labels = { for service, files in {
    postgres = ["start.sh", "role.sql", "backup.sql", "database.sql"]
    backup   = ["backup.sh"]
    offsite  = ["offsite.sh"]
  } : service => sha256(join("", [for f in files : file("${path.module}/scripts/${f}")])) }
  passwords_label = join(" ", concat([kilatera_password.backup.version], [for p in kilatera_password.database : p.version]))

  common = {
    user         = local.user
    restart      = "unless-stopped"
    read_only    = true
    cap_drop     = ["ALL"]
    security_opt = ["no-new-privileges:true"]
    logging      = { driver = "json-file", options = { max-size = "10m", max-file = "3" } }
  }
  helper = merge(local.common, { init = true, command = ["run"], mem_limit = "256m", memswap_limit = "256m" })
  check  = { interval = "60s", timeout = "5s", retries = 3, start_period = "120s", start_interval = "2s" }

  postgres_service = merge(local.common, {
    container_name = var.name
    image          = var.image
    entrypoint     = ["sh", "/scripts/start.sh"]
    command        = concat(["postgres"], flatten([for key, value in local.settings : ["-c", "${key}=${value}"]]))
    environment = {
      PGDATA      = "/var/lib/postgresql/data/pgdata"
      BACKUP_USER = var.backup.user
      DATABASES   = join("\n", [for name, db in var.databases : "${name} ${db.owner} ${db.connection_limit}"])
    }
    labels = { scripts = local.script_labels.postgres, passwords = local.passwords_label, certificate = kilatera_certificate.this.version }
    # SIGINT is the fast shutdown of Postgres: it ends sessions and writes everything to disk.
    stop_signal       = "SIGINT"
    stop_grace_period = "60s"
    mem_limit         = "${var.memory_mb}m"
    memswap_limit     = "${var.memory_mb}m"
    shm_size          = "256m"
    tmpfs             = ["/tmp:mode=1777,size=64m", "/run/postgresql:uid=70,gid=70,mode=0700,size=1m"]
    volumes = [
      "${var.directory}/scripts:/scripts:ro",
      "${var.directory}/data:/var/lib/postgresql/data",
      "${var.directory}/secrets/databases:/run/secrets/databases:ro",
      "${var.directory}/secrets/backup.password:/run/secrets/backup.password:ro",
      "${var.directory}/secrets/tls:/run/secrets/tls:ro",
    ]
    networks = { for network in concat(keys(var.databases), ["backup"]) : network => { aliases = [var.name] } }
    # start.sh opens TCP last, so this stays unhealthy until it has gone through every database.
    healthcheck = {
      test           = ["CMD-SHELL", "pg_isready -q -h 127.0.0.1 -U \"$$BACKUP_USER\""]
      interval       = "15s"
      timeout        = "5s"
      retries        = 4
      start_period   = "240s"
      start_interval = "2s"
    }
  })

  backup_service = merge(local.helper, {
    container_name = "${var.name}-backup"
    image          = var.image
    entrypoint     = ["sh", "/scripts/backup.sh"]
    environment = {
      PGHOST           = var.name
      PGUSER           = var.backup.user
      PGSSLMODE        = "require"
      INTERVAL_SECONDS = tostring(var.backup.interval_hours * 3600)
      KEEP_DAYS        = tostring(var.backup.keep_days)
      DATABASES        = join("\n", keys(var.databases))
    }
    labels = { scripts = local.script_labels.backup, passwords = local.passwords_label }
    # The image asks for SIGINT, which backup.sh does not stop on.
    stop_signal = "SIGTERM"
    tmpfs       = ["/tmp:mode=1777,size=16m"]
    volumes = [
      "${var.directory}/scripts:/scripts:ro",
      "${var.directory}/backups:/var/lib/postgresql/data",
      "${var.directory}/secrets/backup.password:/run/secrets/backup.password:ro",
    ]
    networks   = ["backup"]
    depends_on = { postgres = { condition = "service_healthy" } }
    # Unhealthy when the newest dump of any database is an hour later than it should be.
    healthcheck = merge(local.check, {
      test = ["CMD-SHELL", "echo \"$$DATABASES\" | while read -r db; do find /var/lib/postgresql/data -name \"$$db-*.dump\" -mmin -${var.backup.interval_hours * 60 + 60} | grep -q . || exit 1; done"]
    })
  })

  offsite_services = { for o in var.offsite[*] : "offsite" => merge(local.helper, {
    container_name = "${var.name}-offsite"
    image          = o.image
    entrypoint     = ["sh", "/scripts/offsite.sh"]
    environment = {
      REMOTE           = o.remote
      INTERVAL_SECONDS = tostring(local.offsite_interval_minutes * 60)
      RCLONE_CONFIG    = "/run/secrets/rclone.conf"
      RCLONE_CACHE_DIR = "/tmp/rclone"
    }
    labels = { scripts = local.script_labels.offsite, settings = data.kilatera_path.rclone[0].version }
    tmpfs  = ["/tmp:mode=1777,size=64m"]
    volumes = [
      "${var.directory}/scripts:/scripts:ro",
      "${var.directory}/backups:/backups:ro",
      "${var.directory}/secrets/rclone.conf:/run/secrets/rclone.conf:ro",
    ]
    networks = ["offsite"]
    healthcheck = merge(local.check, {
      test = ["CMD-SHELL", "find /tmp/copied -mmin -${local.offsite_interval_minutes * 3} | grep -q ."]
    })
  }) }

  compose = join("", ["# Written by Terraform. Change the settings in Git, not here.\n", yamlencode({
    name     = var.name
    services = merge({ postgres = local.postgres_service, backup = local.backup_service }, local.offsite_services)
    # One for each database, so two applications do not see each other. Internal: Postgres has no way out.
    networks = merge(
      { for network in concat(keys(var.databases), ["backup"]) : network => { name = "${var.name}-${replace(network, "_", "-")}", internal = true } },
      { for o in var.offsite[*] : "offsite" => { name = "${var.name}-offsite" } },
    )
  })])
}

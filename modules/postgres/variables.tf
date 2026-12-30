variable "name" {
  description = "Name of the Postgres container. The networks and backup containers start with it."
  type        = string
  default     = "db-postgres"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,40}[a-z0-9]$", var.name))
    error_message = "name must be 3 to 42 lowercase letters, digits or hyphens, starting with a letter and not ending with a hyphen."
  }
}

variable "databases" {
  description = "Databases by name. Each has its own owner role, which the application signs in with and which cannot open the other databases. Removing an entry leaves its database in place."
  type = map(object({
    owner            = string
    connection_limit = optional(number, 25)
  }))

  validation {
    condition     = length(var.databases) > 0 && alltrue([for name in keys(var.databases) : can(regex("^[a-z][a-z0-9_]{0,62}$", name)) && !contains(["postgres", "template0", "template1", "backup", "offsite"], name)])
    error_message = "databases needs at least one entry. A name has 1 to 63 lowercase letters, digits or underscores, starts with a letter, and is not a database Postgres makes itself, backup or offsite."
  }

  validation {
    condition     = alltrue([for db in var.databases : can(regex("^[a-z][a-z0-9_]{0,62}$", db.owner)) && !startswith(db.owner, "pg_") && db.owner != "postgres"])
    error_message = "An owner has 1 to 63 lowercase letters, digits or underscores, starts with a letter, and is not postgres or pg_*."
  }

  validation {
    condition     = length(distinct([for db in var.databases : db.owner])) == length(var.databases)
    error_message = "Every database needs its own owner."
  }

  validation {
    condition     = alltrue([for db in var.databases : db.connection_limit >= 1 && floor(db.connection_limit) == db.connection_limit])
    error_message = "connection_limit must be a whole number of at least 1."
  }

  validation {
    condition     = sum(concat([0], [for db in var.databases : db.connection_limit])) <= 495
    error_message = "The connection_limit of all databases together must be at most 495."
  }
}

variable "directory" {
  description = "Folder on the server for the data, the dumps, the passwords, the certificate and the Compose file."
  type        = string
  default     = "/mnt/postgres"

  validation {
    condition     = can(regex("^(/[A-Za-z0-9_-]+)+$", var.directory))
    error_message = "directory must be an absolute path without a slash at the end."
  }
}

variable "image" {
  description = "Postgres 17 Alpine image, pinned by digest. Version 18 keeps its data in another folder and needs a migration."
  type        = string
  default     = "postgres:17.12-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325"

  validation {
    condition     = can(regex("^postgres:17[.0-9]*-alpine[.0-9]*@sha256:[a-f0-9]{64}$", var.image))
    error_message = "image must be postgres:17-alpine or a 17.x-alpine tag, with its sha256 digest."
  }
}

variable "memory_mb" {
  description = "Memory limit of the Postgres container in MB. shared_buffers and effective_cache_size follow it."
  type        = number
  default     = 1024

  validation {
    condition     = var.memory_mb >= 512 && floor(var.memory_mb) == var.memory_mb
    error_message = "memory_mb must be a whole number of at least 512."
  }
}

variable "backup" {
  description = "Role that dumps every database, how often, and how long a dump stays on the host. The role reads everything and writes nothing."
  type = object({
    user           = optional(string, "backup_usdb")
    interval_hours = optional(number, 6)
    keep_days      = optional(number, 7)
  })
  default = {}

  validation {
    condition     = can(regex("^[a-z][a-z0-9_]{0,62}$", var.backup.user)) && !startswith(var.backup.user, "pg_") && !contains(concat(["postgres"], [for db in var.databases : db.owner]), var.backup.user)
    error_message = "backup.user has 1 to 63 lowercase letters, digits or underscores, starts with a letter, and is not postgres, pg_* or the owner of a database."
  }

  validation {
    condition     = var.backup.interval_hours >= 1 && var.backup.interval_hours <= 24 && floor(var.backup.interval_hours) == var.backup.interval_hours
    error_message = "backup.interval_hours must be a whole number from 1 to 24."
  }

  validation {
    condition     = var.backup.keep_days >= 2 && floor(var.backup.keep_days) == var.backup.keep_days
    error_message = "backup.keep_days must be a whole number of at least 2."
  }
}

variable "offsite" {
  description = "Copies every dump off the host with rclone. remote is the crypt remote in secrets/rclone.conf of directory. Null keeps dumps on the host only, which is not enough for production."
  type = object({
    remote = optional(string, "backup:")
    image  = optional(string, "rclone/rclone:1.76.1@sha256:62dae32d3bf7a5d665b6bdb184ae8a154f94a4ef3481de0172d9f25768166134")
  })
  default = {}

  validation {
    condition     = var.offsite == null || can(regex("^[A-Za-z0-9_-]+:[A-Za-z0-9/_-]*$", var.offsite.remote))
    error_message = "offsite.remote must look like name: or name:folder."
  }

  validation {
    condition     = var.offsite == null || can(regex("@sha256:[a-f0-9]{64}$", var.offsite.image))
    error_message = "offsite.image must be pinned by its sha256 digest."
  }
}

variable "password_rotation" {
  description = "Any text, such as a date. Another text makes new passwords for every database and the backup role, and restarts Postgres. The applications then need the new ones."
  type        = string
  default     = null
}

variable "certificate_rotation" {
  description = "Any text, such as a date. Another text makes a new key and certificate for TLS, and restarts Postgres. Passwords stay."
  type        = string
  default     = null
}

variable "rootless" {
  description = "The kilatera_docker_rootless resource whose daemon runs Postgres. Null uses Docker as root. Choose before the first apply: the files of one, or of another user, do not fit the other."
  type = object({
    docker_host  = string
    subuid_start = number
    subgid_start = number
  })
  default = null
}

terraform {
  required_providers {
    kilatera = { source = "kilateracloud/kilatera" }
  }
}

provider "kilatera" {
  host = "test-server"
}

variable "image" {
  type    = string
  default = null
}

variable "databases" {
  type = map(object({ owner = string, connection_limit = optional(number, 25) }))
  default = {
    a_db = { owner = "a_usdb" }
    b_db = { owner = "b_usdb", connection_limit = 7 }
  }
}

variable "rotation" {
  type    = string
  default = null
}

variable "certificate_rotation" {
  type    = string
  default = null
}

variable "rootless" {
  type    = bool
  default = false
}

resource "kilatera_docker_rootless" "apps" {
  count = var.rootless ? 1 : 0
  user  = "apps"
}

module "postgres" {
  source = "../../modules/postgres"

  image                = coalesce(var.image, "postgres:17.12-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325")
  databases            = var.databases
  password_rotation    = var.rotation
  certificate_rotation = var.certificate_rotation
  rootless             = one(kilatera_docker_rootless.apps)
}

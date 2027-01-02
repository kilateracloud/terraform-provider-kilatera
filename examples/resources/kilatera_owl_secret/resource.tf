# The server generates this one.
resource "kilatera_owl_secret" "app" {
  path     = "/srv/app/password"
  owner    = "1000:1000"
  rotation = "2027-01"
}

variable "tunnel_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

# You give this one. An ephemeral variable keeps it out of a saved plan.
resource "kilatera_owl_secret" "tunnel" {
  path  = "/srv/tunnel/token"
  value = var.tunnel_token
}

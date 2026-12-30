output "host" {
  description = "Host name of Postgres on every network of this module. For the database URL of an application; the port is 5432."
  value       = var.name
  depends_on  = [kilatera_compose_stack.this]
}

output "databases" {
  description = "Owner, network and password file of each database. An application joins the network and signs in as the owner."
  value = { for name, db in var.databases : name => {
    owner         = db.owner
    network_name  = "${var.name}-${replace(name, "_", "-")}"
    password_file = kilatera_password.database[name].path
  } }
  depends_on = [kilatera_compose_stack.this]
}

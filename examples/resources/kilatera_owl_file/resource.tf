resource "kilatera_owl_file" "config" {
  path    = "/srv/app/config.json"
  content = jsonencode({ log = "info" })
}

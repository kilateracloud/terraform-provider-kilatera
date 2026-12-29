resource "kilatera_file" "config" {
  path    = "/srv/app/config.json"
  content = jsonencode({ log = "info" })
}

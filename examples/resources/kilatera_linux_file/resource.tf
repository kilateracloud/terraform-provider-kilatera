resource "kilatera_linux_file" "config" {
  path    = "/srv/app/config.json"
  content = jsonencode({ log = "info" })
}

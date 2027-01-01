resource "kilatera_linux_certificate" "app" {
  path     = "/srv/app/tls"
  owner    = "1000:1000"
  names    = ["app", "app.internal"]
  rotation = "2026-12"
}

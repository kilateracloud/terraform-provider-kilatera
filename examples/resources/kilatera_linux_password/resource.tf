resource "kilatera_linux_password" "app" {
  path     = "/srv/app/password"
  owner    = "1000:1000"
  rotation = "2026-12"
}

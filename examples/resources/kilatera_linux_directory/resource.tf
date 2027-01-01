resource "kilatera_linux_directory" "app" {
  path = "/srv/app"
  mode = "0750"
}

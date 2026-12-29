# The login needs sudo; the user that runs Docker never gets it.
provider "kilatera" {
  host = "my-server"
  sudo = true
}

resource "kilatera_docker_rootless" "apps" {
  user       = "apps"
  memory_max = "2G"
}

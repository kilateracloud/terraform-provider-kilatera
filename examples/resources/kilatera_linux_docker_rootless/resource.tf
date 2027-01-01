# The login needs sudo; the user that runs Docker never gets it.
provider "kilatera" {
  host = "my-server"
  sudo = true
}

resource "kilatera_linux_docker_rootless" "apps" {
  user       = "apps"
  memory_max = "2G"
}

resource "kilatera_linux_directory" "web" {
  path = "/srv/web"
}

resource "kilatera_linux_compose_stack" "web" {
  directory   = kilatera_linux_directory.web.path
  docker_host = kilatera_linux_docker_rootless.apps.docker_host
  content = yamlencode({
    name     = "web"
    services = { web = { image = "nginx:1.29-alpine", ports = ["8080:80"] } }
  })
}

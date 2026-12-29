# The login needs sudo; the user that runs Docker never gets it.
provider "kilatera" {
  host = "my-server"
  sudo = true
}

resource "kilatera_docker_rootless" "apps" {
  user       = "apps"
  memory_max = "2G"
}

resource "kilatera_directory" "web" {
  path = "/srv/web"
}

resource "kilatera_compose_stack" "web" {
  directory   = kilatera_directory.web.path
  docker_host = kilatera_docker_rootless.apps.docker_host
  content = yamlencode({
    name     = "web"
    services = { web = { image = "nginx:1.29-alpine", ports = ["8080:80"] } }
  })
}

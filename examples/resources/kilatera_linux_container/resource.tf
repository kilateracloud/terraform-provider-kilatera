# A web server that changes without an outage. The network web exists already.
resource "kilatera_linux_container" "web" {
  name     = "web"
  image    = "nginx:1.30.8-alpine@sha256:8eb04fe3b385090e9aa02961f77398ad09b6bf33ab07f6669a5bb7acce22c0d3"
  networks = { web = { aliases = ["www"] } }

  config = {
    "/etc/nginx/conf.d" = {
      directory = "/srv/web/conf.d"
      files     = { "site.conf" = file("${path.module}/site.conf") }
    }
  }
  check  = ["nginx", "-t"]
  reload = ["nginx", "-s", "reload"]

  healthcheck = {
    command = ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1/"]
  }
  memory_mb   = 256
  start_first = true
}

# A program with data: the old container stops before the new one starts.
resource "kilatera_linux_container" "app" {
  name     = "app"
  image    = "registry.example.com/app:1.4.2"
  networks = { web = {} }

  mounts = {
    "/data"                 = { source = "/srv/app/data", read_only = false }
    "/run/secrets/password" = { source = kilatera_linux_password.app.path }
  }
  read_only = true
  cap_drop  = ["ALL"]
}

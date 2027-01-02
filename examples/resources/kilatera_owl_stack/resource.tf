resource "kilatera_owl_stack" "app" {
  directory = "/srv/app"
  content = yamlencode({
    name = "app"
    services = {
      web = {
        image   = "nginx:1.29-alpine"
        volumes = ["/srv/app/config.json:/config.json:ro", "/srv/app/password:/run/secrets/password:ro"]
        # A new password or file replaces the container.
        labels = {
          password = kilatera_owl_password.app.version
          config   = sha256(kilatera_owl_file.config.content)
        }
      }
    }
  })
}

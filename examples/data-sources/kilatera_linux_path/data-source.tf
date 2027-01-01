data "kilatera_linux_path" "keys" {
  path = "/srv/app/keys.conf"

  lifecycle {
    postcondition {
      condition     = self.exists && self.mode == "0400"
      error_message = "Put keys.conf on the server first, mode 0400."
    }
  }
}

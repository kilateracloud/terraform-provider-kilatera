terraform {
  required_version = ">= 1.11"

  required_providers {
    kilatera = {
      source  = "nandahadymulya/kilatera"
      version = "~> 0.1.0"
    }
  }
}

# A Host alias of ~/.ssh/config, so ports, keys and tunnels stay there.
provider "kilatera" {
  host = "my-server"
}

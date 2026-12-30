terraform {
  required_version = ">= 1.11"

  required_providers {
    kilatera = {
      source  = "kilateracloud/kilatera"
      version = ">= 0.2.0, < 1.0.0"
    }
  }
}

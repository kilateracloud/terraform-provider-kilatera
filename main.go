package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/nandahadymulya/terraform-provider-kilatera/internal/provider"
)

var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "run for a debugger")
	flag.Parse()
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/nandahadymulya/kilatera",
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}

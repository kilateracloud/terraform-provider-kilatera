package owl_test

import (
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/owl"
	"github.com/kilateracloud/terraform-provider-kilatera/internal/provider"
)

func init() {
	owl.Factories = map[string]func() (tfprotov6.ProviderServer, error){
		"kilatera": providerserver.NewProtocol6WithError(provider.New("test")()),
	}
}

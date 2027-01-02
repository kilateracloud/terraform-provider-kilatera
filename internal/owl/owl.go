// Package owl has the resources of the Owner-managed Workload Layer, which work on a server over SSH.
package owl

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

func Resources() []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &directoryResource{} },
		func() resource.Resource { return &fileResource{} },
		func() resource.Resource { return &secretResource{} },
		func() resource.Resource { return &certificateResource{} },
		func() resource.Resource { return &stackResource{} },
		func() resource.Resource { return &containerResource{} },
		func() resource.Resource { return &runtimeResource{} },
	}
}

func DataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return &pathDataSource{} }}
}

// client holds the connection; every resource embeds it.
type client struct{ remote *ssh.Server }

func (c *client) connect(data any, diags *diag.Diagnostics) {
	if data == nil {
		return
	}
	if missing, ok := data.(diag.Diagnostic); ok {
		diags.Append(missing)
		return
	}
	r, ok := data.(*ssh.Server)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("%T", data))
		return
	}
	c.remote = r
}

func (c *client) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c.connect(req.ProviderData, &resp.Diagnostics)
}

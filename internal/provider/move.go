package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

const ownAddress = "registry.terraform.io/kilateracloud/kilatera"

// fromShortName takes the state of the same resource under its name until version 0.2.0, such as kilatera_file. Its settings are
// the same.
func fromShortName(ctx context.Context, r resource.Resource) []resource.StateMover {
	var meta resource.MetadataResponse
	r.Metadata(ctx, resource.MetadataRequest{}, &meta)
	var current resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &current)
	oldType := "kilatera_" + strings.TrimPrefix(meta.TypeName, "kilatera_linux_")

	return []resource.StateMover{{
		SourceSchema: &current.Schema,
		StateMover: func(_ context.Context, req resource.MoveStateRequest, resp *resource.MoveStateResponse) {
			if req.SourceProviderAddress != ownAddress || req.SourceTypeName != oldType {
				return
			}
			if req.SourceState == nil || req.SourceSchemaVersion != current.Schema.Version {
				resp.Diagnostics.AddError("Could not move "+oldType, "Its state has another form than in version 0.2.0. Apply with version 0.2.0 first, and then move.")
				return
			}
			resp.TargetState.Raw = req.SourceState.Raw
			resp.TargetPrivate = req.SourcePrivate
		},
	}}
}

func (r *directoryResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromShortName(ctx, r)
}

func (r *fileResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromShortName(ctx, r)
}

func (r *passwordResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromShortName(ctx, r)
}

func (r *certificateResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromShortName(ctx, r)
}

func (r *composeResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromShortName(ctx, r)
}

func (r *dockerRootlessResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromShortName(ctx, r)
}

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

const ownAddress = "registry.terraform.io/kilateracloud/kilatera"

// fromOldName takes the state of the same resource under its name until version 0.2.0.
func fromOldName(ctx context.Context, r resource.Resource, oldType string) []resource.StateMover {
	var current resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &current)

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
	return fromOldName(ctx, r, "kilatera_directory")
}

func (r *fileResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromOldName(ctx, r, "kilatera_file")
}

func (r *passwordResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromOldName(ctx, r, "kilatera_password")
}

func (r *certificateResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromOldName(ctx, r, "kilatera_certificate")
}

func (r *composeResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromOldName(ctx, r, "kilatera_compose_stack")
}

func (r *dockerRootlessResource) MoveState(ctx context.Context) []resource.StateMover {
	return fromOldName(ctx, r, "kilatera_docker_rootless")
}

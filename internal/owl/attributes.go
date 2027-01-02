package owl

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/terraform"
)

// No .. and no slash at the end, so one path has one spelling.
var isPath = terraform.Matches(`^(/[A-Za-z0-9_@%+-][A-Za-z0-9_.@%+-]*)+$`, "an absolute path without .., hidden parts or a slash at the end")

func pathAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Required:      true,
		Description:   description,
		Validators:    []validator.String{isPath},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

func ownerAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true, Computed: true,
		Default:     stringdefault.StaticString("0:0"),
		Description: "Owner as uid:gid. Default 0:0, root.",
		Validators:  []validator.String{terraform.Matches(`^[0-9]+:[0-9]+$`, "uid:gid in numbers, such as 70:70")},
	}
}

func modeAttribute(mode string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true, Computed: true,
		Default:     stringdefault.StaticString(mode),
		Description: "Permissions in four octal digits. Default " + mode + ".",
		Validators:  []validator.String{terraform.Matches(`^[0-7]{4}$`, "four octal digits, such as 0644")},
	}
}

func versionAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, Description: description}
}

package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type matchValidator struct {
	re   *regexp.Regexp
	want string
}

func matches(re, want string) validator.String { return matchValidator{regexp.MustCompile(re), want} }

func (v matchValidator) Description(context.Context) string             { return "must be " + v.want }
func (v matchValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v matchValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || v.re.MatchString(req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("%q must be %s.", req.ConfigValue.ValueString(), v.want))
}

// No .. and no slash at the end, so one path has one spelling.
var isPath = matches(`^(/[A-Za-z0-9_@%+-][A-Za-z0-9_.@%+-]*)+$`, "an absolute path without .., hidden parts or a slash at the end")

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
		Validators:  []validator.String{matches(`^[0-9]+:[0-9]+$`, "uid:gid in numbers, such as 70:70")},
	}
}

func modeAttribute(mode string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true, Computed: true,
		Default:     stringdefault.StaticString(mode),
		Description: "Permissions in four octal digits. Default " + mode + ".",
		Validators:  []validator.String{matches(`^[0-7]{4}$`, "four octal digits, such as 0644")},
	}
}

func versionAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, Description: description}
}

// atLeast is a limit for a whole number and for a fraction.
type atLeast float64

func (v atLeast) Description(context.Context) string {
	return fmt.Sprintf("must be at least %v", float64(v))
}
func (v atLeast) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v atLeast) ValidateInt64(ctx context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && float64(req.ConfigValue.ValueInt64()) < float64(v) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "It "+v.Description(ctx)+".")
	}
}
func (v atLeast) ValidateFloat64(ctx context.Context, req validator.Float64Request, resp *validator.Float64Response) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && req.ConfigValue.ValueFloat64() < float64(v) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "It "+v.Description(ctx)+".")
	}
}

// Package terraform has the checks of settings, in the form that the Terraform framework wants.
package terraform

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type matchValidator struct {
	re   *regexp.Regexp
	want string
}

// Matches refuses text that does not fit, and repeats it in the error.
func Matches(re, want string) validator.String { return matchValidator{regexp.MustCompile(re), want} }

func (v matchValidator) Description(context.Context) string             { return "must be " + v.want }
func (v matchValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v matchValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || v.re.MatchString(req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("%q must be %s.", req.ConfigValue.ValueString(), v.want))
}

// NotEmpty does not repeat the value in its error, as Matches does.
type NotEmpty struct{}

func (NotEmpty) Description(context.Context) string               { return "must not be empty" }
func (v NotEmpty) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v NotEmpty) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && req.ConfigValue.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "It "+v.Description(ctx)+".")
	}
}

// AtLeast is a limit for a whole number and for a fraction.
type AtLeast float64

func (v AtLeast) Description(context.Context) string {
	return fmt.Sprintf("must be at least %v", float64(v))
}
func (v AtLeast) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v AtLeast) ValidateInt64(ctx context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && float64(req.ConfigValue.ValueInt64()) < float64(v) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "It "+v.Description(ctx)+".")
	}
}
func (v AtLeast) ValidateFloat64(ctx context.Context, req validator.Float64Request, resp *validator.Float64Response) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && req.ConfigValue.ValueFloat64() < float64(v) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "It "+v.Description(ctx)+".")
	}
}

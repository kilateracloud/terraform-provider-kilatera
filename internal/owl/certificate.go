package owl

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

//go:embed scripts/certificate.sh
var certificateScript string

const certificateDays = 825

const needsOpenssl = `command -v openssl > /dev/null 2>&1 || { echo "The server has no openssl. Install the package openssl on the server, then apply again." >&2; exit 1; }
`

const inCertificateFolder = ssh.InParent + `enter_folder() {
  enter_parent "$1"
  [ ! -L "$name" ] || refuse_link "$1"
  [ -d "$name" ] || { echo "$1 is not a folder." >&2; exit 1; }
  cd "$name"
  [ "$(pwd -P)" = "$1" ] || refuse_link "$1"
}
`

// Only the block of the certificate leaves the server, whatever else the file holds.
const readCertificate = inCertificateFolder + `[ -e "$1" ] || [ -L "$1" ] || exit 44
enter_folder "$1"
for file in server.key server.crt; do [ ! -L "$file" ] || refuse_link "$1/$file"; done
[ -f server.key ] && [ -f server.crt ] || exit 44
exec 3< server.key
exec 4< server.crt
[ "$(readlink /proc/self/fd/3)" = "$1/server.key" ] || refuse_link "$1/server.key"
[ "$(readlink /proc/self/fd/4)" = "$1/server.crt" ] || refuse_link "$1/server.crt"
owner=$(stat -L -c '%u:%g' /proc/self/fd/3)
echo "$owner"
if [ "$(stat -L -c '%u:%g %a' . /proc/self/fd/3 /proc/self/fd/4 | tr '\n' ' ')" = "$owner 700 $owner 400 $owner 444 " ]; then echo ok; else echo repair; fi
if command -v openssl > /dev/null 2>&1; then
  key=$(openssl pkey -pubout -passin pass: < /proc/self/fd/3 2> /dev/null) || exit 0
  [ "$key" = "$(openssl x509 -noout -pubkey < /proc/self/fd/4 2> /dev/null)" ] || exit 0
fi
head -c 65536 < /proc/self/fd/4 | awk '
  !inside && $0 == "-----BEGIN CERTIFICATE-----" { inside = 1; block = $0 "\n"; next }
  inside && $0 == "-----END CERTIFICATE-----" { printf "%s%s\n", block, $0; exit }
  inside && /^[A-Za-z0-9+\/=]+$/ { block = block $0 "\n"; next }
  inside { exit }'`

type certificateResource struct{ client }

type certificateModel struct {
	Path     types.String `tfsdk:"path"`
	Owner    types.String `tfsdk:"owner"`
	Names    types.List   `tfsdk:"names"`
	Rotation types.String `tfsdk:"rotation"`
	Version  types.String `tfsdk:"version"`
}

var isDNSName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

type namesValidator struct{}

func (namesValidator) Description(context.Context) string {
	return "must be one or more DNS names"
}
func (v namesValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (namesValidator) ValidateList(_ context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	elements := req.ConfigValue.Elements()
	if len(elements) == 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", "names needs at least one DNS name.")
	}
	for _, e := range elements {
		name, _ := e.(types.String)
		if name.IsUnknown() {
			continue
		}
		if s := name.ValueString(); len(s) > 253 || !isDNSName.MatchString(s) {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("%q must be a DNS name, such as db or db.example.com.", s))
		}
	}
}

func (r *certificateResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kilatera_owl_certificate"
}

func (r *certificateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	owner := ownerAttribute()
	owner.Description = "Owner of the folder and both files, as uid:gid. Default 0:0, root."
	resp.Schema = schema.Schema{
		Description: fmt.Sprintf("A private key (server.key, mode 0400) and a self-signed certificate (server.crt), made on the server with its openssl and valid for %d days. The key never leaves the server, so it is not in the plan, the state or a log. Keeps a pair that exists with the same names. Nothing renews it by itself. Destroying it removes both files, and the folder when it is empty.", certificateDays),
		Attributes: map[string]schema.Attribute{
			"path":  pathAttribute("Path of the folder. It is made when it does not exist, with mode 0700. Its parent must exist. Only root or the owner may have write access to the parent and the folders above it: a pair that is already there is kept, and this is not checked. A symbolic link is refused."),
			"owner": owner,
			"names": schema.ListAttribute{
				Required: true, ElementType: types.StringType,
				Description: "DNS names in the certificate. Other names make a new key and certificate.",
				Validators:  []validator.List{namesValidator{}},
			},
			"rotation": schema.StringAttribute{Optional: true, Description: "Any text, such as a date. Another text makes a new key and certificate."},
			"version":  versionAttribute("SHA-256 fingerprint of the certificate. Changes with each new certificate. Use it to restart what reads the certificate."),
		},
	}
}

const repairKey = "repair"

func (r *certificateResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.remote == nil {
		return
	}
	if !req.State.Raw.IsNull() {
		repair, diags := req.Private.GetKey(ctx, repairKey)
		resp.Diagnostics.Append(diags...)
		if len(repair) > 0 {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("version"), types.StringUnknown())...)
		} else if resp.Plan.Raw.Equal(req.State.Raw) {
			return
		}
	}
	if _, err := r.remote.Run(ctx, "", needsOpenssl); err != nil {
		resp.Diagnostics.AddError("Could not make a certificate", err.Error())
	}
}

type certificateInfo struct {
	owner, version string
	names          []string
	repair         bool
}

func (r *certificateResource) read(ctx context.Context, before, folder string) (certificateInfo, error) {
	out, err := r.remote.Run(ctx, "", before+readCertificate, folder)
	if err != nil {
		return certificateInfo{}, err
	}
	f := strings.SplitN(out, "\n", 3)
	if len(f) < 2 {
		return certificateInfo{}, fmt.Errorf("unexpected answer about %s", folder)
	}
	info := certificateInfo{owner: f[0], version: "none", names: []string{}, repair: f[1] != "ok"}
	if len(f) < 3 {
		return info, nil
	}
	block, _ := pem.Decode([]byte(f[2]))
	if block == nil || block.Type != "CERTIFICATE" {
		return info, nil
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return info, nil
	}
	sum := sha256.Sum256(block.Bytes)
	info.version, info.names = hex.EncodeToString(sum[:]), append(info.names, cert.DNSNames...)
	return info, nil
}

func (r *certificateResource) apply(ctx context.Context, m *certificateModel, renew bool, diags *diag.Diagnostics) {
	folder := m.Path.ValueString()
	var names []string
	diags.Append(m.Names.ElementsAs(ctx, &names, false)...)
	if diags.HasError() {
		return
	}
	keep := ""
	var info certificateInfo
	var err error
	if !renew {
		info, err = r.read(ctx, needsOpenssl, folder)
		if errors.Is(err, ssh.ErrMissing) {
			err = nil
		} else if err == nil && slices.Equal(info.names, names) {
			keep = info.version
		}
	}
	if err == nil {
		common := names[0][:min(len(names[0]), 64)]
		_, err = r.remote.Run(ctx, "", certificateScript, folder, m.Owner.ValueString(), keep, strconv.Itoa(certificateDays), common, "DNS:"+strings.Join(names, ",DNS:"))
	}
	if err == nil {
		info, err = r.read(ctx, "", folder)
	}
	if err == nil && info.version == "none" {
		err = errors.New("the new certificate cannot be read")
	}
	if err != nil {
		diags.AddError("Could not make the certificate in "+folder, err.Error())
		return
	}
	m.Version = types.StringValue(info.version)
}

func (r *certificateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m certificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, false, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *certificateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old certificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &m, !m.Rotation.Equal(old.Rotation), &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, repairKey, nil)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *certificateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m certificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	info, err := r.read(ctx, "", m.Path.ValueString())
	if errors.Is(err, ssh.ErrMissing) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read the certificate in "+m.Path.ValueString(), err.Error())
		return
	}
	var repair []byte
	if info.repair {
		repair = []byte("true")
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, repairKey, repair)...)
	names, diags := types.ListValueFrom(ctx, types.StringType, info.names)
	resp.Diagnostics.Append(diags...)
	m.Owner, m.Names, m.Version = types.StringValue(info.owner), names, types.StringValue(info.version)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *certificateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m certificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.remote.Run(ctx, "", inCertificateFolder+`[ -e "$1" ] || [ -L "$1" ] || exit 0
enter_folder "$1"
rm -f server.key server.crt
if [ -n "$(ls -A)" ]; then echo kept; else cd ..; rmdir "$name"; fi`, m.Path.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not remove the certificate in "+m.Path.ValueString(), err.Error())
	} else if out != "" {
		resp.Diagnostics.AddWarning("Kept the folder "+m.Path.ValueString(), "It is not empty. Remove it on the server if its contents may go.")
	}
}

func (r *certificateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("path"), req, resp)
}

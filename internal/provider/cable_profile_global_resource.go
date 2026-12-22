package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &CableProfileGlobalResource{}

func NewCableProfileGlobalResource() resource.Resource {
	return &CableProfileGlobalResource{}
}

// CableProfileGlobalResource manages a cable profile that covers many
// switches by scope (POST/PATCH/DELETE
// /fabrics/{fabric}/qos/cable-profiles/global/{name}). Fabric Manager applies
// it to every in-scope switch's NVUE PFC/cable-length config synchronously;
// a fabric whose east-west switches are NVCM-managed refuses every write
// here (must be configured through NVCM instead), and only one global
// profile (or a mix of per-switch profiles, never both) may cover a given
// switch at a time.
type CableProfileGlobalResource struct {
	client *APIClient
}

type CableProfileGlobalResourceModel struct {
	FabricName       types.String   `tfsdk:"fabric_name"`
	Name             types.String   `tfsdk:"name"`
	Description      types.String   `tfsdk:"description"`
	CableLengthM     types.Int64    `tfsdk:"cable_length_m"`
	SwitchPriorities []types.Int64  `tfsdk:"switch_priorities"`
	SuIds            []types.String `tfsdk:"su_ids"`
	Roles            []types.String `tfsdk:"roles"`
	OnFailure        types.String   `tfsdk:"on_failure"`
	Version          types.Int64    `tfsdk:"version"`
	State            types.String   `tfsdk:"state"`
	Drifted          types.Bool     `tfsdk:"drifted"`
	ID               types.String   `tfsdk:"id"`
}

func (r *CableProfileGlobalResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cable_profile_global"
}

func (r *CableProfileGlobalResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a cable-length/PFC profile applied to every switch matching `su_ids`/`roles` in a fabric " +
			"(`POST`/`PATCH`/`DELETE /fabrics/{fabric}/qos/cable-profiles/global/{name}`). Applies synchronously: Fabric Manager pushes the NVUE config " +
			"to every in-scope switch before answering. Refuses on a fabric whose east-west switches are NVCM-managed (must be configured through NVCM instead), " +
			"and a switch can be covered by a global profile or per-switch profiles, never both (`fabricapi_cable_profile_switch`).",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to configure. If unset, uses the provider-level fabric.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Profile name. Must match `^[a-zA-Z][0-9A-Za-z_-]{0,31}$` and not be a reserved NVUE name " +
					"(`default-global`, `auto`, `none`, `null`, `any`, `all`).",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free text, up to 256 characters.",
				Optional:            true,
			},
			"cable_length_m": schema.Int64Attribute{
				MarkdownDescription: "Cable length in meters, 1-100000.",
				Required:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 100000)},
			},
			"switch_priorities": schema.ListAttribute{
				MarkdownDescription: "Priority queues (0-7) this profile covers. Defaults to `[3]` if unset.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.Int64Type,
			},
			"su_ids": schema.ListAttribute{
				MarkdownDescription: "Scalable units this profile covers. Empty/unset means every SU.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
			},
			"roles": schema.ListAttribute{
				MarkdownDescription: "Switch roles this profile covers (`spine`, `leaf`, `super_spine`). Empty/unset means every role.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
			},
			"on_failure": schema.StringAttribute{
				MarkdownDescription: "`continue` (default) or `stop`: whether to keep applying to remaining switches after one fails.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("continue"),
				Validators:          []validator.String{stringvalidator.OneOf("continue", "stop")},
			},
			"version": schema.Int64Attribute{
				MarkdownDescription: "Optimistic-concurrency version. Used internally as `If-Match` on update/delete.",
				Computed:            true,
			},
			"state": schema.StringAttribute{
				MarkdownDescription: "`pending`, `applying`, `applied`, `partially_applied`, `failed`, or `deleting`.",
				Computed:            true,
			},
			"drifted": schema.BoolAttribute{
				MarkdownDescription: "Whether Fabric Manager last observed a difference between this profile and a switch's live config.",
				Computed:            true,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "`<fabric_name>/<name>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *CableProfileGlobalResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*APIClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *APIClient, got: %T", req.ProviderData))
		return
	}
	r.client = client
}

func (r *CableProfileGlobalResource) fabricName(data CableProfileGlobalResourceModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	name := resolveFabricName(r.client.Fabric, data.FabricName)
	if strings.TrimSpace(name) == "" {
		diags.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
	}
	return name, diags
}

func int64List(vals []types.Int64) []int64 {
	out := make([]int64, 0, len(vals))
	for _, v := range vals {
		out = append(out, v.ValueInt64())
	}
	return out
}

func stringListValues(vals []types.String) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, v.ValueString())
	}
	return out
}

func int64TypesList(vals []int64) []types.Int64 {
	out := make([]types.Int64, 0, len(vals))
	for _, v := range vals {
		out = append(out, types.Int64Value(v))
	}
	return out
}

func (m CableProfileGlobalResourceModel) scope() *CableProfileScope {
	suIds := stringListValues(m.SuIds)
	roles := stringListValues(m.Roles)
	if len(suIds) == 0 && len(roles) == 0 {
		return nil
	}
	return &CableProfileScope{SuIds: suIds, Roles: roles}
}

func (r *CableProfileGlobalResource) fromAPI(data *CableProfileGlobalResourceModel, p *GlobalCableProfileResponse, fabricName string) {
	data.FabricName = types.StringValue(fabricName)
	data.Name = types.StringValue(p.Name)
	data.Description = strOrNull(p.Description)
	data.CableLengthM = types.Int64Value(p.CableLengthM)
	data.SwitchPriorities = int64TypesList(p.SwitchPriorities)
	data.SuIds = stringList(p.Scope.SuIds)
	data.Roles = stringList(p.Scope.Roles)
	data.OnFailure = types.StringValue(p.OnFailure)
	data.Version = types.Int64Value(p.Version)
	data.State = types.StringValue(p.Status.State)
	data.Drifted = types.BoolValue(p.Status.Drifted)
	data.ID = types.StringValue(fabricName + "/" + p.Name)
}

func (r *CableProfileGlobalResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data CableProfileGlobalResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	spec := GlobalCableProfileCreate{
		Name:             data.Name.ValueString(),
		Description:      data.Description.ValueString(),
		CableLengthM:     data.CableLengthM.ValueInt64(),
		SwitchPriorities: int64List(data.SwitchPriorities),
		Scope:            data.scope(),
		OnFailure:        data.OnFailure.ValueString(),
	}
	profile, err := r.client.CreateGlobalCableProfile(ctx, fabricName, spec)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create global cable profile", err.Error())
		return
	}
	r.fromAPI(&data, profile, fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CableProfileGlobalResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data CableProfileGlobalResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	profile, err := r.client.GetGlobalCableProfile(ctx, fabricName, data.Name.ValueString())
	if err != nil {
		if isFMNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read global cable profile", err.Error())
		return
	}
	r.fromAPI(&data, profile, fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CableProfileGlobalResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data CableProfileGlobalResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var state CableProfileGlobalResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	patch := GlobalCableProfilePatch{
		Description:      data.Description.ValueString(),
		CableLengthM:     data.CableLengthM.ValueInt64(),
		SwitchPriorities: int64List(data.SwitchPriorities),
		Scope:            data.scope(),
		OnFailure:        data.OnFailure.ValueString(),
	}
	profile, err := r.client.UpdateGlobalCableProfile(ctx, fabricName, data.Name.ValueString(), state.Version.ValueInt64(), patch)
	if err != nil {
		resp.Diagnostics.AddError("Unable to update global cable profile", versionMismatchHint(err))
		return
	}
	r.fromAPI(&data, profile, fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CableProfileGlobalResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data CableProfileGlobalResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteGlobalCableProfile(ctx, fabricName, data.Name.ValueString(), data.Version.ValueInt64())
	if err != nil && !isFMNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete global cable profile", versionMismatchHint(err))
	}
}

// versionMismatchHint adds a pointer at Terraform's own fix when Fabric
// Manager rejects an update/delete over a stale If-Match version (the
// profile changed server-side since this resource's state was last read).
func versionMismatchHint(err error) string {
	var apiErr *FMAPIError
	if errors.As(err, &apiErr) && apiErr.Code == "VERSION_MISMATCH" {
		return err.Error() + " Run `terraform refresh` (or apply again) to pick up the profile's current version before retrying."
	}
	return err.Error()
}

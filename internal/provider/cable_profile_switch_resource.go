package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &CableProfileSwitchResource{}

func NewCableProfileSwitchResource() resource.Resource {
	return &CableProfileSwitchResource{}
}

// CableProfileSwitchResource manages a cable profile scoped to specific
// ports on one switch (POST/PATCH/DELETE
// /fabrics/{fabric}/qos/cable-profiles/switches/{hostname}/{name}). A port
// can only belong to one profile on a switch, and a switch already covered
// by a global profile (fabricapi_cable_profile_global) cannot also get a
// per-switch profile.
type CableProfileSwitchResource struct {
	client *APIClient
}

type CableProfileSwitchResourceModel struct {
	FabricName       types.String   `tfsdk:"fabric_name"`
	Hostname         types.String   `tfsdk:"hostname"`
	Name             types.String   `tfsdk:"name"`
	Description      types.String   `tfsdk:"description"`
	CableLengthM     types.Int64    `tfsdk:"cable_length_m"`
	SwitchPriorities []types.Int64  `tfsdk:"switch_priorities"`
	Interfaces       []types.String `tfsdk:"interfaces"`
	SuID             types.String   `tfsdk:"su_id"`
	Role             types.String   `tfsdk:"role"`
	Version          types.Int64    `tfsdk:"version"`
	State            types.String   `tfsdk:"state"`
	Drifted          types.Bool     `tfsdk:"drifted"`
	ID               types.String   `tfsdk:"id"`
}

func (r *CableProfileSwitchResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cable_profile_switch"
}

func (r *CableProfileSwitchResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a cable-length/PFC profile applied to specific ports on one switch " +
			"(`POST`/`PATCH`/`DELETE /fabrics/{fabric}/qos/cable-profiles/switches/{hostname}/{name}`). Applies synchronously. " +
			"A port can only belong to one profile on a switch, and a switch already covered by `fabricapi_cable_profile_global` cannot also get one of these.",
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
			"hostname": schema.StringAttribute{
				MarkdownDescription: "Switch to configure.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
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
			"interfaces": schema.ListAttribute{
				MarkdownDescription: "Port names/ranges on this switch, e.g. `[\"swp1\", \"swp2-4\"]`. Must be known fabric ports of this switch.",
				Required:            true,
				ElementType:         types.StringType,
				Validators:          []validator.List{listvalidator.SizeAtLeast(1)},
			},
			"su_id": schema.StringAttribute{
				MarkdownDescription: "Scalable unit this switch belongs to.",
				Computed:            true,
			},
			"role": schema.StringAttribute{
				MarkdownDescription: "This switch's role.",
				Computed:            true,
			},
			"version": schema.Int64Attribute{
				MarkdownDescription: "Optimistic-concurrency version. Used internally as `If-Match` on update/delete.",
				Computed:            true,
			},
			"state": schema.StringAttribute{
				MarkdownDescription: "`pending`, `applying`, `applied`, `failed`, or `deleting`.",
				Computed:            true,
			},
			"drifted": schema.BoolAttribute{
				MarkdownDescription: "Whether Fabric Manager last observed a difference between this profile and the switch's live config.",
				Computed:            true,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "`<fabric_name>/<hostname>/<name>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *CableProfileSwitchResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *CableProfileSwitchResource) fabricName(data CableProfileSwitchResourceModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	name := resolveFabricName(r.client.Fabric, data.FabricName)
	if strings.TrimSpace(name) == "" {
		diags.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
	}
	return name, diags
}

func (r *CableProfileSwitchResource) fromAPI(data *CableProfileSwitchResourceModel, p *SwitchCableProfileResponse, fabricName string) {
	data.FabricName = types.StringValue(fabricName)
	data.Hostname = types.StringValue(p.Hostname)
	data.Name = types.StringValue(p.Name)
	data.Description = strOrNull(p.Description)
	data.CableLengthM = types.Int64Value(p.CableLengthM)
	data.SwitchPriorities = int64TypesList(p.SwitchPriorities)
	data.Interfaces = stringList(p.Interfaces)
	data.SuID = types.StringValue(p.SuID)
	data.Role = types.StringValue(p.Role)
	data.Version = types.Int64Value(p.Version)
	data.State = types.StringValue(p.Status.State)
	data.Drifted = types.BoolValue(p.Status.Drifted)
	data.ID = types.StringValue(fabricName + "/" + p.Hostname + "/" + p.Name)
}

func (r *CableProfileSwitchResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data CableProfileSwitchResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	spec := SwitchCableProfileCreate{
		Name:             data.Name.ValueString(),
		Description:      data.Description.ValueString(),
		CableLengthM:     data.CableLengthM.ValueInt64(),
		SwitchPriorities: int64List(data.SwitchPriorities),
		Interfaces:       stringListValues(data.Interfaces),
	}
	profile, err := r.client.CreateSwitchCableProfile(ctx, fabricName, data.Hostname.ValueString(), spec)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create switch cable profile", err.Error())
		return
	}
	r.fromAPI(&data, profile, fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CableProfileSwitchResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data CableProfileSwitchResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	profile, err := r.client.GetSwitchCableProfile(ctx, fabricName, data.Hostname.ValueString(), data.Name.ValueString())
	if err != nil {
		if isFMNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read switch cable profile", err.Error())
		return
	}
	r.fromAPI(&data, profile, fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CableProfileSwitchResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data CableProfileSwitchResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var state CableProfileSwitchResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	patch := SwitchCableProfilePatch{
		Description:      data.Description.ValueString(),
		CableLengthM:     data.CableLengthM.ValueInt64(),
		SwitchPriorities: int64List(data.SwitchPriorities),
		Interfaces:       stringListValues(data.Interfaces),
	}
	profile, err := r.client.UpdateSwitchCableProfile(ctx, fabricName, data.Hostname.ValueString(), data.Name.ValueString(), state.Version.ValueInt64(), patch)
	if err != nil {
		resp.Diagnostics.AddError("Unable to update switch cable profile", versionMismatchHint(err))
		return
	}
	r.fromAPI(&data, profile, fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CableProfileSwitchResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data CableProfileSwitchResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteSwitchCableProfile(ctx, fabricName, data.Hostname.ValueString(), data.Name.ValueString(), data.Version.ValueInt64())
	if err != nil && !isFMNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete switch cable profile", versionMismatchHint(err))
	}
}

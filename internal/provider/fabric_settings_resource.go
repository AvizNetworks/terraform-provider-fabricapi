package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &FabricSettingsResource{}

func NewFabricSettingsResource() resource.Resource {
	return &FabricSettingsResource{}
}

// FabricSettingsResource partially edits a handful of low-risk fabric-level
// settings without a full fabric replace (PATCH /fabrics/{fabric}/editFabricData).
// That endpoint accepts ~30 fields total; this resource only exposes the
// ones with no gating business rules attached (license checks, Day-0-started
// guards, mode-change validation) - description, cnpq, and the fabric's SU
// count bounds. Every other editFabricData field is left to `fabricapi_fabric`
// (set at create time) until a future resource models those rules explicitly.
type FabricSettingsResource struct {
	client *APIClient
}

type FabricSettingsResourceModel struct {
	FabricName  types.String `tfsdk:"fabric_name"`
	Description types.String `tfsdk:"description"`
	Cnpq        types.String `tfsdk:"cnpq"`
	NumOfSus    types.Int64  `tfsdk:"num_of_sus"`
	MaxNumOfSus types.Int64  `tfsdk:"max_num_of_sus"`
	ID          types.String `tfsdk:"id"`
}

func (r *FabricSettingsResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fabric_settings"
}

func (r *FabricSettingsResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Edits a handful of fabric-level settings in place, without the full-replace semantics of `fabricapi_fabric` " +
			"(`PATCH /fabrics/{fabric}/editFabricData`). An attribute left unset here is never touched server-side - set only the fields you want " +
			"this resource to manage. This is a separate concern from `fabricapi_fabric_inventory` (device list) and `fabricapi_fabric_deploy` (Day-0 config push); " +
			"neither is affected by this resource.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to edit. If unset, uses the provider-level fabric.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Fabric description.",
				Optional:            true,
			},
			"cnpq": schema.StringAttribute{
				MarkdownDescription: "ECN CNP (congestion notification) queue name, e.g. `ucq6` (the default Fabric Manager sets on a new fabric).",
				Optional:            true,
			},
			"num_of_sus": schema.Int64Attribute{
				MarkdownDescription: "Current number of scalable units.",
				Optional:            true,
			},
			"max_num_of_sus": schema.Int64Attribute{
				MarkdownDescription: "Maximum number of scalable units this fabric can grow to.",
				Optional:            true,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The fabric name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *FabricSettingsResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *FabricSettingsResource) fabricName(data FabricSettingsResourceModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	name := resolveFabricName(r.client.Fabric, data.FabricName)
	if strings.TrimSpace(name) == "" {
		diags.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
	}
	return name, diags
}

func (m FabricSettingsResourceModel) update() FabricSettingsUpdate {
	var u FabricSettingsUpdate
	if !m.Description.IsNull() && !m.Description.IsUnknown() {
		v := m.Description.ValueString()
		u.Description = &v
	}
	if !m.Cnpq.IsNull() && !m.Cnpq.IsUnknown() {
		v := m.Cnpq.ValueString()
		u.Cnpq = &v
	}
	if !m.NumOfSus.IsNull() && !m.NumOfSus.IsUnknown() {
		v := m.NumOfSus.ValueInt64()
		u.NumOfSus = &v
	}
	if !m.MaxNumOfSus.IsNull() && !m.MaxNumOfSus.IsUnknown() {
		v := m.MaxNumOfSus.ValueInt64()
		u.MaxNumOfSus = &v
	}
	return u
}

func (r *FabricSettingsResource) apply(ctx context.Context, data *FabricSettingsResourceModel, diags *diag.Diagnostics, action string) {
	fabricName, d := r.fabricName(*data)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	if err := r.client.EditFabricData(ctx, fabricName, data.update()); err != nil {
		diags.AddError("Unable to "+action+" fabric settings", err.Error())
		return
	}
	data.FabricName = types.StringValue(fabricName)
	data.ID = types.StringValue(fabricName)
}

func (r *FabricSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data FabricSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, &resp.Diagnostics, "set")
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Read is a no-op beyond re-asserting the id/fabric_name: editFabricData's
// fields have no dedicated GET (the fabric's full record comes back only via
// getAllFabrics/getFabricByName, which this resource deliberately doesn't
// use to avoid re-introducing full-fabric coupling) - so this resource only
// tracks the fields it itself last set, not independent drift detection.
func (r *FabricSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data FabricSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *FabricSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data FabricSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, &resp.Diagnostics, "update")
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *FabricSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	// Nothing sensible to revert to (editFabricData has no "unset" value for
	// most of these fields) - destroying this resource just stops managing
	// them going forward.
	resp.State.RemoveResource(ctx)
}

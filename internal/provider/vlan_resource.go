package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &VlanResource{}
	_ resource.ResourceWithImportState = &VlanResource{}
)

func NewVlanResource() resource.Resource {
	return &VlanResource{}
}

// VlanResource creates a VLAN on one switch (POST /netops/{ip}, action "vlan"). It
// works on Cumulus Linux, Arista EOS and SONiC switches known to Fabric Manager.
// Both attributes force a new resource: a VLAN cannot be renumbered or moved.
type VlanResource struct {
	client *APIClient
}

type VlanResourceModel struct {
	DeviceIP types.String `tfsdk:"device_ip"`
	VlanID   types.Int64  `tfsdk:"vlan_id"`
	ID       types.String `tfsdk:"id"`
}

func (r *VlanResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vlan"
}

func (r *VlanResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Creates a VLAN on one switch through Fabric Manager's NetOps API (`POST /netops/{ip}`, action `vlan`), on Cumulus Linux, Arista EOS or SONiC. " +
			"Creating a VLAN that already exists changes nothing. Destroying the resource deletes the VLAN, which Fabric Manager refuses while ports or an SVI still use it; " +
			"put member ports in a `fabricapi_vlan_member` resource that references this one, so Terraform removes them first.",
		Attributes: map[string]schema.Attribute{
			"device_ip": schema.StringAttribute{
				MarkdownDescription: "Management IP of the switch, as Fabric Manager knows it. Changing it replaces the resource.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"vlan_id": schema.Int64Attribute{
				MarkdownDescription: "VLAN ID, 1 to 4094. Changing it replaces the resource.",
				Required:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 4094)},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "`<device_ip>/<vlan_id>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *VlanResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func vlanResourceID(deviceIP string, vlanID int64) string {
	return deviceIP + "/" + strconv.FormatInt(vlanID, 10)
}

func (r *VlanResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data VlanResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.CreateVlan(ctx, data.DeviceIP.ValueString(), data.VlanID.ValueInt64()); err != nil {
		resp.Diagnostics.AddError("Unable to create VLAN", err.Error())
		return
	}
	data.ID = types.StringValue(vlanResourceID(data.DeviceIP.ValueString(), data.VlanID.ValueInt64()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Read drops the resource from state when the switch no longer has the VLAN, so the
// next plan creates it again.
func (r *VlanResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data VlanResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	view, err := r.client.GetDeviceVlans(ctx, data.DeviceIP.ValueString())
	if err != nil {
		if isFMNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read VLANs", err.Error())
		return
	}
	if !view.HasVlan(data.VlanID.ValueInt64()) {
		resp.State.RemoveResource(ctx)
		return
	}
	data.ID = types.StringValue(vlanResourceID(data.DeviceIP.ValueString(), data.VlanID.ValueInt64()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Update is never reached: both attributes force replacement.
func (r *VlanResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data VlanResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *VlanResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data VlanResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Deleting a VLAN the switch no longer has changes nothing, so a repeat is safe.
	if err := r.client.DeleteVlan(ctx, data.DeviceIP.ValueString(), data.VlanID.ValueInt64()); err != nil && !isFMNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete VLAN", err.Error())
		return
	}
	resp.State.RemoveResource(ctx)
}

// ImportState takes `<device_ip>/<vlan_id>`.
func (r *VlanResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ip, rest, ok := strings.Cut(req.ID, "/")
	vlan, err := strconv.ParseInt(rest, 10, 64)
	if !ok || ip == "" || err != nil || vlan < 1 || vlan > 4094 {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <device_ip>/<vlan_id>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("device_ip"), ip)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vlan_id"), vlan)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

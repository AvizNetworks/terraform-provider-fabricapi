package provider

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &VlanMemberResource{}
	_ resource.ResourceWithImportState = &VlanMemberResource{}
)

func NewVlanMemberResource() resource.Resource {
	return &VlanMemberResource{}
}

// VlanMemberResource manages the member ports of one VLAN on one switch, in one
// tagging mode (POST /netops/{ip}, action "vlanmember").
//
// By default it only manages the ports it lists: ports that join the VLAN some other
// way are left alone. With exclusive = true the list is the VLAN's complete member
// list in that mode, and Terraform removes any other port it finds.
type VlanMemberResource struct {
	client *APIClient
}

type VlanMemberResourceModel struct {
	DeviceIP    types.String `tfsdk:"device_ip"`
	VlanID      types.Int64  `tfsdk:"vlan_id"`
	TaggingMode types.String `tfsdk:"tagging_mode"`
	Ports       types.Set    `tfsdk:"ports"`
	Exclusive   types.Bool   `tfsdk:"exclusive"`
	ID          types.String `tfsdk:"id"`
}

func (r *VlanMemberResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vlan_member"
}

func (r *VlanMemberResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the member ports of a VLAN on one switch through Fabric Manager's NetOps API (`POST /netops/{ip}`, action `vlanmember`), on Cumulus Linux, Arista EOS or SONiC. " +
			"Adding a port that is already a member, or removing one that is not, changes nothing. Changing `ports` adds and removes only the difference. " +
			"The VLAN must already exist (create it with `fabricapi_vlan`). Destroying the resource removes its ports from the VLAN.\n\n" +
			"A port is either access (untagged) or trunk (tagged) for a VLAN; use one resource per tagging mode. " +
			"Fabric Manager refuses a request it cannot apply as asked: a port the switch does not have, a routed port, or (on EOS) a port that would be both access and trunk.",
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
			"tagging_mode": schema.StringAttribute{
				MarkdownDescription: "`trunk` (tagged) or `access` (untagged). Changing it replaces the resource.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(netOpsTaggingTrunk, netOpsTaggingAccess)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"ports": schema.SetAttribute{
				MarkdownDescription: "Ports in the VLAN, named as the switch names them (`Ethernet1`, `PortChannel10` on SONiC, `Ethernet1`, `Port-Channel10` on EOS, `swp1`, `bond1` on Cumulus). A bare number is the front panel port of that number. May be empty only with `exclusive = true`, which empties the VLAN.",
				Required:            true,
				ElementType:         types.StringType,
				Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
			},
			"exclusive": schema.BoolAttribute{
				MarkdownDescription: "When true, `ports` is the complete member list: ports in the VLAN that are not listed are removed, and show up as drift. Defaults to false.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "`<device_ip>/<vlan_id>/<tagging_mode>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *VlanMemberResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func vlanMemberID(m VlanMemberResourceModel) string {
	return m.DeviceIP.ValueString() + "/" + strconv.FormatInt(m.VlanID.ValueInt64(), 10) + "/" + m.TaggingMode.ValueString()
}

func portsOf(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	var ports []string
	diags.Append(set.ElementsAs(ctx, &ports, false)...)
	sort.Strings(ports)
	return ports
}

// difference returns the ports of a that match no port of b.
func difference(a, b []string) []string {
	var out []string
	for _, x := range a {
		found := false
		for _, y := range b {
			if portMatches(x, y) || portMatches(y, x) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, x)
		}
	}
	return out
}

// apply brings the VLAN's members in line with the plan. prior is the ports the
// resource held before, nil on create.
func (r *VlanMemberResource) apply(ctx context.Context, data VlanMemberResourceModel, prior []string, diags *diag.Diagnostics, action string) {
	ip, vlan, mode := data.DeviceIP.ValueString(), data.VlanID.ValueInt64(), data.TaggingMode.ValueString()
	ports := portsOf(ctx, data.Ports, diags)
	if diags.HasError() {
		return
	}
	if data.Exclusive.ValueBool() {
		if err := r.client.VlanMembers(ctx, ip, vlan, mode, "set", ports); err != nil {
			diags.AddError("Unable to "+action+" VLAN members", err.Error())
		}
		return
	}
	if removed := difference(prior, ports); len(removed) > 0 {
		if err := r.client.VlanMembers(ctx, ip, vlan, mode, "remove", removed); err != nil {
			diags.AddError("Unable to remove ports from the VLAN", err.Error())
			return
		}
	}
	if len(ports) > 0 {
		if err := r.client.VlanMembers(ctx, ip, vlan, mode, "add", ports); err != nil {
			diags.AddError("Unable to "+action+" VLAN members", err.Error())
		}
	}
}

func (r *VlanMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data VlanMemberResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(data.Ports.Elements()) == 0 && !data.Exclusive.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("ports"), "No ports", "ports may be empty only with exclusive = true.")
		return
	}
	r.apply(ctx, data, nil, &resp.Diagnostics, "add")
	if resp.Diagnostics.HasError() {
		return
	}
	data.ID = types.StringValue(vlanMemberID(data))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Read compares the switch with the state. Without exclusive it looks only at the
// ports the state holds, so a port that left the VLAN shows as drift while extra
// members are ignored; with exclusive every member counts.
func (r *VlanMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data VlanMemberResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ip, vlan, mode := data.DeviceIP.ValueString(), data.VlanID.ValueInt64(), data.TaggingMode.ValueString()
	view, err := r.client.GetDeviceVlans(ctx, ip)
	if err != nil {
		if isFMNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read VLAN members", err.Error())
		return
	}
	if !view.HasVlan(vlan) {
		resp.State.RemoveResource(ctx)
		return
	}
	onDevice := view.MembersOf(vlan, mode)

	var held []string
	if !data.Ports.IsNull() {
		held = portsOf(ctx, data.Ports, &resp.Diagnostics)
	}
	// A freshly imported resource has no ports yet: take every member.
	exclusive := data.Exclusive.ValueBool() || data.Ports.IsNull()

	var current []string
	for _, h := range held {
		for _, d := range onDevice {
			if portMatches(h, d) {
				current = append(current, h) // keep the user's spelling
				break
			}
		}
	}
	if exclusive {
		for _, extra := range difference(onDevice, held) {
			current = append(current, extra)
		}
	}
	set, diags := types.SetValueFrom(ctx, types.StringType, current)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.Ports = set
	if data.Exclusive.IsNull() {
		data.Exclusive = types.BoolValue(false)
	}
	data.ID = types.StringValue(vlanMemberID(data))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *VlanMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state VlanMemberResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(plan.Ports.Elements()) == 0 && !plan.Exclusive.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("ports"), "No ports", "ports may be empty only with exclusive = true.")
		return
	}
	prior := portsOf(ctx, state.Ports, &resp.Diagnostics)
	r.apply(ctx, plan, prior, &resp.Diagnostics, "update")
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = types.StringValue(vlanMemberID(plan))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VlanMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data VlanMemberResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ports := portsOf(ctx, data.Ports, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(ports) > 0 {
		// Removing a port that is not a member changes nothing, so a repeat is safe.
		err := r.client.VlanMembers(ctx, data.DeviceIP.ValueString(), data.VlanID.ValueInt64(), data.TaggingMode.ValueString(), "remove", ports)
		if err != nil && !isFMNotFound(err) {
			resp.Diagnostics.AddError("Unable to remove ports from the VLAN", err.Error())
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// ImportState takes `<device_ip>/<vlan_id>/<tagging_mode>`; the ports are read from
// the switch.
func (r *VlanMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	var vlan int64
	var err error
	if len(parts) == 3 {
		vlan, err = strconv.ParseInt(parts[1], 10, 64)
	}
	if len(parts) != 3 || parts[0] == "" || err != nil || vlan < 1 || vlan > 4094 ||
		(parts[2] != netOpsTaggingTrunk && parts[2] != netOpsTaggingAccess) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected <device_ip>/<vlan_id>/<trunk|access>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("device_ip"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vlan_id"), vlan)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("tagging_mode"), parts[2])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("exclusive"), false)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

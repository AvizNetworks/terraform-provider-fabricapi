package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &VlansDataSource{}

func NewVlansDataSource() datasource.DataSource {
	return &VlansDataSource{}
}

// VlansDataSource reads the VLANs and per-port VLAN membership of one switch
// (GET /netops/{ip}/vlans), from the switch itself.
type VlansDataSource struct{ fmDataSource }

type VlansDataSourceModel struct {
	DeviceIP types.String `tfsdk:"device_ip"`
	NOS      types.String `tfsdk:"nos"`
	Vlans    types.List   `tfsdk:"vlans"`
	Ports    types.List   `tfsdk:"ports"`
	ID       types.String `tfsdk:"id"`
}

var vlanPortAttrTypes = map[string]attr.Type{
	"name":            types.StringType,
	"mode":            types.StringType,
	"access_vlan":     types.Int64Type,
	"trunk_vlans":     types.ListType{ElemType: types.Int64Type},
	"trunk_all_vlans": types.BoolType,
	"admin_state":     types.StringType,
}

func (d *VlansDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vlans"
}

func (d *VlansDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the VLANs and per-port VLAN membership of one switch (`GET /netops/{ip}/vlans`), from the switch itself, on Cumulus Linux, Arista EOS or SONiC.",
		Attributes: map[string]schema.Attribute{
			"device_ip": schema.StringAttribute{MarkdownDescription: "Management IP of the switch, as Fabric Manager knows it.", Required: true},
			"nos":       computedString("The switch's NOS: `cumulus`, `eos` or `sonic`."),
			"vlans":     schema.ListAttribute{MarkdownDescription: "VLAN IDs configured on the switch.", Computed: true, ElementType: types.Int64Type},
			"ports": schema.ListNestedAttribute{
				MarkdownDescription: "Ports with their VLAN membership.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":            computedString("The port, as the switch names it."),
						"mode":            computedString("`access`, `trunk`, `routed` or `none`."),
						"access_vlan":     computedInt("The untagged VLAN, or null."),
						"trunk_vlans":     schema.ListAttribute{MarkdownDescription: "The tagged VLANs.", Computed: true, ElementType: types.Int64Type},
						"trunk_all_vlans": schema.BoolAttribute{MarkdownDescription: "A trunk with no VLAN list, which carries every VLAN.", Computed: true},
						"admin_state":     computedString("`up`, `down` or `unknown`."),
					},
				},
			},
			"id": computedString("The switch IP."),
		},
	}
}

func (d *VlansDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data VlansDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	view, err := d.client.GetDeviceVlans(ctx, data.DeviceIP.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read VLANs", err.Error())
		return
	}
	vlans := view.Vlans
	if vlans == nil {
		vlans = []int64{}
	}
	vlanList, diags := types.ListValueFrom(ctx, types.Int64Type, vlans)
	resp.Diagnostics.Append(diags...)

	var ports []attr.Value
	for _, p := range view.Ports {
		trunk := p.TrunkVlans
		if trunk == nil {
			trunk = []int64{}
		}
		trunkList, d1 := types.ListValueFrom(ctx, types.Int64Type, trunk)
		resp.Diagnostics.Append(d1...)
		access := types.Int64Null()
		if p.AccessVlan != nil {
			access = types.Int64Value(*p.AccessVlan)
		}
		obj, d2 := types.ObjectValue(vlanPortAttrTypes, map[string]attr.Value{
			"name":            types.StringValue(p.Name),
			"mode":            types.StringValue(p.Mode),
			"access_vlan":     access,
			"trunk_vlans":     trunkList,
			"trunk_all_vlans": types.BoolValue(p.TrunkAllVlans),
			"admin_state":     types.StringValue(p.AdminState),
		})
		resp.Diagnostics.Append(d2...)
		ports = append(ports, obj)
	}
	portList, d3 := types.ListValue(types.ObjectType{AttrTypes: vlanPortAttrTypes}, ports)
	resp.Diagnostics.Append(d3...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.NOS = types.StringValue(view.NOS)
	data.Vlans = vlanList
	data.Ports = portList
	data.ID = types.StringValue(data.DeviceIP.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

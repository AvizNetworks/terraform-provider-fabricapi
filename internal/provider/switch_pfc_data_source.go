package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &SwitchPfcDataSource{}

func NewSwitchPfcDataSource() datasource.DataSource {
	return &SwitchPfcDataSource{}
}

type SwitchPfcDataSource struct{ fmDataSource }

type switchPfcProfileDS struct {
	Name             types.String  `tfsdk:"name"`
	CableLengthM     types.Int64   `tfsdk:"cable_length_m"`
	SwitchPriorities []types.Int64 `tfsdk:"switch_priorities"`
	Interfaces       types.String  `tfsdk:"interfaces"`
	Ports            types.Int64   `tfsdk:"ports"`
	ManagedByOnes    types.Bool    `tfsdk:"managed_by_ones"`
}

type SwitchPfcDataSourceModel struct {
	FabricName   types.String          `tfsdk:"fabric_name"`
	Hostname     types.String          `tfsdk:"hostname"`
	RoceLossless types.Bool            `tfsdk:"roce_lossless"`
	Profiles     []switchPfcProfileDS  `tfsdk:"profiles"`
	ID           types.String          `tfsdk:"id"`
}

func (d *SwitchPfcDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_switch_pfc"
}

func (d *SwitchPfcDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	profileAttrs := map[string]schema.Attribute{
		"name":           computedString("Profile name as configured on the switch (may be `default-global` or any brownfield name, not just ones this provider created)."),
		"cable_length_m": computedInt("Cable length in meters."),
		"switch_priorities": schema.ListAttribute{
			MarkdownDescription: "Priority queues this profile covers.",
			Computed:            true,
			ElementType:         types.Int64Type,
		},
		"interfaces":      computedString("Covered interfaces, as a compact range expression (e.g. `swp1-4`), not a list."),
		"ports":           computedInt("Number of ports this profile covers."),
		"managed_by_ones": schema.BoolAttribute{MarkdownDescription: "Whether this provider's cable-profile API created this profile.", Computed: true},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a switch's live PFC/cable-profile state directly from the device (`GET /fabrics/{fabric}/switches/{hostname}/qos/pfc`) - " +
			"brownfield visibility into what's configured right now, regardless of who configured it, not just this provider's own `fabricapi_cable_profile_global`/" +
			"`fabricapi_cable_profile_switch` records. Errors if the switch doesn't answer. Read-only; refreshed on every plan/apply.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"hostname":    requiredDSString("Switch to read."),
			"roce_lossless": schema.BoolAttribute{
				MarkdownDescription: "Whether RoCE lossless mode is enabled on this switch.",
				Computed:            true,
			},
			"profiles": schema.ListNestedAttribute{
				MarkdownDescription: "Cable profiles currently live on this switch.",
				Computed:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: profileAttrs},
			},
			"id": computedString("`<fabric_name>/<hostname>`."),
		},
	}
}

func (d *SwitchPfcDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data SwitchPfcDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	hostname := data.Hostname.ValueString()
	view, err := d.client.GetSwitchPfc(ctx, fabric, hostname)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read switch PFC state", err.Error())
		return
	}

	data.RoceLossless = types.BoolValue(view.RoceLossless)
	data.Profiles = make([]switchPfcProfileDS, 0, len(view.Profiles))
	for _, p := range view.Profiles {
		data.Profiles = append(data.Profiles, switchPfcProfileDS{
			Name:             types.StringValue(p.Name),
			CableLengthM:     types.Int64Value(p.CableLengthM),
			SwitchPriorities: int64TypesList(p.SwitchPriorities),
			Interfaces:       types.StringValue(p.Interfaces),
			Ports:            types.Int64Value(p.Ports),
			ManagedByOnes:    types.BoolValue(p.ManagedByOnes),
		})
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric + "/" + hostname)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

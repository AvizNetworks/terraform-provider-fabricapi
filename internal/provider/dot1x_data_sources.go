package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ------------------------------------------------------------------ drift ---

func NewDot1xDriftDataSource() datasource.DataSource {
	return &Dot1xDriftDataSource{}
}

type Dot1xDriftDataSource struct{ fmDataSource }

type dot1xLeafDriftModel struct {
	Hostname    types.String   `tfsdk:"hostname"`
	State       types.String   `tfsdk:"state"`
	Differences []types.String `tfsdk:"differences"`
	Message     types.String   `tfsdk:"message"`
}

type Dot1xDriftDataSourceModel struct {
	FabricName       types.String          `tfsdk:"fabric_name"`
	Leaves           []dot1xLeafDriftModel `tfsdk:"leaves"`
	InSync           types.Bool            `tfsdk:"in_sync"`
	DriftedCount     types.Int64           `tfsdk:"drifted_count"`
	UnreachableCount types.Int64           `tfsdk:"unreachable_count"`
	ID               types.String          `tfsdk:"id"`
}

func (d *Dot1xDriftDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dot1x_drift"
}

func (d *Dot1xDriftDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads every east-west leaf and compares its 802.1X settings with the fabric's configuration " +
			"(GET `/fabrics/{fabric}/dot1x/config/drift`). Repair drift with `fabricapi_dot1x_sync`.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"leaves": schema.ListNestedAttribute{
				MarkdownDescription: "One entry per east-west leaf.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"hostname":    computedString("Leaf hostname."),
						"state":       computedString("`in_sync`, `drifted` or `unreachable`."),
						"differences": computedStrings("What differs, for a drifted leaf."),
						"message":     computedString("Why the leaf could not be read, for an unreachable leaf."),
					},
				},
			},
			"in_sync":           schema.BoolAttribute{MarkdownDescription: "Every leaf is `in_sync`.", Computed: true},
			"drifted_count":     computedInt("Leaves that are `drifted`."),
			"unreachable_count": computedInt("Leaves that are `unreachable`."),
			"id":                computedString("The fabric name."),
		},
	}
}

func (d *Dot1xDriftDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data Dot1xDriftDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	leaves, err := d.client.GetDot1xDrift(ctx, fabric)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read 802.1X drift", err.Error())
		return
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	data.Leaves = make([]dot1xLeafDriftModel, 0, len(leaves))
	var drifted, unreachable int64
	for _, l := range leaves {
		diffs := make([]types.String, 0, len(l.Differences))
		for _, s := range l.Differences {
			diffs = append(diffs, types.StringValue(s))
		}
		data.Leaves = append(data.Leaves, dot1xLeafDriftModel{
			Hostname:    types.StringValue(l.Hostname),
			State:       types.StringValue(l.State),
			Differences: diffs,
			Message:     strOrNull(l.Message),
		})
		switch l.State {
		case "drifted":
			drifted++
		case "unreachable":
			unreachable++
		}
	}
	data.DriftedCount = types.Int64Value(drifted)
	data.UnreachableCount = types.Int64Value(unreachable)
	data.InSync = types.BoolValue(drifted == 0 && unreachable == 0)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// --------------------------------------------------------------- sessions ---

func NewDot1xSessionsDataSource() datasource.DataSource {
	return &Dot1xSessionsDataSource{}
}

type Dot1xSessionsDataSource struct{ fmDataSource }

type dot1xSessionModel struct {
	Hostname    types.String `tfsdk:"hostname"`
	Interface   types.String `tfsdk:"interface"`
	ServerName  types.String `tfsdk:"server_name"`
	TenantName  types.String `tfsdk:"tenant_name"`
	ExpectedVrf types.String `tfsdk:"expected_vrf"`
	State       types.String `tfsdk:"state"`
	ActualVrf   types.String `tfsdk:"actual_vrf"`
	Username    types.String `tfsdk:"username"`
	MacAddress  types.String `tfsdk:"mac_address"`
	AuthType    types.String `tfsdk:"auth_type"`
	SessionID   types.String `tfsdk:"session_id"`
}

type Dot1xSessionsDataSourceModel struct {
	FabricName         types.String        `tfsdk:"fabric_name"`
	TenantName         types.String        `tfsdk:"tenant_name"`
	Hostname           types.String        `tfsdk:"hostname"`
	ServerName         types.String        `tfsdk:"server_name"`
	State              types.String        `tfsdk:"state"`
	IncludeUnallocated types.Bool          `tfsdk:"include_unallocated"`
	Sessions           []dot1xSessionModel `tfsdk:"sessions"`
	Total              types.Int64         `tfsdk:"total"`
	UnreachableLeaves  []types.String      `tfsdk:"unreachable_leaves"`
	ID                 types.String        `tfsdk:"id"`
}

var dot1xSessionStates = []string{
	"bound", "bound_radius_unreachable", "awaiting_authentication", "rejected",
	"vrf_mismatch", "unallocated_bound", "unallocated", "unknown",
}

func (d *Dot1xSessionsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dot1x_sessions"
}

func (d *Dot1xSessionsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	optional := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Optional: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Live 802.1X state of the fabric's dynamic ports, read from the leaves " +
			"(GET `/fabrics/{fabric}/dot1x/sessions`, or `/fabrics/{fabric}/tenants/{tenant}/dot1x/sessions` when `tenant_name` is set). " +
			"Every page is read.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"tenant_name": optional("Only this tenant's ports."),
			"hostname":    optional("Only this leaf."),
			"server_name": optional("Only this server's ports."),
			"state": schema.StringAttribute{
				MarkdownDescription: "Only ports in this state.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf(dot1xSessionStates...)},
			},
			"include_unallocated": schema.BoolAttribute{
				MarkdownDescription: "Also list ports of servers that no tenant holds. Not used with `tenant_name`.",
				Optional:            true,
			},
			"sessions": schema.ListNestedAttribute{
				MarkdownDescription: "One entry per port.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"hostname":     computedString("Leaf hostname."),
						"interface":    computedString("Leaf port."),
						"server_name":  computedString("Server on the port."),
						"tenant_name":  computedString("Tenant that holds the server."),
						"expected_vrf": computedString("VRF the port should be in."),
						"state":        computedString("One of " + joinCodes(dot1xSessionStates) + "."),
						"actual_vrf":   computedString("VRF the RADIUS server put the port in."),
						"username":     computedString("802.1X user name of the host."),
						"mac_address":  computedString("Host MAC address."),
						"auth_type":    computedString("Authentication type."),
						"session_id":   computedString("Leaf session id."),
					},
				},
			},
			"total":              computedInt("Sessions matching the filters, as Fabric Manager counts them."),
			"unreachable_leaves": computedStrings("Leaves that could not be read."),
			"id":                 computedString("The fabric name, or `<fabric>/<tenant>`."),
		},
	}
}

func joinCodes(codes []string) string {
	out := ""
	for i, c := range codes {
		if i > 0 {
			out += ", "
		}
		out += "`" + c + "`"
	}
	return out
}

func (d *Dot1xSessionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data Dot1xSessionsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	filter := Dot1xSessionFilter{
		TenantName: data.TenantName.ValueString(),
		Hostname:   data.Hostname.ValueString(),
		ServerName: data.ServerName.ValueString(),
		State:      data.State.ValueString(),
	}
	if !data.IncludeUnallocated.IsNull() && !data.IncludeUnallocated.IsUnknown() {
		if filter.TenantName != "" {
			resp.Diagnostics.AddAttributeError(path.Root("include_unallocated"), "Not used with tenant_name",
				"`include_unallocated` applies only to the fabric-wide query; remove it or `tenant_name`.")
			return
		}
		v := data.IncludeUnallocated.ValueBool()
		filter.IncludeUnallocated = &v
	}
	res, err := d.client.ListDot1xSessions(ctx, fabric, filter)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read 802.1X sessions", err.Error())
		return
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	if filter.TenantName != "" {
		data.ID = types.StringValue(fabric + "/" + filter.TenantName)
	}
	data.Sessions = make([]dot1xSessionModel, 0, len(res.Sessions))
	for _, s := range res.Sessions {
		data.Sessions = append(data.Sessions, dot1xSessionModel{
			Hostname:    strOrNull(s.Hostname),
			Interface:   strOrNull(s.Interface),
			ServerName:  strOrNull(s.ServerName),
			TenantName:  strOrNull(s.TenantName),
			ExpectedVrf: strOrNull(s.ExpectedVrf),
			State:       strOrNull(s.State),
			ActualVrf:   strOrNull(s.ActualVrf),
			Username:    strOrNull(s.Username),
			MacAddress:  strOrNull(s.MacAddress),
			AuthType:    strOrNull(s.AuthType),
			SessionID:   strOrNull(s.SessionID),
		})
	}
	data.Total = types.Int64Value(res.Total)
	data.UnreachableLeaves = make([]types.String, 0, len(res.UnreachableLeaves))
	for _, l := range res.UnreachableLeaves {
		data.UnreachableLeaves = append(data.UnreachableLeaves, types.StringValue(l))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// ---------------------------------------------------------- radius export ---

func NewDot1xRadiusExportDataSource() datasource.DataSource {
	return &Dot1xRadiusExportDataSource{}
}

type Dot1xRadiusExportDataSource struct{ fmDataSource }

type dot1xRadiusClientModel struct {
	Hostname      types.String `tfsdk:"hostname"`
	NasIPAddress  types.String `tfsdk:"nas_ip_address"`
	NasIdentifier types.String `tfsdk:"nas_identifier"`
}

type dot1xRadiusPortMappingModel struct {
	NasIdentifier types.String `tfsdk:"nas_identifier"`
	NasPortID     types.String `tfsdk:"nas_port_id"`
	VrfName       types.String `tfsdk:"vrf_name"`
	TenantName    types.String `tfsdk:"tenant_name"`
	ServerName    types.String `tfsdk:"server_name"`
}

type Dot1xRadiusExportDataSourceModel struct {
	FabricName       types.String                  `tfsdk:"fabric_name"`
	Format           types.String                  `tfsdk:"format"`
	VendorName       types.String                  `tfsdk:"vendor_name"`
	VendorID         types.Int64                   `tfsdk:"vendor_id"`
	VendorAttribute  types.String                  `tfsdk:"vendor_attribute"`
	Clients          []dot1xRadiusClientModel      `tfsdk:"clients"`
	PortMappings     []dot1xRadiusPortMappingModel `tfsdk:"port_mappings"`
	FreeRadiusConfig types.String                  `tfsdk:"freeradius_config"`
	ID               types.String                  `tfsdk:"id"`
}

func (d *Dot1xRadiusExportDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dot1x_radius_export"
}

func (d *Dot1xRadiusExportDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The data a RADIUS server needs for the fabric's dynamic tenants (GET `/fabrics/{fabric}/dot1x/radius-export`): " +
			"the leaves as RADIUS clients, and one port-to-VRF rule per dynamic-tenant port. Never includes the shared secret.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"format": schema.StringAttribute{
				MarkdownDescription: "`json` (default) or `freeradius`, which also fills `freeradius_config`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf("json", "freeradius")},
			},
			"vendor_name":      computedString("RADIUS vendor, e.g. `Nvidia`."),
			"vendor_id":        computedInt("Vendor id, e.g. 5703."),
			"vendor_attribute": computedString("Vendor attribute that names the VRF, e.g. `Nvidia-VRF-Name`."),
			"clients": schema.ListNestedAttribute{
				MarkdownDescription: "The leaves, as RADIUS clients.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"hostname":       computedString("Leaf hostname."),
						"nas_ip_address": computedString("Address the leaf sends RADIUS requests from."),
						"nas_identifier": computedString("NAS-Identifier the leaf sends."),
					},
				},
			},
			"port_mappings": schema.ListNestedAttribute{
				MarkdownDescription: "One rule per dynamic-tenant port: which VRF to answer for it.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"nas_identifier": computedString("Leaf."),
						"nas_port_id":    computedString("Leaf port."),
						"vrf_name":       computedString("VRF to put the port in."),
						"tenant_name":    computedString("Tenant."),
						"server_name":    computedString("Server on the port."),
					},
				},
			},
			"freeradius_config": computedString("FreeRADIUS configuration text; only with `format = \"freeradius\"`."),
			"id":                computedString("The fabric name."),
		},
	}
}

func (d *Dot1xRadiusExportDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data Dot1xRadiusExportDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	exp, err := d.client.GetDot1xRadiusExport(ctx, fabric)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read RADIUS export", err.Error())
		return
	}
	data.FreeRadiusConfig = types.StringNull()
	if data.Format.ValueString() == "freeradius" {
		text, err := d.client.GetDot1xRadiusExportFreeRadius(ctx, fabric)
		if err != nil {
			resp.Diagnostics.AddError("Unable to read FreeRADIUS export", err.Error())
			return
		}
		data.FreeRadiusConfig = types.StringValue(text)
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	data.VendorName = strOrNull(exp.Vendor.Name)
	data.VendorID = types.Int64Value(exp.Vendor.ID)
	data.VendorAttribute = strOrNull(exp.Vendor.Attribute)
	data.Clients = make([]dot1xRadiusClientModel, 0, len(exp.Clients))
	for _, c := range exp.Clients {
		data.Clients = append(data.Clients, dot1xRadiusClientModel{
			Hostname:      strOrNull(c.Hostname),
			NasIPAddress:  strOrNull(c.NasIPAddress),
			NasIdentifier: strOrNull(c.NasIdentifier),
		})
	}
	data.PortMappings = make([]dot1xRadiusPortMappingModel, 0, len(exp.PortMappings))
	for _, p := range exp.PortMappings {
		data.PortMappings = append(data.PortMappings, dot1xRadiusPortMappingModel{
			NasIdentifier: strOrNull(p.NasIdentifier),
			NasPortID:     strOrNull(p.NasPortID),
			VrfName:       strOrNull(p.VrfName),
			TenantName:    strOrNull(p.TenantName),
			ServerName:    strOrNull(p.ServerName),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

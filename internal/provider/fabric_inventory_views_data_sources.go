package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ============================================================ inventory ports ===

var _ datasource.DataSource = &FabricInventoryPortsDataSource{}

func NewFabricInventoryPortsDataSource() datasource.DataSource {
	return &FabricInventoryPortsDataSource{}
}

type FabricInventoryPortsDataSource struct{ fmDataSource }

type inventoryPortDS struct {
	PortGuid        types.String `tfsdk:"port_guid"`
	Dname           types.String `tfsdk:"dname"`
	PortName        types.String `tfsdk:"port_name"`
	PortState       types.String `tfsdk:"port_state"`
	LinkSpeedActive types.String `tfsdk:"link_speed_active"`
	TenantID        types.Int64  `tfsdk:"tenant_id"`
	TenantName      types.String `tfsdk:"tenant_name"`
	PkeyValue       types.String `tfsdk:"pkey_value"`
	Allocated       types.Bool   `tfsdk:"allocated"`
	AllocatedAt     types.String `tfsdk:"allocated_at"`
	LastSyncedAt    types.String `tfsdk:"last_synced_at"`
}

type inventoryPortHostDS struct {
	Hostname             types.String      `tfsdk:"hostname"`
	UfmSystemName        types.String      `tfsdk:"ufm_system_name"`
	IPAddress            types.String      `tfsdk:"ip_address"`
	SystemGuid           types.String      `tfsdk:"system_guid"`
	PortCount            types.Int64       `tfsdk:"port_count"`
	AvailableCount       types.Int64       `tfsdk:"available_count"`
	AllocatedCount       types.Int64       `tfsdk:"allocated_count"`
	LastConfiguredTenant types.String      `tfsdk:"last_configured_tenant"`
	Ports                []inventoryPortDS `tfsdk:"ports"`
}

type FabricInventoryPortsDataSourceModel struct {
	FabricName         types.String          `tfsdk:"fabric_name"`
	HostCount          types.Int64           `tfsdk:"host_count"`
	TotalPortCount     types.Int64           `tfsdk:"total_port_count"`
	AvailablePortCount types.Int64           `tfsdk:"available_port_count"`
	AllocatedPortCount types.Int64           `tfsdk:"allocated_port_count"`
	Hosts              []inventoryPortHostDS `tfsdk:"hosts"`
	ID                 types.String          `tfsdk:"id"`
}

func (d *FabricInventoryPortsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fabric_inventory_ports"
}

func (d *FabricInventoryPortsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	portAttrs := map[string]schema.Attribute{
		"port_guid":          computedString("Port GUID."),
		"dname":              computedString("Port display name."),
		"port_name":          computedString("Port name."),
		"port_state":         computedString("Port state."),
		"link_speed_active":  computedString("Active link speed."),
		"tenant_id":          computedInt("Tenant this port is allocated to, if any."),
		"tenant_name":        computedString("Tenant name, if allocated."),
		"pkey_value":         computedString("PKey value."),
		"allocated":          schema.BoolAttribute{MarkdownDescription: "Whether this port is currently allocated.", Computed: true},
		"allocated_at":       computedString("When this port was allocated, if it is."),
		"last_synced_at":     computedString("When this port was last synced from UFM."),
	}
	hostAttrs := map[string]schema.Attribute{
		"hostname":               computedString("N-S hostname if known, else the UFM system name."),
		"ufm_system_name":        computedString("UFM system name."),
		"ip_address":             computedString("Host IP, if known."),
		"system_guid":            computedString("UFM system GUID, if known."),
		"port_count":             computedInt("Total ports on this host."),
		"available_count":        computedInt("Available (unallocated) ports."),
		"allocated_count":        computedInt("Allocated ports."),
		"last_configured_tenant": computedString("Last tenant configured on this host, if any."),
		"ports": schema.ListNestedAttribute{
			MarkdownDescription: "This host's ports.",
			Computed:            true,
			NestedObject:        schema.NestedAttributeObject{Attributes: portAttrs},
		},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads per-host port allocation for a UFM/InfiniBand fabric (`GET /fabrics/{fabric}/inventoryPorts`), from Fabric Manager's own DB. " +
			"Errors on a non-UFM fabric. Read-only; refreshed on every plan/apply.",
		Attributes: map[string]schema.Attribute{
			"fabric_name":          fabricNameDSAttribute(),
			"host_count":           computedInt("Number of hosts."),
			"total_port_count":     computedInt("Total ports across all hosts."),
			"available_port_count": computedInt("Available ports across all hosts."),
			"allocated_port_count": computedInt("Allocated ports across all hosts."),
			"hosts": schema.ListNestedAttribute{
				MarkdownDescription: "Per-host port detail.",
				Computed:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: hostAttrs},
			},
			"id": computedString("The fabric name."),
		},
	}
}

func (d *FabricInventoryPortsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data FabricInventoryPortsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ports, err := d.client.GetInventoryPorts(ctx, fabric)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read fabric inventory ports", err.Error())
		return
	}

	data.HostCount = types.Int64Value(ports.HostCount)
	data.TotalPortCount = types.Int64Value(ports.TotalPortCount)
	data.AvailablePortCount = types.Int64Value(ports.AvailablePortCount)
	data.AllocatedPortCount = types.Int64Value(ports.AllocatedPortCount)
	data.Hosts = make([]inventoryPortHostDS, 0, len(ports.Hosts))
	for _, h := range ports.Hosts {
		portsDS := make([]inventoryPortDS, 0, len(h.Ports))
		for _, p := range h.Ports {
			portsDS = append(portsDS, inventoryPortDS{
				PortGuid:        types.StringValue(p.PortGuid),
				Dname:           types.StringValue(p.Dname),
				PortName:        types.StringValue(p.PortName),
				PortState:       types.StringValue(p.PortState),
				LinkSpeedActive: types.StringValue(p.LinkSpeedActive),
				TenantID:        types.Int64Value(p.TenantID),
				TenantName:      strOrNull(p.TenantName),
				PkeyValue:       types.StringValue(p.PkeyValue),
				Allocated:       types.BoolValue(p.Allocated),
				AllocatedAt:     strOrNull(p.AllocatedAt),
				LastSyncedAt:    strOrNull(p.LastSyncedAt),
			})
		}
		data.Hosts = append(data.Hosts, inventoryPortHostDS{
			Hostname:             types.StringValue(h.Hostname),
			UfmSystemName:        types.StringValue(h.UfmSystemName),
			IPAddress:            strOrNull(h.IPAddress),
			SystemGuid:           strOrNull(h.SystemGuid),
			PortCount:            types.Int64Value(h.PortCount),
			AvailableCount:       types.Int64Value(h.AvailableCount),
			AllocatedCount:       types.Int64Value(h.AllocatedCount),
			LastConfiguredTenant: strOrNull(h.LastConfiguredTenant),
			Ports:                portsDS,
		})
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// ============================================================ inventory hosts ===

var _ datasource.DataSource = &FabricInventoryHostsDataSource{}

func NewFabricInventoryHostsDataSource() datasource.DataSource {
	return &FabricInventoryHostsDataSource{}
}

type FabricInventoryHostsDataSource struct{ fmDataSource }

type inventoryHostDS struct {
	SystemGuid types.String `tfsdk:"system_guid"`
	Hostname   types.String `tfsdk:"hostname"`
	IPAddress  types.String `tfsdk:"ip_address"`
	State      types.String `tfsdk:"state"`
	Vendor     types.String `tfsdk:"vendor"`
	Role       types.String `tfsdk:"role"`
	Type       types.String `tfsdk:"type"`
	PortCount  types.Int64  `tfsdk:"port_count"`
}

type FabricInventoryHostsDataSourceModel struct {
	FabricName types.String      `tfsdk:"fabric_name"`
	Timestamp  types.String      `tfsdk:"timestamp"`
	HostCount  types.Int64       `tfsdk:"host_count"`
	Source     types.String      `tfsdk:"source"`
	Hosts      []inventoryHostDS `tfsdk:"hosts"`
	ID         types.String      `tfsdk:"id"`
}

func (d *FabricInventoryHostsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fabric_inventory_hosts"
}

func (d *FabricInventoryHostsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	hostAttrs := map[string]schema.Attribute{
		"system_guid": computedString("UFM system GUID."),
		"hostname":    computedString("UFM system name."),
		"ip_address":  computedString("Host IP."),
		"state":       computedString("Host state, as UFM reports it."),
		"vendor":      computedString("Host vendor."),
		"role":        computedString("Host role."),
		"type":        computedString("Host type."),
		"port_count":  computedInt("Ports on this host."),
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Queries UFM live (not Fabric Manager's local DB) for a UFM fabric's current hosts (`GET /fabrics/{fabric}/inventoryHosts`) - " +
			"useful before an inventory sync has populated anything. Errors on a non-UFM fabric. Read-only; expect latency/availability to track the live UFM appliance.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"timestamp":   computedString("When UFM was queried."),
			"host_count":  computedInt("Number of hosts."),
			"source":      computedString("Always `UFM_LIVE`."),
			"hosts": schema.ListNestedAttribute{
				MarkdownDescription: "The fabric's hosts, as UFM reports them live.",
				Computed:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: hostAttrs},
			},
			"id": computedString("The fabric name."),
		},
	}
}

func (d *FabricInventoryHostsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data FabricInventoryHostsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	hosts, err := d.client.GetInventoryHosts(ctx, fabric)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read fabric inventory hosts", err.Error())
		return
	}

	data.Timestamp = types.StringValue(hosts.Timestamp)
	data.HostCount = types.Int64Value(hosts.HostCount)
	data.Source = types.StringValue(hosts.Source)
	data.Hosts = make([]inventoryHostDS, 0, len(hosts.Hosts))
	for _, h := range hosts.Hosts {
		data.Hosts = append(data.Hosts, inventoryHostDS{
			SystemGuid: types.StringValue(h.SystemGuid),
			Hostname:   types.StringValue(h.Hostname),
			IPAddress:  types.StringValue(h.IPAddress),
			State:      types.StringValue(h.State),
			Vendor:     types.StringValue(h.Vendor),
			Role:       types.StringValue(h.Role),
			Type:       types.StringValue(h.Type),
			PortCount:  types.Int64Value(h.PortCount),
		})
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

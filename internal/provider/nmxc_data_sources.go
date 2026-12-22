package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ============================================================= domain probe ===

var _ datasource.DataSource = &NmxcDomainProbeDataSource{}

func NewNmxcDomainProbeDataSource() datasource.DataSource {
	return &NmxcDomainProbeDataSource{}
}

type NmxcDomainProbeDataSource struct{ fmDataSource }

type nmxcProbeRequestDS struct {
	Host   types.String `tfsdk:"host"`
	Port   types.Int64  `tfsdk:"port"`
	UseTls types.Bool   `tfsdk:"use_tls"`
}

type nmxcProbeResultDS struct {
	Host       types.String `tfsdk:"host"`
	Port       types.Int64  `tfsdk:"port"`
	Reachable  types.Bool   `tfsdk:"reachable"`
	Configured types.Bool   `tfsdk:"configured"`
	Error      types.String `tfsdk:"error"`
}

type NmxcDomainProbeDataSourceModel struct {
	FabricName types.String        `tfsdk:"fabric_name"`
	Domains    []nmxcProbeRequestDS `tfsdk:"domains"`
	Results    []nmxcProbeResultDS  `tfsdk:"results"`
	ID         types.String        `tfsdk:"id"`
}

func (d *NmxcDomainProbeDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nmxc_domain_probe"
}

func (d *NmxcDomainProbeDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Checks reachability and configuration state of candidate NMX-C controllers before registering them " +
			"(`POST /fabrics/{fabric}/nmxc/domains/probe`). Always a 200 with per-controller results, even when every controller is unreachable; " +
			"re-run on every plan/apply.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"domains": schema.ListNestedAttribute{
				MarkdownDescription: "Controllers to probe.",
				Required:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"host": requiredDSString("NMX-C controller host/IP."),
						"port": schema.Int64Attribute{
							MarkdownDescription: "Controller port. Defaults to `9370` if unset.",
							Optional:            true,
						},
						"use_tls": schema.BoolAttribute{
							MarkdownDescription: "Probe over TLS. Defaults to `false` if unset.",
							Optional:            true,
						},
					},
				},
			},
			"results": schema.ListNestedAttribute{
				MarkdownDescription: "One result per entry in `domains`, same order.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"host":       computedString("Controller host/IP, echoed back."),
						"port":       computedInt("Controller port, echoed back."),
						"reachable":  schema.BoolAttribute{MarkdownDescription: "Whether the NMX-C controller answered at all.", Computed: true},
						"configured": schema.BoolAttribute{MarkdownDescription: "Whether the controller additionally reports configuration complete (`CONFIG_DONE`).", Computed: true},
						"error":      computedString("Connectivity or configuration problem, if any."),
					},
				},
			},
			"id": computedString("The fabric name."),
		},
	}
}

func (d *NmxcDomainProbeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data NmxcDomainProbeDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	reqs := make([]NmxcProbeRequest, 0, len(data.Domains))
	for _, dom := range data.Domains {
		reqs = append(reqs, NmxcProbeRequest{
			Host:   dom.Host.ValueString(),
			Port:   dom.Port.ValueInt64(),
			UseTls: dom.UseTls.ValueBool(),
		})
	}

	results, err := d.client.ProbeNmxcDomains(ctx, fabric, reqs)
	if err != nil {
		resp.Diagnostics.AddError("Unable to probe NMX-C domains", err.Error())
		return
	}

	data.Results = make([]nmxcProbeResultDS, 0, len(results))
	for _, r := range results {
		data.Results = append(data.Results, nmxcProbeResultDS{
			Host:       types.StringValue(r.Host),
			Port:       types.Int64Value(r.Port),
			Reachable:  types.BoolValue(r.Reachable),
			Configured: types.BoolValue(r.Configured),
			Error:      strOrNull(r.Error),
		})
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// ================================================================ inventory ===

var _ datasource.DataSource = &NmxcInventoryDataSource{}

func NewNmxcInventoryDataSource() datasource.DataSource {
	return &NmxcInventoryDataSource{}
}

type NmxcInventoryDataSource struct{ fmDataSource }

type nmxcPartitionDS struct {
	PartitionID    types.Int64  `tfsdk:"partition_id"`
	PartitionName  types.String `tfsdk:"partition_name"`
	TenantID       types.Int64  `tfsdk:"tenant_id"`
	TenantName     types.String `tfsdk:"tenant_name"`
	ResiliencyMode types.String `tfsdk:"resiliency_mode"`
	Status         types.String `tfsdk:"status"`
	GpuCount       types.Int64  `tfsdk:"gpu_count"`
}

type nmxcGpuDS struct {
	GpuUid       types.String `tfsdk:"gpu_uid"`
	GpuID        types.Int64  `tfsdk:"gpu_id"`
	HealthStatus types.String `tfsdk:"health_status"`
	PartitionID  types.Int64  `tfsdk:"partition_id"`
	TenantID     types.Int64  `tfsdk:"tenant_id"`
	TenantName   types.String `tfsdk:"tenant_name"`
	SystemUid    types.String `tfsdk:"system_uid"`
}

type nmxcServerDS struct {
	ServerName    types.String `tfsdk:"server_name"`
	TrayIndex     types.Int64  `tfsdk:"tray_index"`
	TotalGpus     types.Int64  `tfsdk:"total_gpus"`
	FreeGpus      types.Int64  `tfsdk:"free_gpus"`
	AllocatedGpus types.Int64  `tfsdk:"allocated_gpus"`
	TenantID      types.Int64  `tfsdk:"tenant_id"`
	TenantName    types.String `tfsdk:"tenant_name"`
	Gpus          []nmxcGpuDS  `tfsdk:"gpus"`
}

type nmxcDomainDS struct {
	DomainID          types.Int64       `tfsdk:"domain_id"`
	DomainName        types.String      `tfsdk:"domain_name"`
	ConnectionState   types.String      `tfsdk:"connection_state"`
	NmxcHost          types.String      `tfsdk:"nmxc_host"`
	NmxcPort          types.Int64       `tfsdk:"nmxc_port"`
	MaxGpus           types.Int64       `tfsdk:"max_gpus"`
	MaxPartitions     types.Int64       `tfsdk:"max_partitions"`
	TopologyType      types.String      `tfsdk:"topology_type"`
	LastSyncedAt      types.String      `tfsdk:"last_synced_at"`
	GpuCount          types.Int64       `tfsdk:"gpu_count"`
	FreeGpuCount      types.Int64       `tfsdk:"free_gpu_count"`
	AllocatedGpuCount types.Int64       `tfsdk:"allocated_gpu_count"`
	ServerCount       types.Int64       `tfsdk:"server_count"`
	Partitions        []nmxcPartitionDS `tfsdk:"partitions"`
	Servers           []nmxcServerDS    `tfsdk:"servers"`
}

type NmxcInventoryDataSourceModel struct {
	FabricName        types.String   `tfsdk:"fabric_name"`
	FabricType        types.String   `tfsdk:"fabric_type"`
	OverallHealth     types.String   `tfsdk:"overall_health"`
	DomainCount       types.Int64    `tfsdk:"domain_count"`
	TotalGpuCount     types.Int64    `tfsdk:"total_gpu_count"`
	FreeGpuCount      types.Int64    `tfsdk:"free_gpu_count"`
	AllocatedGpuCount types.Int64    `tfsdk:"allocated_gpu_count"`
	ServerCount       types.Int64    `tfsdk:"server_count"`
	Domains           []nmxcDomainDS `tfsdk:"domains"`
	ID                types.String   `tfsdk:"id"`
}

func (d *NmxcInventoryDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nmxc_inventory"
}

func (d *NmxcInventoryDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	gpuAttrs := map[string]schema.Attribute{
		"gpu_uid":       computedString("GPU UID."),
		"gpu_id":        computedInt("GPU id within its server."),
		"health_status": computedString("GPU health status."),
		"partition_id":  computedInt("Partition this GPU belongs to, if allocated."),
		"tenant_id":     computedInt("Tenant this GPU is allocated to, if any."),
		"tenant_name":   computedString("Tenant name, if allocated."),
		"system_uid":    computedString("System UID."),
	}
	serverAttrs := map[string]schema.Attribute{
		"server_name":    computedString("Server name."),
		"tray_index":     computedInt("Tray index within the domain."),
		"total_gpus":     computedInt("Total GPUs on this server."),
		"free_gpus":      computedInt("Free GPUs on this server."),
		"allocated_gpus": computedInt("Allocated GPUs on this server."),
		"tenant_id":      computedInt("Tenant this server is allocated to, if any."),
		"tenant_name":    computedString("Tenant name, if allocated."),
		"gpus": schema.ListNestedAttribute{
			MarkdownDescription: "This server's GPUs.",
			Computed:            true,
			NestedObject:        schema.NestedAttributeObject{Attributes: gpuAttrs},
		},
	}
	partitionAttrs := map[string]schema.Attribute{
		"partition_id":    computedInt("Partition id."),
		"partition_name":  computedString("Partition name."),
		"tenant_id":       computedInt("Tenant this partition is assigned to."),
		"tenant_name":     computedString("Tenant name."),
		"resiliency_mode": computedString("Partition resiliency mode."),
		"status":          computedString("Partition status."),
		"gpu_count":       computedInt("GPUs in this partition."),
	}
	domainAttrs := map[string]schema.Attribute{
		"domain_id":           computedInt("Internal domain id."),
		"domain_name":         computedString("Domain name, as registered."),
		"connection_state":    computedString("Live connection state, e.g. `ACTIVE`, `RECONNECTING`, `DEGRADED`."),
		"nmxc_host":           computedString("NMX-C controller host/IP."),
		"nmxc_port":           computedInt("NMX-C controller port."),
		"max_gpus":            computedInt("Maximum GPUs the controller reports."),
		"max_partitions":      computedInt("Maximum partitions the controller supports."),
		"topology_type":       computedString("Domain topology type."),
		"last_synced_at":      computedString("When this domain was last synced."),
		"gpu_count":           computedInt("Total GPUs in this domain."),
		"free_gpu_count":      computedInt("Free GPUs in this domain."),
		"allocated_gpu_count": computedInt("Allocated GPUs in this domain."),
		"server_count":        computedInt("Servers in this domain."),
		"partitions": schema.ListNestedAttribute{
			MarkdownDescription: "Tenant partitions carved out of this domain.",
			Computed:            true,
			NestedObject:        schema.NestedAttributeObject{Attributes: partitionAttrs},
		},
		"servers": schema.ListNestedAttribute{
			MarkdownDescription: "Servers (GPU trays) attached to this domain.",
			Computed:            true,
			NestedObject:        schema.NestedAttributeObject{Attributes: serverAttrs},
		},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the fabric-wide NMX-C (NVLink) domain, GPU, and health snapshot (`GET /fabrics/{fabric}/nmxc/inventory`), " +
			"served entirely from Fabric Manager's local DB plus in-memory connection state - no live gRPC calls. " +
			"Fails if the fabric has no registered NMX-C domains or NMX-C integration is disabled.",
		Attributes: map[string]schema.Attribute{
			"fabric_name":         fabricNameDSAttribute(),
			"fabric_type":         computedString("Fabric type, as NMX-C reports it."),
			"overall_health":      computedString("`HEALTHY` if every domain is ACTIVE, `DEGRADED` if any is RECONNECTING, `UNHEALTHY` if any is DEGRADED."),
			"domain_count":        computedInt("Number of registered domains."),
			"total_gpu_count":     computedInt("Total GPUs across all domains."),
			"free_gpu_count":      computedInt("Free GPUs across all domains."),
			"allocated_gpu_count": computedInt("Allocated GPUs across all domains."),
			"server_count":        computedInt("Servers across all domains."),
			"domains": schema.ListNestedAttribute{
				MarkdownDescription: "Per-domain detail.",
				Computed:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: domainAttrs},
			},
			"id": computedString("The fabric name."),
		},
	}
}

func (d *NmxcInventoryDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data NmxcInventoryDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	inv, err := d.client.GetNmxcInventory(ctx, fabric)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read NMX-C inventory", err.Error())
		return
	}

	data.FabricName = types.StringValue(fabric)
	data.FabricType = types.StringValue(inv.FabricType)
	data.OverallHealth = types.StringValue(inv.OverallHealth)
	data.DomainCount = types.Int64Value(inv.Summary.DomainCount)
	data.TotalGpuCount = types.Int64Value(inv.Summary.TotalGpuCount)
	data.FreeGpuCount = types.Int64Value(inv.Summary.FreeGpuCount)
	data.AllocatedGpuCount = types.Int64Value(inv.Summary.AllocatedGpuCount)
	data.ServerCount = types.Int64Value(inv.Summary.ServerCount)

	data.Domains = make([]nmxcDomainDS, 0, len(inv.Domains))
	for _, dm := range inv.Domains {
		partitions := make([]nmxcPartitionDS, 0, len(dm.Partitions))
		for _, p := range dm.Partitions {
			partitions = append(partitions, nmxcPartitionDS{
				PartitionID:    types.Int64Value(p.PartitionID),
				PartitionName:  types.StringValue(p.PartitionName),
				TenantID:       types.Int64Value(p.TenantID),
				TenantName:     types.StringValue(p.TenantName),
				ResiliencyMode: types.StringValue(p.ResiliencyMode),
				Status:         types.StringValue(p.Status),
				GpuCount:       types.Int64Value(p.GpuCount),
			})
		}
		servers := make([]nmxcServerDS, 0, len(dm.Servers))
		for _, s := range dm.Servers {
			gpus := make([]nmxcGpuDS, 0, len(s.Gpus))
			for _, g := range s.Gpus {
				gpus = append(gpus, nmxcGpuDS{
					GpuUid:       types.StringValue(g.GpuUid),
					GpuID:        types.Int64Value(g.GpuID),
					HealthStatus: types.StringValue(g.HealthStatus),
					PartitionID:  types.Int64Value(g.PartitionID),
					TenantID:     types.Int64Value(g.TenantID),
					TenantName:   types.StringValue(g.TenantName),
					SystemUid:    types.StringValue(g.SystemUid),
				})
			}
			servers = append(servers, nmxcServerDS{
				ServerName:    types.StringValue(s.ServerName),
				TrayIndex:     types.Int64Value(s.TrayIndex),
				TotalGpus:     types.Int64Value(s.TotalGpus),
				FreeGpus:      types.Int64Value(s.FreeGpus),
				AllocatedGpus: types.Int64Value(s.AllocatedGpus),
				TenantID:      types.Int64Value(s.TenantID),
				TenantName:    types.StringValue(s.TenantName),
				Gpus:          gpus,
			})
		}
		data.Domains = append(data.Domains, nmxcDomainDS{
			DomainID:          types.Int64Value(dm.DomainID),
			DomainName:        types.StringValue(dm.DomainName),
			ConnectionState:   types.StringValue(dm.ConnectionState),
			NmxcHost:          types.StringValue(dm.NmxcHost),
			NmxcPort:          types.Int64Value(dm.NmxcPort),
			MaxGpus:           types.Int64Value(dm.MaxGpus),
			MaxPartitions:     types.Int64Value(dm.MaxPartitions),
			TopologyType:      types.StringValue(dm.TopologyType),
			LastSyncedAt:      types.StringValue(dm.LastSyncedAt),
			GpuCount:          types.Int64Value(dm.GpuCount),
			FreeGpuCount:      types.Int64Value(dm.FreeGpuCount),
			AllocatedGpuCount: types.Int64Value(dm.AllocatedGpuCount),
			ServerCount:       types.Int64Value(dm.ServerCount),
			Partitions:        partitions,
			Servers:           servers,
		})
	}

	data.ID = types.StringValue(fabric)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

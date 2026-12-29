package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &FabricInventoryDataSource{}

func NewFabricInventoryDataSource() datasource.DataSource {
	return &FabricInventoryDataSource{}
}

type FabricInventoryDataSource struct{ fmDataSource }

type fabricInventoryDeviceDS struct {
	Hostname      types.String `tfsdk:"hostname"`
	IPAddress     types.String `tfsdk:"ip_address"`
	Username      types.String `tfsdk:"username"`
	DeviceType    types.String `tfsdk:"device_type"`
	DeviceRole    types.String `tfsdk:"device_role"`
	Sku           types.String `tfsdk:"sku"`
	InterfaceData types.String `tfsdk:"interface_data"`
	Status        types.String `tfsdk:"status"`
	ExecuteConfig types.String `tfsdk:"execute_config"`
	UfmSystemName types.String `tfsdk:"ufm_system_name"`
}

type FabricInventoryDataSourceModel struct {
	FabricName types.String              `tfsdk:"fabric_name"`
	Devices    []fabricInventoryDeviceDS `tfsdk:"devices"`
	ID         types.String              `tfsdk:"id"`
}

func (d *FabricInventoryDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fabric_inventory"
}

func (d *FabricInventoryDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	deviceAttrs := map[string]schema.Attribute{
		"hostname":        computedString("Device hostname."),
		"ip_address":      computedString("Device management IP."),
		"username":        computedString("Device login username."),
		"device_type":     computedString("Free-text device type."),
		"device_role":     computedString("Free-text device role."),
		"sku":             computedString("Device SKU."),
		"interface_data":  computedString("Free-text interface data."),
		"status":          computedString("Free-text device status."),
		"execute_config":  computedString("`no` means Fabric Manager skips pushing config to this device."),
		"ufm_system_name": computedString("UFM system name, for UFM/InfiniBand fabrics."),
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a fabric's pre-deploy device inventory (`GET /getInventoryByFabricName/{name}`). Read-only; refreshed on every plan/apply. " +
			"Device passwords are never returned by Fabric Manager and so are not exposed here - manage them with `fabricapi_fabric_inventory` instead.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": fabricNameDSAttribute(),
			"devices": schema.ListNestedAttribute{
				MarkdownDescription: "The fabric's device list.",
				Computed:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: deviceAttrs},
			},
			"id": computedString("The fabric name."),
		},
	}
}

func (d *FabricInventoryDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data FabricInventoryDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	fabric, diags := d.fabric(data.FabricName)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	devices, err := d.client.GetInventoryByFabricName(ctx, fabric)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read fabric inventory", err.Error())
		return
	}

	data.Devices = make([]fabricInventoryDeviceDS, 0, len(devices))
	for _, dev := range devices {
		data.Devices = append(data.Devices, fabricInventoryDeviceDS{
			Hostname:      types.StringValue(dev.Hostname),
			IPAddress:     types.StringValue(dev.IPAddress),
			Username:      strOrNull(dev.Username),
			DeviceType:    strOrNull(dev.DeviceType),
			DeviceRole:    strOrNull(dev.DeviceRole),
			Sku:           strOrNull(dev.Sku),
			InterfaceData: strOrNull(dev.InterfaceData),
			Status:        strOrNull(dev.Status),
			ExecuteConfig: strOrNull(dev.ExecuteConfig),
			UfmSystemName: strOrNull(dev.UfmSystemName),
		})
	}
	data.FabricName = types.StringValue(fabric)
	data.ID = types.StringValue(fabric)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

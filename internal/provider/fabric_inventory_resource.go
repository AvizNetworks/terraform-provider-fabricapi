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

var _ resource.Resource = &FabricInventoryResource{}

func NewFabricInventoryResource() resource.Resource {
	return &FabricInventoryResource{}
}

// FabricInventoryResource owns a fabric's ENTIRE pre-deploy device inventory
// (the `inventory` table, read before Day-0 derives an intent from it).
// Create/Update both send the full desired device list to `PATCH
// /fabrics/{fabric}/editInventoryData`, matching that endpoint's actual
// delete-all/insert-all semantics - every apply that changes even one device
// replaces the whole list server-side. Destroy removes every device this
// resource knows about via `DELETE /fabrics/{fabric}/inventory`.
//
// This is deliberately separate from `fabricapi_fabric` (which owns
// fabric-level settings) and from `fabricapi_fabric_deploy` (which derives
// and pushes Day-0 config from whatever inventory is saved here).
type FabricInventoryResource struct {
	client *APIClient
}

type FabricInventoryDeviceModel struct {
	Hostname      types.String `tfsdk:"hostname"`
	IPAddress     types.String `tfsdk:"ip_address"`
	Username      types.String `tfsdk:"username"`
	Password      types.String `tfsdk:"password"`
	DeviceType    types.String `tfsdk:"device_type"`
	DeviceRole    types.String `tfsdk:"device_role"`
	Sku           types.String `tfsdk:"sku"`
	InterfaceData types.String `tfsdk:"interface_data"`
	Status        types.String `tfsdk:"status"`
	ExecuteConfig types.String `tfsdk:"execute_config"`
	UfmSystemName types.String `tfsdk:"ufm_system_name"`
}

type FabricInventoryResourceModel struct {
	FabricName types.String                 `tfsdk:"fabric_name"`
	Devices    []FabricInventoryDeviceModel `tfsdk:"devices"`
	ID         types.String                 `tfsdk:"id"`
}

func inventoryDeviceSchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"hostname": schema.StringAttribute{
			MarkdownDescription: "Device hostname. This, together with the fabric name, is how Fabric Manager matches devices across applies.",
			Required:            true,
		},
		"ip_address": schema.StringAttribute{
			MarkdownDescription: "Device management IP.",
			Required:            true,
		},
		"username": schema.StringAttribute{
			MarkdownDescription: "Device login username.",
			Optional:            true,
		},
		"password": schema.StringAttribute{
			MarkdownDescription: "Device login password. Fabric Manager never echoes a stored password back, so leaving this unset on an existing " +
				"device (matched by hostname) keeps whatever password is already stored - it does not clear it.",
			Optional:  true,
			Sensitive: true,
		},
		"device_type": schema.StringAttribute{
			MarkdownDescription: "Free-text device type.",
			Optional:            true,
		},
		"device_role": schema.StringAttribute{
			MarkdownDescription: "Free-text device role, e.g. `spine`, `leaf`, `border leaf`.",
			Optional:            true,
		},
		"sku": schema.StringAttribute{
			MarkdownDescription: "Device SKU.",
			Optional:            true,
		},
		"interface_data": schema.StringAttribute{
			MarkdownDescription: "Free-text interface data.",
			Optional:            true,
		},
		"status": schema.StringAttribute{
			MarkdownDescription: "Free-text device status.",
			Optional:            true,
			Computed:            true,
		},
		"execute_config": schema.StringAttribute{
			MarkdownDescription: "Set to `no` to mark this device topology-only (Fabric Manager skips pushing config to it); any other value configures it normally.",
			Optional:            true,
			Computed:            true,
		},
		"ufm_system_name": schema.StringAttribute{
			MarkdownDescription: "UFM system name, for UFM/InfiniBand fabrics.",
			Optional:            true,
			Computed:            true,
		},
	}
}

func (r *FabricInventoryResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fabric_inventory"
}

func (r *FabricInventoryResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Owns a fabric's entire pre-deploy device inventory (`PATCH /fabrics/{fabric}/editInventoryData` for create/update, " +
			"`DELETE /fabrics/{fabric}/inventory` for destroy). Fabric Manager's edit endpoint replaces the WHOLE list on every call - there is no " +
			"per-device patch primitive safe enough to build a reconciling resource on - so always set `devices` to the complete desired list, not a delta. " +
			"`devices` order isn't significant to Fabric Manager, but Terraform compares this list positionally, so reordering devices between applies " +
			"shows as a change even though nothing on the server actually differs.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric whose inventory to manage. If unset, uses the provider-level fabric.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"devices": schema.ListNestedAttribute{
				MarkdownDescription: "The fabric's complete device list.",
				Required:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: inventoryDeviceSchema()},
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The fabric name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *FabricInventoryResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *FabricInventoryResource) fabricName(data FabricInventoryResourceModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	name := resolveFabricName(r.client.Fabric, data.FabricName)
	if strings.TrimSpace(name) == "" {
		diags.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
	}
	return name, diags
}

func toInventoryDevice(fabricName string, m FabricInventoryDeviceModel) InventoryDevice {
	return InventoryDevice{
		IPAddress:     m.IPAddress.ValueString(),
		Username:      m.Username.ValueString(),
		Password:      m.Password.ValueString(),
		Hostname:      m.Hostname.ValueString(),
		DeviceType:    m.DeviceType.ValueString(),
		DeviceRole:    m.DeviceRole.ValueString(),
		Sku:           m.Sku.ValueString(),
		InterfaceData: m.InterfaceData.ValueString(),
		Status:        m.Status.ValueString(),
		FabricName:    fabricName,
		ExecuteConfig: m.ExecuteConfig.ValueString(),
		UfmSystemName: m.UfmSystemName.ValueString(),
	}
}

func (r *FabricInventoryResource) apply(ctx context.Context, data *FabricInventoryResourceModel, diags *diag.Diagnostics, action string) {
	fabricName, d := r.fabricName(*data)
	diags.Append(d...)
	if diags.HasError() {
		return
	}

	devices := make([]InventoryDevice, 0, len(data.Devices))
	for _, m := range data.Devices {
		devices = append(devices, toInventoryDevice(fabricName, m))
	}

	if err := r.client.EditInventoryData(ctx, fabricName, devices); err != nil {
		diags.AddError("Unable to "+action+" fabric inventory", err.Error())
		return
	}

	data.FabricName = types.StringValue(fabricName)
	data.ID = types.StringValue(fabricName)
	r.refreshDevices(ctx, data, fabricName, diags)
}

// refreshDevices reads the fabric's live inventory and merges it into data:
// every field except Password is taken from the API (Password is never
// echoed back, so each device keeps whatever Password is already in data).
func (r *FabricInventoryResource) refreshDevices(ctx context.Context, data *FabricInventoryResourceModel, fabricName string, diags *diag.Diagnostics) {
	live, err := r.client.GetInventoryByFabricName(ctx, fabricName)
	if err != nil {
		diags.AddError("Unable to read fabric inventory", err.Error())
		return
	}

	passwordByHostname := make(map[string]types.String, len(data.Devices))
	for _, m := range data.Devices {
		passwordByHostname[m.Hostname.ValueString()] = m.Password
	}

	out := make([]FabricInventoryDeviceModel, 0, len(live))
	for _, d := range live {
		password := types.StringNull()
		if p, ok := passwordByHostname[d.Hostname]; ok {
			password = p
		}
		out = append(out, FabricInventoryDeviceModel{
			Hostname:      types.StringValue(d.Hostname),
			IPAddress:     types.StringValue(d.IPAddress),
			Username:      strOrNull(d.Username),
			Password:      password,
			DeviceType:    strOrNull(d.DeviceType),
			DeviceRole:    strOrNull(d.DeviceRole),
			Sku:           strOrNull(d.Sku),
			InterfaceData: strOrNull(d.InterfaceData),
			Status:        strOrNull(d.Status),
			ExecuteConfig: strOrNull(d.ExecuteConfig),
			UfmSystemName: strOrNull(d.UfmSystemName),
		})
	}
	data.Devices = out
}

func (r *FabricInventoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data FabricInventoryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, &resp.Diagnostics, "create")
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *FabricInventoryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data FabricInventoryResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.refreshDevices(ctx, &data, fabricName, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(data.Devices) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	data.FabricName = types.StringValue(fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *FabricInventoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data FabricInventoryResourceModel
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

func (r *FabricInventoryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data FabricInventoryResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	hostnames := make([]string, 0, len(data.Devices))
	for _, m := range data.Devices {
		hostnames = append(hostnames, m.Hostname.ValueString())
	}
	if len(hostnames) == 0 {
		return
	}
	if _, err := r.client.DeleteInventoryByHostnames(ctx, fabricName, hostnames); err != nil && !isFMNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete fabric inventory", err.Error())
		return
	}
}

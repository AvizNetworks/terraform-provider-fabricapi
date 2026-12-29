package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &NmxcDomainResource{}

func NewNmxcDomainResource() resource.Resource {
	return &NmxcDomainResource{}
}

// NmxcDomainResource registers/deregisters one NMX-C (NVLink) domain on a
// fabric (PATCH /fabrics/{fabric}/nmxc/domains, operation ADD/DELETE). There
// is no update API: changing host/port/use_tls replaces the resource
// (deregister, then register again).
type NmxcDomainResource struct {
	client *APIClient
}

type NmxcDomainResourceModel struct {
	FabricName      types.String `tfsdk:"fabric_name"`
	DomainName      types.String `tfsdk:"domain_name"`
	Host            types.String `tfsdk:"host"`
	Port            types.Int64  `tfsdk:"port"`
	UseTls          types.Bool   `tfsdk:"use_tls"`
	ConnectionState types.String `tfsdk:"connection_state"`
	LastSyncedAt    types.String `tfsdk:"last_synced_at"`
	ID              types.String `tfsdk:"id"`
}

func (r *NmxcDomainResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nmxc_domain"
}

func (r *NmxcDomainResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Registers an NVIDIA NMX-C (NVLink) domain controller on a fabric (`PATCH /fabrics/{fabric}/nmxc/domains`, operation `ADD`/`DELETE`). " +
			"NMX-C integration must be enabled on Fabric Manager, or every call 503s. There is no update API - changing `host`, `port`, or `use_tls` replaces the resource. " +
			"Destroying it refuses (with reason `ACTIVE_TENANTS`) while the domain still has tenant partitions assigned; offboard those tenants first.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to register the domain on. If unset, uses the provider-level fabric.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"domain_name": schema.StringAttribute{
				MarkdownDescription: "Name to register the domain under. This is the resource's key.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"host": schema.StringAttribute{
				MarkdownDescription: "NMX-C controller host/IP.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"port": schema.Int64Attribute{
				MarkdownDescription: "NMX-C controller port. Defaults to `9370`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(9370),
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"use_tls": schema.BoolAttribute{
				MarkdownDescription: "Connect to the controller over TLS. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"connection_state": schema.StringAttribute{
				MarkdownDescription: "Fabric Manager's live connection state for this domain, e.g. `ACTIVE`, `RECONNECTING`, `DEGRADED`.",
				Computed:            true,
			},
			"last_synced_at": schema.StringAttribute{
				MarkdownDescription: "When Fabric Manager last synced inventory/health from this domain.",
				Computed:            true,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "`<fabric_name>/<domain_name>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *NmxcDomainResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *NmxcDomainResource) fabricName(data NmxcDomainResourceModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	name := resolveFabricName(r.client.Fabric, data.FabricName)
	if strings.TrimSpace(name) == "" {
		diags.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
	}
	return name, diags
}

func (r *NmxcDomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data NmxcDomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	domainName := data.DomainName.ValueString()
	result, err := r.client.RegisterNmxcDomains(ctx, fabricName, []NmxcDomainSpec{{
		DomainName: domainName,
		Host:       data.Host.ValueString(),
		Port:       data.Port.ValueInt64(),
		UseTls:     data.UseTls.ValueBool(),
	}})
	if err != nil {
		resp.Diagnostics.AddError("Unable to register NMX-C domain", err.Error())
		return
	}
	if len(result.NotRegistered) > 0 {
		resp.Diagnostics.AddError("NMX-C domain registration failed",
			fmt.Sprintf("%s: %s", result.NotRegistered[0].DomainName, result.NotRegistered[0].Error))
		return
	}

	data.FabricName = types.StringValue(fabricName)
	data.ID = types.StringValue(fabricName + "/" + domainName)
	r.refreshFromInventory(ctx, &data, fabricName, domainName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// refreshFromInventory fills ConnectionState/LastSyncedAt (and, best-effort,
// Host/Port) from the fabric's NMX-C inventory snapshot. Returns false if the
// domain is no longer present (fabric gone, or no NMX-C domains left).
func (r *NmxcDomainResource) refreshFromInventory(ctx context.Context, data *NmxcDomainResourceModel, fabricName, domainName string) bool {
	inv, err := r.client.GetNmxcInventory(ctx, fabricName)
	if err != nil {
		if isFMNotFound(err) || isNmxcNoDomains(err) {
			return false
		}
		// Leave the previously-known state in place rather than erroring the
		// whole plan over a transient inventory read failure.
		return true
	}
	for _, d := range inv.Domains {
		if d.DomainName != domainName {
			continue
		}
		data.ConnectionState = types.StringValue(d.ConnectionState)
		data.LastSyncedAt = strOrNull(d.LastSyncedAt)
		if d.NmxcHost != "" {
			data.Host = types.StringValue(d.NmxcHost)
		}
		if d.NmxcPort != 0 {
			data.Port = types.Int64Value(d.NmxcPort)
		}
		return true
	}
	return false
}

func isNmxcNoDomains(err error) bool {
	var apiErr *FMAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.Code == "NOT_NMXC_FABRIC" || apiErr.Code == "NMXC_NOT_ENABLED"
}

func (r *NmxcDomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data NmxcDomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.refreshFromInventory(ctx, &data, fabricName, data.DomainName.ValueString()) {
		resp.State.RemoveResource(ctx)
		return
	}
	data.FabricName = types.StringValue(fabricName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *NmxcDomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", "Every attribute of fabricapi_nmxc_domain forces replacement.")
}

func (r *NmxcDomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data NmxcDomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName, diags := r.fabricName(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	result, err := r.client.DeregisterNmxcDomains(ctx, fabricName, []string{data.DomainName.ValueString()})
	if err != nil {
		if isFMNotFound(err) || isNmxcNoDomains(err) {
			return
		}
		resp.Diagnostics.AddError("Unable to deregister NMX-C domain", err.Error())
		return
	}
	if len(result.NotDeregistered) > 0 {
		f := result.NotDeregistered[0]
		if f.Reason == "ACTIVE_TENANTS" {
			resp.Diagnostics.AddError("NMX-C domain still has tenants allocated",
				fmt.Sprintf("%s: %s - offboard its tenant partitions before destroying this resource.", f.DomainName, f.Error))
			return
		}
		if f.Reason != "NOT_FOUND" {
			resp.Diagnostics.AddError("Unable to deregister NMX-C domain", fmt.Sprintf("%s: %s", f.DomainName, f.Error))
			return
		}
	}
}

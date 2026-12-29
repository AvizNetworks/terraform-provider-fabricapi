package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Both resources here are action-style (like fabricapi_dhcp_reconcile): Create
// runs the action and records the result, any input change runs it again, and
// Delete only forgets it.

func actionFabricAttr() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "Fabric to act on. If unset, uses the provider-level fabric.",
		Optional:            true,
		Computed:            true,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.RequiresReplace(),
			stringplanmodifier.UseStateForUnknown(),
		},
	}
}

func actionTriggersAttr() schema.MapAttribute {
	return schema.MapAttribute{
		MarkdownDescription: "Arbitrary values; changing any of them runs the action again (e.g. `{ at = timestamp() }` to run on every apply).",
		Optional:            true,
		ElementType:         types.StringType,
		PlanModifiers:       []planmodifier.Map{mapplanmodifier.RequiresReplace()},
	}
}

func actionComputedString(desc string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func actionComputedInt(desc string) schema.Int64Attribute {
	return schema.Int64Attribute{MarkdownDescription: desc, Computed: true}
}

func configureClient(providerData any, diags interface {
	AddError(string, string)
}) *APIClient {
	if providerData == nil {
		return nil
	}
	client, ok := providerData.(*APIClient)
	if !ok {
		diags.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *APIClient, got: %T", providerData))
		return nil
	}
	return client
}

// ------------------------------------------------------------------- sync ---

func NewDot1xSyncResource() resource.Resource {
	return &Dot1xSyncResource{}
}

// Dot1xSyncResource runs POST /fabrics/{fabric}/dot1x/config/sync.
type Dot1xSyncResource struct {
	client *APIClient
}

type Dot1xSyncResourceModel struct {
	FabricName      types.String `tfsdk:"fabric_name"`
	OnFailure       types.String `tfsdk:"on_failure"`
	Triggers        types.Map    `tfsdk:"triggers"`
	JobID           types.String `tfsdk:"job_id"`
	JobState        types.String `tfsdk:"job_state"`
	LeavesTotal     types.Int64  `tfsdk:"leaves_total"`
	LeavesSucceeded types.Int64  `tfsdk:"leaves_succeeded"`
	LeavesNoChange  types.Int64  `tfsdk:"leaves_no_change"`
	LeavesFailed    types.Int64  `tfsdk:"leaves_failed"`
	ConfigVersion   types.Int64  `tfsdk:"config_version"`
	ID              types.String `tfsdk:"id"`
}

func (r *Dot1xSyncResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dot1x_sync"
}

func (r *Dot1xSyncResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Pushes the fabric's stored 802.1X configuration to every east-west leaf again (`POST /fabrics/{fabric}/dot1x/config/sync`): " +
			"repairs leaves that drifted (see `fabricapi_dot1x_drift`) and covers leaves added since. The fabric must have an 802.1X configuration. " +
			"Hosts on dynamic tenants re-authenticate on the leaves that change. " +
			"Action-style resource: runs on create and whenever `triggers` changes; destroy only removes it from state.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": actionFabricAttr(),
			"on_failure": schema.StringAttribute{
				MarkdownDescription: "`stop` (default on Fabric Manager) or `continue` when a leaf fails.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf("stop", "continue")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"triggers":         actionTriggersAttr(),
			"job_id":           actionComputedString("Id of the sync job."),
			"job_state":        actionComputedString("`succeeded` (a failed or partial job is reported as an error)."),
			"leaves_total":     actionComputedInt("Leaves the job covered."),
			"leaves_succeeded": actionComputedInt("Leaves changed."),
			"leaves_no_change": actionComputedInt("Leaves that already matched."),
			"leaves_failed":    actionComputedInt("Leaves that failed."),
			"config_version":   actionComputedInt("Configuration version after the sync."),
			"id":               actionComputedString("`dot1xsync:<fabric>`."),
		},
	}
}

func (r *Dot1xSyncResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := configureClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *Dot1xSyncResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m Dot1xSyncResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, m.FabricName)
	if strings.TrimSpace(fabricName) == "" {
		resp.Diagnostics.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
		return
	}
	res, err := r.client.SyncDot1xConfig(ctx, fabricName, m.OnFailure.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("802.1X sync failed", err.Error())
		return
	}
	m.FabricName = types.StringValue(fabricName)
	m.ID = types.StringValue("dot1xsync:" + fabricName)
	m.JobID, m.JobState = types.StringValue(""), types.StringValue("")
	m.LeavesTotal, m.LeavesSucceeded, m.LeavesNoChange, m.LeavesFailed = types.Int64Value(0), types.Int64Value(0), types.Int64Value(0), types.Int64Value(0)
	if j := res.Job; j != nil {
		m.JobID, m.JobState = types.StringValue(j.ID), types.StringValue(j.State)
		m.LeavesTotal = types.Int64Value(j.Progress.Total)
		m.LeavesSucceeded = types.Int64Value(j.Progress.Succeeded)
		m.LeavesNoChange = types.Int64Value(j.Progress.NoChange)
		m.LeavesFailed = types.Int64Value(j.Progress.Failed)
	}
	m.ConfigVersion = types.Int64Value(0)
	if res.Config != nil {
		m.ConfigVersion = types.Int64Value(res.Config.Version)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *Dot1xSyncResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State.Raw = req.State.Raw
}

func (r *Dot1xSyncResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", "Change `triggers` to run the sync again.")
}

func (r *Dot1xSyncResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

// ---------------------------------------------------------- reauthenticate ---

func NewDot1xReauthenticateResource() resource.Resource {
	return &Dot1xReauthenticateResource{}
}

// Dot1xReauthenticateResource runs POST /fabrics/{fabric}/tenants/{tenant}/dot1x/reauthenticate.
type Dot1xReauthenticateResource struct {
	client *APIClient
}

type dot1xPortRefModel struct {
	Hostname  types.String `tfsdk:"hostname"`
	Interface types.String `tfsdk:"interface"`
}

var dot1xReauthPortAttrTypes = map[string]attr.Type{
	"hostname":    types.StringType,
	"interface":   types.StringType,
	"mac_address": types.StringType,
	"result":      types.StringType,
	"error_code":  types.StringType,
	"message":     types.StringType,
}

type Dot1xReauthenticateResourceModel struct {
	FabricName      types.String        `tfsdk:"fabric_name"`
	TenantName      types.String        `tfsdk:"tenant_name"`
	Ports           []dot1xPortRefModel `tfsdk:"ports"`
	Force           types.Bool          `tfsdk:"force"`
	Triggers        types.Map           `tfsdk:"triggers"`
	Deauthenticated types.Int64         `tfsdk:"deauthenticated"`
	Skipped         types.Int64         `tfsdk:"skipped"`
	Failed          types.Int64         `tfsdk:"failed"`
	Results         types.List          `tfsdk:"results"`
	ID              types.String        `tfsdk:"id"`
}

func (r *Dot1xReauthenticateResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dot1x_reauthenticate"
}

func (r *Dot1xReauthenticateResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Forces the hosts on a dynamic tenant's ports to authenticate again, so that a RADIUS change applies now " +
			"(`POST /fabrics/{fabric}/tenants/{tenant}/dot1x/reauthenticate`). Their sessions are de-authenticated and the hosts log in again. " +
			"If any port fails, the apply fails with Fabric Manager's reason. " +
			"Action-style resource: runs on create and whenever an input or `triggers` changes; destroy only removes it from state.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": actionFabricAttr(),
			"tenant_name": schema.StringAttribute{
				MarkdownDescription: "A dynamic tenant.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"ports": schema.ListNestedAttribute{
				MarkdownDescription: "Only these leaf ports of the tenant. Omit for all of its ports.",
				Optional:            true,
				PlanModifiers:       []planmodifier.List{listplanmodifier.RequiresReplace()},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"hostname":  schema.StringAttribute{MarkdownDescription: "Leaf hostname.", Required: true},
						"interface": schema.StringAttribute{MarkdownDescription: "Leaf port, e.g. `swp1s0`.", Required: true},
					},
				},
			},
			"force": schema.BoolAttribute{
				MarkdownDescription: "De-authenticate even when the RADIUS server looks unreachable (the hosts may then stay logged out). Default `false`.",
				Optional:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"triggers":        actionTriggersAttr(),
			"deauthenticated": actionComputedInt("Sessions de-authenticated."),
			"skipped":         actionComputedInt("Ports skipped because the RADIUS server was unreachable."),
			"failed":          actionComputedInt("Ports that failed."),
			"results": schema.ListNestedAttribute{
				MarkdownDescription: "One entry per port: `result` is `deauthenticated`, `no_session`, `skipped_radius_unreachable` or `failed`.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"hostname":    schema.StringAttribute{Computed: true},
						"interface":   schema.StringAttribute{Computed: true},
						"mac_address": schema.StringAttribute{Computed: true},
						"result":      schema.StringAttribute{Computed: true},
						"error_code":  schema.StringAttribute{Computed: true},
						"message":     schema.StringAttribute{Computed: true},
					},
				},
			},
			"id": actionComputedString("`dot1xreauth:<fabric>/<tenant>`."),
		},
	}
}

func (r *Dot1xReauthenticateResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c := configureClient(req.ProviderData, &resp.Diagnostics); c != nil {
		r.client = c
	}
}

func (r *Dot1xReauthenticateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m Dot1xReauthenticateResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, m.FabricName)
	if strings.TrimSpace(fabricName) == "" {
		resp.Diagnostics.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
		return
	}
	tenant := m.TenantName.ValueString()
	ports := make([]Dot1xPortRef, 0, len(m.Ports))
	for _, p := range m.Ports {
		ports = append(ports, Dot1xPortRef{Hostname: p.Hostname.ValueString(), Interface: p.Interface.ValueString()})
	}
	res, err := r.client.ReauthenticateDot1xTenant(ctx, fabricName, tenant, ports, m.Force.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("802.1X re-authentication failed", err.Error())
		return
	}
	results := make([]attr.Value, 0, len(res.Ports))
	for _, p := range res.Ports {
		obj, d := types.ObjectValue(dot1xReauthPortAttrTypes, map[string]attr.Value{
			"hostname":    types.StringValue(p.Hostname),
			"interface":   types.StringValue(p.Interface),
			"mac_address": types.StringValue(p.MacAddress),
			"result":      types.StringValue(p.Result),
			"error_code":  types.StringValue(p.ErrorCode),
			"message":     types.StringValue(p.Message),
		})
		resp.Diagnostics.Append(d...)
		results = append(results, obj)
	}
	list, d := types.ListValue(types.ObjectType{AttrTypes: dot1xReauthPortAttrTypes}, results)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.FabricName = types.StringValue(fabricName)
	m.ID = types.StringValue(fmt.Sprintf("dot1xreauth:%s/%s", fabricName, tenant))
	m.Deauthenticated = types.Int64Value(res.Deauthenticated)
	m.Skipped = types.Int64Value(res.Skipped)
	m.Failed = types.Int64Value(res.Failed)
	m.Results = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *Dot1xReauthenticateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State.Raw = req.State.Raw
}

func (r *Dot1xReauthenticateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", "Change `triggers` to re-authenticate again.")
}

func (r *Dot1xReauthenticateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

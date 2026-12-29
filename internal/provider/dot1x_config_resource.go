package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &Dot1xConfigResource{}
	_ resource.ResourceWithImportState = &Dot1xConfigResource{}
)

// Fabric Manager's defaults for a new configuration (Dot1xConfigService). The
// schema uses the same values, so leaving an attribute out means what it means
// to FM, and removing one from the configuration resets it.
const (
	dot1xDefaultAuthPort            = 1812
	dot1xDefaultAcctPort            = 1813
	dot1xDefaultRadiusVrf           = "mgmt"
	dot1xDefaultReauthInterval      = 60
	dot1xDefaultReauthTimeoutIgnore = true
	dot1xDefaultTxIdentityEnabled   = true
	dot1xDefaultTxIdentityDelay     = 1
	dot1xDefaultTxIdentityInterval  = 1
	dot1xDefaultPreAuthLldp         = "both"
)

func NewDot1xConfigResource() resource.Resource {
	return &Dot1xConfigResource{}
}

// Dot1xConfigResource manages a fabric's 802.1X configuration: the RADIUS
// server the east-west leaves authenticate hosts against, and the 802.1X
// timers. Create is PUT, Read is GET, Update is PATCH of the changed fields,
// Delete is DELETE (which also removes 802.1X from the leaves).
type Dot1xConfigResource struct {
	client *APIClient
}

type dot1xRadiusServerModel struct {
	Address         types.String `tfsdk:"address"`
	SharedSecret    types.String `tfsdk:"shared_secret"`
	AuthPort        types.Int64  `tfsdk:"auth_port"`
	AcctPort        types.Int64  `tfsdk:"acct_port"`
	Vrf             types.String `tfsdk:"vrf"`
	SharedSecretSet types.Bool   `tfsdk:"shared_secret_set"`
}

type Dot1xConfigResourceModel struct {
	FabricName               types.String            `tfsdk:"fabric_name"`
	RadiusServer             *dot1xRadiusServerModel `tfsdk:"radius_server"`
	ReauthenticationInterval types.Int64             `tfsdk:"reauthentication_interval"`
	ReauthTimeoutIgnore      types.Bool              `tfsdk:"reauth_timeout_ignore"`
	TxIdentityEnabled        types.Bool              `tfsdk:"tx_identity_enabled"`
	TxIdentityDelay          types.Int64             `tfsdk:"tx_identity_delay"`
	TxIdentityInterval       types.Int64             `tfsdk:"tx_identity_interval"`
	PreAuthLldp              types.String            `tfsdk:"pre_auth_lldp"`
	AcknowledgeDisruption    types.Bool              `tfsdk:"acknowledge_disruption"`
	OnFailure                types.String            `tfsdk:"on_failure"`

	Version            types.Int64  `tfsdk:"version"`
	State              types.String `tfsdk:"state"`
	LeavesTotal        types.Int64  `tfsdk:"leaves_total"`
	LeavesApplied      types.Int64  `tfsdk:"leaves_applied"`
	LastJobID          types.String `tfsdk:"last_job_id"`
	LastAppliedAt      types.String `tfsdk:"last_applied_at"`
	TenantCount        types.Int64  `tfsdk:"tenant_count"`
	DynamicTenantCount types.Int64  `tfsdk:"dynamic_tenant_count"`
	Warnings           types.List   `tfsdk:"warnings"`
	ID                 types.String `tfsdk:"id"`
}

func (r *Dot1xConfigResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dot1x_config"
}

func (r *Dot1xConfigResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A fabric's 802.1X configuration (`/fabrics/{fabric}/dot1x/config`): the RADIUS server the east-west leaves " +
			"check hosts against, and the 802.1X timers. Fabric Manager pushes it to every east-west leaf; it is needed before a tenant " +
			"can use `allocation_mode = \"dynamic\"`.\n\n" +
			"The fabric must be deployed, have east-west leaves on Cumulus Linux 5.18 or later, and be tenant-aware on east-west.\n\n" +
			"Create is a PUT, changes are a PATCH of the changed fields (sent with `If-Match` of `version`), destroy is a DELETE that also " +
			"removes 802.1X from the leaves (refused while dynamic tenants exist). Fabric Manager never returns the shared secret, so a " +
			"secret changed outside Terraform is not detected. Import with the fabric name.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to configure. If unset, uses the provider-level fabric.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"radius_server": schema.SingleNestedAttribute{
				MarkdownDescription: "The RADIUS server the leaves send authentication requests to.",
				Required:            true,
				Attributes: map[string]schema.Attribute{
					"address": schema.StringAttribute{
						MarkdownDescription: "IPv4 address of the RADIUS server. Changing it needs `shared_secret` too.",
						Required:            true,
					},
					"shared_secret": schema.StringAttribute{
						MarkdownDescription: "Shared secret between the leaves and the RADIUS server (at most 256 characters). " +
							"Fabric Manager never returns it; it is kept in Terraform state as a sensitive value.",
						Required:   true,
						Sensitive:  true,
						Validators: []validator.String{stringvalidator.LengthBetween(1, 256)},
					},
					"auth_port": schema.Int64Attribute{
						MarkdownDescription: fmt.Sprintf("RADIUS authentication port. Default %d.", dot1xDefaultAuthPort),
						Optional:            true,
						Computed:            true,
						Default:             int64default.StaticInt64(dot1xDefaultAuthPort),
						Validators:          []validator.Int64{int64validator.Between(1, 65535)},
					},
					"acct_port": schema.Int64Attribute{
						MarkdownDescription: fmt.Sprintf("RADIUS accounting port. Default %d.", dot1xDefaultAcctPort),
						Optional:            true,
						Computed:            true,
						Default:             int64default.StaticInt64(dot1xDefaultAcctPort),
						Validators:          []validator.Int64{int64validator.Between(1, 65535)},
					},
					"vrf": schema.StringAttribute{
						MarkdownDescription: fmt.Sprintf("VRF on the leaves through which the RADIUS server is reached (at most 16 characters). Default `%s`.", dot1xDefaultRadiusVrf),
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString(dot1xDefaultRadiusVrf),
						Validators:          []validator.String{stringvalidator.LengthBetween(1, 16)},
					},
					"shared_secret_set": schema.BoolAttribute{
						MarkdownDescription: "Whether Fabric Manager has a shared secret stored.",
						Computed:            true,
						PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
					},
				},
			},
			"reauthentication_interval": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("Seconds between re-authentications of a host, 0–86640. Default %d.", dot1xDefaultReauthInterval),
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(dot1xDefaultReauthInterval),
				Validators:          []validator.Int64{int64validator.Between(0, 86640)},
			},
			"reauth_timeout_ignore": schema.BoolAttribute{
				MarkdownDescription: "Keep a host authorized when a re-authentication times out (RADIUS unreachable). Default `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(dot1xDefaultReauthTimeoutIgnore),
			},
			"tx_identity_enabled": schema.BoolAttribute{
				MarkdownDescription: "Leaves send EAP identity requests to hosts. Default `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(dot1xDefaultTxIdentityEnabled),
			},
			"tx_identity_delay": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("Seconds before the first identity request, 1–60. Default %d.", dot1xDefaultTxIdentityDelay),
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(dot1xDefaultTxIdentityDelay),
				Validators:          []validator.Int64{int64validator.Between(1, 60)},
			},
			"tx_identity_interval": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("Seconds between identity requests, 1–3600. Default %d.", dot1xDefaultTxIdentityInterval),
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(dot1xDefaultTxIdentityInterval),
				Validators:          []validator.Int64{int64validator.Between(1, 3600)},
			},
			"pre_auth_lldp": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf("LLDP allowed on a port before it is authenticated: `none`, `ingress`, `egress` or `both`. Default `%s`.", dot1xDefaultPreAuthLldp),
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(dot1xDefaultPreAuthLldp),
				Validators:          []validator.String{stringvalidator.OneOf("none", "ingress", "egress", "both")},
			},
			"acknowledge_disruption": schema.BoolAttribute{
				MarkdownDescription: "Allow a change that makes every leaf re-authenticate its hosts while the fabric has dynamic tenants " +
					"(sent as `acknowledgeDisruption=true`). Without it Fabric Manager refuses such a change with DISRUPTION_NOT_ACKNOWLEDGED. " +
					"Not stored by Fabric Manager. Default `false`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"on_failure": schema.StringAttribute{
				MarkdownDescription: "What a job does when a leaf fails: `stop` (change no further leaf) or `continue` (change every leaf that can be). " +
					"Applies to each create, change and destroy; not stored by Fabric Manager. Default `stop`.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString("stop"),
				Validators: []validator.String{stringvalidator.OneOf("stop", "continue")},
			},

			"version": schema.Int64Attribute{
				MarkdownDescription: "Version of the stored configuration; sent as `If-Match` on change and destroy.",
				Computed:            true,
			},
			"state": schema.StringAttribute{
				MarkdownDescription: "`pending`, `applying`, `applied`, `partially_applied`, `failed` or `deleting`.",
				Computed:            true,
			},
			"leaves_total": schema.Int64Attribute{
				MarkdownDescription: "East-west leaves the configuration is for.",
				Computed:            true,
			},
			"leaves_applied": schema.Int64Attribute{
				MarkdownDescription: "Leaves that carry the configuration.",
				Computed:            true,
			},
			"last_job_id": schema.StringAttribute{
				MarkdownDescription: "Id of the last configuration job.",
				Computed:            true,
			},
			"last_applied_at": schema.StringAttribute{
				MarkdownDescription: "UTC time of the last job that reached every leaf.",
				Computed:            true,
			},
			"tenant_count": schema.Int64Attribute{
				MarkdownDescription: "Regular tenants of the fabric.",
				Computed:            true,
			},
			"dynamic_tenant_count": schema.Int64Attribute{
				MarkdownDescription: "Those of them that are dynamic.",
				Computed:            true,
			},
			"warnings": schema.ListAttribute{
				MarkdownDescription: "Fabric Manager's warnings about the last create or change, as `CODE field: message`.",
				Computed:            true,
				ElementType:         types.StringType,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The fabric name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *Dot1xConfigResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// dot1xPutBody is the full PUT body for the planned configuration.
func dot1xPutBody(m *Dot1xConfigResourceModel) Dot1xConfigRequest {
	return Dot1xConfigRequest{
		RadiusServer: Dot1xRadiusServerRequest{
			Address:      strings.TrimSpace(m.RadiusServer.Address.ValueString()),
			SharedSecret: m.RadiusServer.SharedSecret.ValueString(),
			AuthPort:     m.RadiusServer.AuthPort.ValueInt64(),
			AcctPort:     m.RadiusServer.AcctPort.ValueInt64(),
			Vrf:          m.RadiusServer.Vrf.ValueString(),
		},
		ReauthenticationInterval: m.ReauthenticationInterval.ValueInt64(),
		ReauthTimeoutIgnore:      m.ReauthTimeoutIgnore.ValueBool(),
		TxIdentityRequest: Dot1xTxIdentity{
			Enabled:  m.TxIdentityEnabled.ValueBool(),
			Delay:    m.TxIdentityDelay.ValueInt64(),
			Interval: m.TxIdentityInterval.ValueInt64(),
		},
		PreAuthLldp: m.PreAuthLldp.ValueString(),
		OnFailure:   m.OnFailure.ValueString(),
	}
}

// dot1xPatchBody holds only the fields that differ between plan and state; nil
// when nothing Fabric Manager stores has changed. A new address carries the
// secret too, as FM requires.
func dot1xPatchBody(plan, state *Dot1xConfigResourceModel) map[string]any {
	body := map[string]any{}
	radius := map[string]any{}
	pr, sr := plan.RadiusServer, state.RadiusServer
	addressChanged := !pr.Address.Equal(sr.Address)
	if addressChanged {
		radius["address"] = strings.TrimSpace(pr.Address.ValueString())
	}
	if addressChanged || !pr.SharedSecret.Equal(sr.SharedSecret) {
		radius["sharedSecret"] = pr.SharedSecret.ValueString()
	}
	if !pr.AuthPort.Equal(sr.AuthPort) {
		radius["authPort"] = pr.AuthPort.ValueInt64()
	}
	if !pr.AcctPort.Equal(sr.AcctPort) {
		radius["acctPort"] = pr.AcctPort.ValueInt64()
	}
	if !pr.Vrf.Equal(sr.Vrf) {
		radius["vrf"] = pr.Vrf.ValueString()
	}
	if len(radius) > 0 {
		body["radiusServer"] = radius
	}
	if !plan.ReauthenticationInterval.Equal(state.ReauthenticationInterval) {
		body["reauthenticationInterval"] = plan.ReauthenticationInterval.ValueInt64()
	}
	if !plan.ReauthTimeoutIgnore.Equal(state.ReauthTimeoutIgnore) {
		body["reauthTimeoutIgnore"] = plan.ReauthTimeoutIgnore.ValueBool()
	}
	tx := map[string]any{}
	if !plan.TxIdentityEnabled.Equal(state.TxIdentityEnabled) {
		tx["enabled"] = plan.TxIdentityEnabled.ValueBool()
	}
	if !plan.TxIdentityDelay.Equal(state.TxIdentityDelay) {
		tx["delay"] = plan.TxIdentityDelay.ValueInt64()
	}
	if !plan.TxIdentityInterval.Equal(state.TxIdentityInterval) {
		tx["interval"] = plan.TxIdentityInterval.ValueInt64()
	}
	if len(tx) > 0 {
		body["txIdentityRequest"] = tx
	}
	if !plan.PreAuthLldp.Equal(state.PreAuthLldp) {
		body["preAuthLldp"] = plan.PreAuthLldp.ValueString()
	}
	if len(body) == 0 {
		return nil
	}
	if v := plan.OnFailure.ValueString(); v != "" {
		body["onFailure"] = v
	}
	return body
}

// setDot1xConfigState copies Fabric Manager's view into m. The shared secret is
// never returned, so m keeps the one it has.
func setDot1xConfigState(m *Dot1xConfigResourceModel, fabricName string, cfg *Dot1xConfig) {
	m.FabricName = types.StringValue(fabricName)
	m.ID = types.StringValue(fabricName)
	if m.RadiusServer == nil {
		m.RadiusServer = &dot1xRadiusServerModel{SharedSecret: types.StringNull()}
	}
	m.RadiusServer.Address = types.StringValue(cfg.RadiusServer.Address)
	m.RadiusServer.AuthPort = types.Int64Value(cfg.RadiusServer.AuthPort)
	m.RadiusServer.AcctPort = types.Int64Value(cfg.RadiusServer.AcctPort)
	m.RadiusServer.Vrf = types.StringValue(cfg.RadiusServer.Vrf)
	m.RadiusServer.SharedSecretSet = types.BoolValue(cfg.RadiusServer.SharedSecretSet)
	m.ReauthenticationInterval = types.Int64Value(cfg.ReauthenticationInterval)
	m.ReauthTimeoutIgnore = types.BoolValue(cfg.ReauthTimeoutIgnore)
	m.TxIdentityEnabled = types.BoolValue(cfg.TxIdentityRequest.Enabled)
	m.TxIdentityDelay = types.Int64Value(cfg.TxIdentityRequest.Delay)
	m.TxIdentityInterval = types.Int64Value(cfg.TxIdentityRequest.Interval)
	m.PreAuthLldp = types.StringValue(cfg.PreAuthLldp)
	m.Version = types.Int64Value(cfg.Version)
	m.State = types.StringValue(cfg.Status.State)
	m.LeavesTotal = types.Int64Value(cfg.Status.LeavesTotal)
	m.LeavesApplied = types.Int64Value(cfg.Status.LeavesApplied)
	m.LastJobID = types.StringValue(cfg.Status.LastJobID)
	m.LastAppliedAt = types.StringValue(cfg.Status.LastAppliedAt)
	m.TenantCount = types.Int64Value(cfg.TenantCount)
	m.DynamicTenantCount = types.Int64Value(cfg.DynamicTenantCount)
	// Not returned by FM; null after an import.
	if m.AcknowledgeDisruption.IsUnknown() {
		m.AcknowledgeDisruption = types.BoolNull()
	}
	if m.OnFailure.IsUnknown() {
		m.OnFailure = types.StringNull()
	}
}

func dot1xWarningsList(ws []Dot1xWarning) types.List {
	vals := make([]string, 0, len(ws))
	for _, w := range ws {
		s := w.Code
		if w.Field != "" {
			s += " " + w.Field
		}
		if w.Message != "" {
			s += ": " + w.Message
		}
		vals = append(vals, s)
	}
	l, _ := types.ListValueFrom(context.Background(), types.StringType, vals)
	return l
}

func dot1xWarningDiags(ws []Dot1xWarning) diag.Diagnostics {
	var d diag.Diagnostics
	for _, w := range ws {
		d.AddWarning("802.1X configuration warning: "+w.Code, strings.TrimSpace(w.Field+" "+w.Message))
	}
	return d
}

func (r *Dot1xConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan Dot1xConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, plan.FabricName)
	if strings.TrimSpace(fabricName) == "" {
		resp.Diagnostics.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
		return
	}

	existing, err := r.client.GetDot1xConfig(ctx, fabricName)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read 802.1X configuration", err.Error())
		return
	}
	if existing != nil {
		resp.Diagnostics.AddError(
			"802.1X configuration already exists",
			fmt.Sprintf("Fabric %q already has an 802.1X configuration (version %d). Import it instead of creating it again:\n"+
				"  terraform import fabricapi_dot1x_config.<name> %s", fabricName, existing.Version, fabricName),
		)
		return
	}

	res, err := r.client.PutDot1xConfig(ctx, fabricName, dot1xPutBody(&plan), 0, plan.AcknowledgeDisruption.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("Unable to create 802.1X configuration", err.Error())
		// A job that failed on some leaves still stores the configuration. Record it so that
		// Terraform knows it exists (it is marked tainted because of the error).
		if cfg, getErr := r.client.GetDot1xConfig(ctx, fabricName); getErr == nil && cfg != nil {
			setDot1xConfigState(&plan, fabricName, cfg)
			plan.Warnings = dot1xWarningsList(nil)
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		}
		return
	}
	cfg := res.Config
	if cfg == nil {
		if cfg, err = r.client.GetDot1xConfig(ctx, fabricName); err != nil || cfg == nil {
			resp.Diagnostics.AddError("Unable to read 802.1X configuration after create", fmt.Sprintf("%v", err))
			return
		}
	}
	setDot1xConfigState(&plan, fabricName, cfg)
	plan.Warnings = dot1xWarningsList(res.Warnings)
	resp.Diagnostics.Append(dot1xWarningDiags(res.Warnings)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *Dot1xConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state Dot1xConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, state.FabricName)
	cfg, err := r.client.GetDot1xConfig(ctx, fabricName)
	if err != nil {
		if isFMNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read 802.1X configuration", err.Error())
		return
	}
	if cfg == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	setDot1xConfigState(&state, fabricName, cfg)
	if state.Warnings.IsNull() || state.Warnings.IsUnknown() {
		state.Warnings = dot1xWarningsList(nil)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Dot1xConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state Dot1xConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, state.FabricName)

	var warnings []Dot1xWarning
	var cfg *Dot1xConfig
	if body := dot1xPatchBody(&plan, &state); body != nil {
		res, err := r.client.PatchDot1xConfig(ctx, fabricName, body, state.Version.ValueInt64(), plan.AcknowledgeDisruption.ValueBool())
		if err != nil {
			resp.Diagnostics.AddError("Unable to update 802.1X configuration", err.Error())
			return
		}
		cfg, warnings = res.Config, res.Warnings
	}
	if cfg == nil {
		// Only Terraform-side settings changed (acknowledge_disruption, on_failure), or FM sent no config.
		var err error
		if cfg, err = r.client.GetDot1xConfig(ctx, fabricName); err != nil || cfg == nil {
			resp.Diagnostics.AddError("Unable to read 802.1X configuration after update", fmt.Sprintf("%v", err))
			return
		}
	}
	setDot1xConfigState(&plan, fabricName, cfg)
	plan.Warnings = dot1xWarningsList(warnings)
	resp.Diagnostics.Append(dot1xWarningDiags(warnings)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *Dot1xConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state Dot1xConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, state.FabricName)
	err := r.client.DeleteDot1xConfig(ctx, fabricName, state.Version.ValueInt64(), state.OnFailure.ValueString())
	if err != nil && !isFMNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete 802.1X configuration", err.Error())
	}
}

func (r *Dot1xConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("fabric_name"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

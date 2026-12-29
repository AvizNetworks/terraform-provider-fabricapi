package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &NicoConfigResource{}
	_ resource.ResourceWithImportState = &NicoConfigResource{}
	_ resource.ResourceWithModifyPlan  = &NicoConfigResource{}
)

func NewNicoConfigResource() resource.Resource {
	return &NicoConfigResource{}
}

// NicoConfigResource saves a fabric's NVIDIA Infra Controller (NICo)
// connection and maps its GPU servers to NICo machines, as the ONES UI's NICo
// dialog does: nico/test (Verify), nico/config (save), then
// nico/servers/{server} for each changed mapping.
type NicoConfigResource struct {
	client *APIClient
}

type NicoConfigResourceModel struct {
	FabricName     types.String `tfsdk:"fabric_name"`
	APIURL         types.String `tfsdk:"api_url"`
	TokenURL       types.String `tfsdk:"token_url"`
	ClientID       types.String `tfsdk:"client_id"`
	ClientSecret   types.String `tfsdk:"client_secret"`
	ProviderOrg    types.String `tfsdk:"provider_org"`
	TenantOrg      types.String `tfsdk:"tenant_org"`
	SiteID         types.String `tfsdk:"site_id"`
	ServerMachines types.Map    `tfsdk:"server_machines"`
	Sites          types.List   `tfsdk:"sites"`
	Machines       types.List   `tfsdk:"machines"`
	ID             types.String `tfsdk:"id"`
}

// Read-only lists NICo reports, so the site and the machines can be picked
// from `terraform output` (the UI's NICo dialog shows the same).
var nicoSiteAttrTypes = map[string]attr.Type{
	"id":     types.StringType,
	"name":   types.StringType,
	"status": types.StringType,
}

var nicoMachineAttrTypes = map[string]attr.Type{
	"machine_id":    types.StringType,
	"serial":        types.StringType,
	"status":        types.StringType,
	"has_dpu":       types.BoolType,
	"mapped_server": types.StringType,
}

func nicoSitesValue(sites []NicoSite) (types.List, diag.Diagnostics) {
	vals := make([]attr.Value, 0, len(sites))
	var diags diag.Diagnostics
	for _, s := range sites {
		v, d := types.ObjectValue(nicoSiteAttrTypes, map[string]attr.Value{
			"id": types.StringValue(s.ID), "name": types.StringValue(s.Name), "status": types.StringValue(s.Status),
		})
		diags.Append(d...)
		vals = append(vals, v)
	}
	l, d := types.ListValue(types.ObjectType{AttrTypes: nicoSiteAttrTypes}, vals)
	diags.Append(d...)
	return l, diags
}

func strPtrValue(p *string) types.String {
	if p == nil {
		return types.StringValue("")
	}
	return types.StringValue(*p)
}

func nicoMachinesValue(machines []NicoMachine) (types.List, diag.Diagnostics) {
	vals := make([]attr.Value, 0, len(machines))
	var diags diag.Diagnostics
	for _, m := range machines {
		v, d := types.ObjectValue(nicoMachineAttrTypes, map[string]attr.Value{
			"machine_id":    types.StringValue(m.MachineID),
			"serial":        strPtrValue(m.Serial),
			"status":        types.StringValue(m.Status),
			"has_dpu":       types.BoolValue(m.HasDpu),
			"mapped_server": strPtrValue(m.MappedServer),
		})
		diags.Append(d...)
		vals = append(vals, v)
	}
	l, d := types.ListValue(types.ObjectType{AttrTypes: nicoMachineAttrTypes}, vals)
	diags.Append(d...)
	return l, diags
}

// refreshMachines lists the site's machines into state. It only warns on
// failure: the list is informational.
func (r *NicoConfigResource) refreshMachines(ctx context.Context, fabricName string, data *NicoConfigResourceModel, diags *diag.Diagnostics) {
	machines, err := r.client.ListNicoMachines(ctx, fabricName)
	if err != nil {
		diags.AddWarning("Unable to list NICo machines", err.Error())
		return
	}
	l, d := nicoMachinesValue(machines)
	diags.Append(d...)
	data.Machines = l
}

// settleComputed replaces values still unknown after an apply, which state cannot hold.
func (m *NicoConfigResourceModel) settleComputed() {
	if m.Sites.IsUnknown() {
		m.Sites = types.ListValueMust(types.ObjectType{AttrTypes: nicoSiteAttrTypes}, nil)
	}
	if m.Machines.IsUnknown() {
		m.Machines = types.ListValueMust(types.ObjectType{AttrTypes: nicoMachineAttrTypes}, nil)
	}
}

func (r *NicoConfigResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nico_config"
}

func (r *NicoConfigResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	required := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Required: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Connects a fabric to NVIDIA Infra Controller (NICo) and maps its GPU servers to NICo machines — the ONES UI's NICo dialog. " +
			"The fabric must be an `NVIDIA SpX RA` fabric with `network_config.nico_enabled = true`. " +
			"Each apply checks the connection first (`nico/test`) and fails without saving if NICo refuses it. " +
			"Destroying this resource only removes it from state: Fabric Manager has no API to remove NICo settings, so they stay on the fabric until the fabric is deleted.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to configure. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"api_url":   required("NICo REST API URL, e.g. `http://10.0.0.1:18388`."),
			"token_url": required("Token URL (OIDC / Keycloak) used to get NICo access tokens."),
			"client_id": required("OAuth client ID, e.g. `nico-api`."),
			"client_secret": schema.StringAttribute{
				MarkdownDescription: "OAuth client secret. Fabric Manager never returns it, so a change made outside Terraform is not detected.",
				Required:            true,
				Sensitive:           true,
			},
			"provider_org": required("NICo org that owns the site."),
			"tenant_org":   required("NICo org that holds the ONES tenants as VPCs."),
			"site_id": schema.StringAttribute{
				MarkdownDescription: "NICo site this fabric is. Leave unset when NICo has one site: it is picked automatically. " +
					"When NICo has several, it is required, and the error lists the sites to choose from. " +
					"Changing it re-maps the servers, since each site has its own machines.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"server_machines": schema.MapAttribute{
				MarkdownDescription: "GPU server name → NICo machine, given as its machine ID or serial number, e.g. `{ \"hgx-su00-h00\" = \"SN1234\" }`. " +
					"A machine can back only one server. Servers left out are not changed. The ONES UI requires every GPU server to be mapped before NICo can manage the fabric.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"sites": schema.ListNestedAttribute{
				MarkdownDescription: "NICo's sites, from the last connection check: pick `site_id` from here when NICo has several (also listed by the error when `site_id` is unset).",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":     schema.StringAttribute{Computed: true},
					"name":   schema.StringAttribute{Computed: true},
					"status": schema.StringAttribute{Computed: true},
				}},
			},
			"machines": schema.ListNestedAttribute{
				MarkdownDescription: "The machines of the fabric's NICo site, listed once the settings are saved — the list the UI's NICo dialog shows. Use a `serial` (or `machine_id`) from here in `server_machines`.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"machine_id":    schema.StringAttribute{Computed: true},
					"serial":        schema.StringAttribute{Computed: true},
					"status":        schema.StringAttribute{Computed: true},
					"has_dpu":       schema.BoolAttribute{Computed: true},
					"mapped_server": schema.StringAttribute{Computed: true},
				}},
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The fabric name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *NicoConfigResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (m NicoConfigResourceModel) connection(siteID string) NicoConnection {
	return NicoConnection{
		Enabled:      true, // the UI has no off switch; NICo is chosen on the fabric
		APIURL:       strings.TrimSpace(m.APIURL.ValueString()),
		TokenURL:     strings.TrimSpace(m.TokenURL.ValueString()),
		ClientID:     strings.TrimSpace(m.ClientID.ValueString()),
		ClientSecret: m.ClientSecret.ValueString(),
		ProviderOrg:  strings.TrimSpace(m.ProviderOrg.ValueString()),
		TenantOrg:    strings.TrimSpace(m.TenantOrg.ValueString()),
		SiteID:       siteID,
	}
}

func knownString(v types.String) string {
	if v.IsNull() || v.IsUnknown() {
		return ""
	}
	return strings.TrimSpace(v.ValueString())
}

// pickNicoSite chooses the site as the UI does: the only one, else the chosen
// one if NICo has it. sites == nil means an FM without site support, where
// the chosen site (possibly blank) is sent as is.
func pickNicoSite(sites []NicoSite, chosen string) (string, error) {
	if sites == nil {
		return chosen, nil
	}
	if len(sites) == 0 {
		return "", fmt.Errorf("NICo has no sites. Add a site in NICo first")
	}
	if len(sites) == 1 {
		if chosen != "" && chosen != sites[0].ID {
			return "", fmt.Errorf("site_id %q is not a NICo site. NICo has one site:\n%s", chosen, describeNicoSites(sites))
		}
		return sites[0].ID, nil
	}
	for _, s := range sites {
		if s.ID == chosen {
			return chosen, nil
		}
	}
	if chosen == "" {
		return "", fmt.Errorf("NICo has %d sites. Set site_id to this fabric's site:\n%s", len(sites), describeNicoSites(sites))
	}
	return "", fmt.Errorf("site_id %q is not a NICo site. NICo has %d sites:\n%s", chosen, len(sites), describeNicoSites(sites))
}

func describeNicoSites(sites []NicoSite) string {
	lines := make([]string, 0, len(sites))
	for _, s := range sites {
		label := s.ID
		if extra := strings.Join(nonEmpty(s.Name, s.Status), ", "); extra != "" {
			label += " (" + extra + ")"
		}
		lines = append(lines, "- "+label)
	}
	return strings.Join(lines, "\n")
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// resolveNicoMachine finds a machine by ID or serial.
func resolveNicoMachine(machines []NicoMachine, ref string) (string, bool) {
	for _, m := range machines {
		if m.MachineID == ref {
			return m.MachineID, true
		}
	}
	for _, m := range machines {
		if m.Serial != nil && *m.Serial == ref {
			return m.MachineID, true
		}
	}
	return "", false
}

// apply saves the settings. chosenSite is site_id from the configuration, not
// the plan: when it is unset the site is picked again from NICo's list, so a
// site changed outside Terraform (FM stores any siteId it is sent) is fixed.
func (r *NicoConfigResource) apply(ctx context.Context, data *NicoConfigResourceModel, chosenSite string, diags *diag.Diagnostics) {
	fabricName := data.FabricName.ValueString()

	// Verify: check the connection and get NICo's sites.
	test, err := r.client.TestNicoConnection(ctx, fabricName, data.connection(chosenSite))
	if err != nil {
		diags.AddError("Unable to test the NICo connection", err.Error())
		return
	}
	if !test.Success {
		diags.AddError("NICo refused the connection", firstNonEmpty(test.Message, "Could not connect to NICo"))
		return
	}
	sites, d := nicoSitesValue(test.Sites)
	diags.Append(d...)
	data.Sites = sites
	siteID, err := pickNicoSite(test.Sites, chosenSite)
	if err != nil {
		diags.AddAttributeError(path.Root("site_id"), "NICo site not chosen", err.Error())
		return
	}

	if err := r.client.SaveNicoConfig(ctx, fabricName, data.connection(siteID)); err != nil {
		diags.AddError("Unable to save the NICo settings", err.Error())
		return
	}
	data.SiteID = types.StringValue(siteID)
	data.ID = types.StringValue(fabricName)

	r.mapServers(ctx, fabricName, data, diags)
	r.refreshMachines(ctx, fabricName, data, diags)
}

// mapServers maps each server whose machine differs from FM's, one at a time
// (FM rejects a machine still mapped to another server).
func (r *NicoConfigResource) mapServers(ctx context.Context, fabricName string, data *NicoConfigResourceModel, diags *diag.Diagnostics) {
	if data.ServerMachines.IsNull() || data.ServerMachines.IsUnknown() || len(data.ServerMachines.Elements()) == 0 {
		return
	}
	wanted := map[string]string{}
	diags.Append(data.ServerMachines.ElementsAs(ctx, &wanted, false)...)
	if diags.HasError() {
		return
	}

	machines, err := r.client.ListNicoMachines(ctx, fabricName)
	if err != nil {
		diags.AddError("Unable to list NICo machines", err.Error())
		return
	}
	current, err := r.client.ListNicoServerMappings(ctx, fabricName)
	if err != nil {
		diags.AddError("Unable to read the NICo server mappings", err.Error())
		return
	}
	mapped := map[string]string{}
	for _, m := range current {
		if m.MachineID != nil {
			mapped[m.ServerName] = *m.MachineID
		}
	}

	servers := make([]string, 0, len(wanted))
	for s := range wanted {
		servers = append(servers, s)
	}
	sort.Strings(servers)

	resolved := map[string]string{}
	for _, server := range servers {
		id, ok := resolveNicoMachine(machines, strings.TrimSpace(wanted[server]))
		if !ok {
			diags.AddAttributeError(path.Root("server_machines").AtMapKey(server), "Unknown NICo machine",
				fmt.Sprintf("%q is not the ID or serial of a machine in this fabric's NICo site. Machines:\n%s", wanted[server], describeNicoMachines(machines)))
			continue
		}
		resolved[server] = id
	}
	if diags.HasError() {
		return
	}
	for _, server := range servers {
		if mapped[server] == resolved[server] {
			continue
		}
		if err := r.client.MapNicoServer(ctx, fabricName, server, resolved[server]); err != nil {
			diags.AddAttributeError(path.Root("server_machines").AtMapKey(server), "Unable to map server to NICo machine", err.Error())
			return
		}
	}
}

func describeNicoMachines(machines []NicoMachine) string {
	if len(machines) == 0 {
		return "(none)"
	}
	lines := make([]string, 0, len(machines))
	for _, m := range machines {
		parts := []string{m.MachineID}
		if m.Serial != nil && *m.Serial != "" {
			parts = append(parts, "serial "+*m.Serial)
		}
		if m.Status != "" {
			parts = append(parts, m.Status)
		}
		if m.MappedServer != nil && *m.MappedServer != "" {
			parts = append(parts, "mapped to "+*m.MappedServer)
		}
		lines = append(lines, "- "+strings.Join(parts, ", "))
	}
	return strings.Join(lines, "\n")
}

func (r *NicoConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data NicoConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var chosenSite types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("site_id"), &chosenSite)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, knownString(chosenSite), &resp.Diagnostics)
	if resp.Diagnostics.HasError() && data.ID.IsUnknown() {
		return
	}
	// Settings were saved even if a mapping failed: keep them in state.
	data.settleComputed()
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, nicoAppliedSiteKey, appliedSite(data.SiteID))...)
}

func (r *NicoConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data NicoConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var chosenSite types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("site_id"), &chosenSite)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, knownString(chosenSite), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	data.settleComputed()
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, nicoAppliedSiteKey, appliedSite(data.SiteID))...)
}

func (r *NicoConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data NicoConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := data.FabricName.ValueString()

	status, err := r.client.GetNicoConfig(ctx, fabricName)
	if isNicoNvcmNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read the NICo settings", err.Error())
		return
	}
	if !status.Configured || status.Config == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	c := status.Config
	data.APIURL = types.StringValue(c.APIURL)
	data.TokenURL = types.StringValue(c.TokenURL)
	data.ClientID = types.StringValue(c.ClientID)
	data.ProviderOrg = types.StringValue(c.ProviderOrg)
	data.TenantOrg = types.StringValue(c.TenantOrg)
	if c.SiteID != "" {
		data.SiteID = types.StringValue(c.SiteID)
	}
	data.ID = types.StringValue(fabricName)

	if !data.ServerMachines.IsNull() && len(data.ServerMachines.Elements()) > 0 {
		r.readMappings(ctx, fabricName, &data, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	r.refreshMachines(ctx, fabricName, &data, &resp.Diagnostics)
	data.settleComputed()
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// readMappings refreshes the servers in state. A value given as a serial is
// kept while it still names the mapped machine; an unmapped server is dropped,
// so the next plan maps it again.
func (r *NicoConfigResource) readMappings(ctx context.Context, fabricName string, data *NicoConfigResourceModel, diags *diag.Diagnostics) {
	inState := map[string]string{}
	diags.Append(data.ServerMachines.ElementsAs(ctx, &inState, false)...)
	if diags.HasError() {
		return
	}
	current, err := r.client.ListNicoServerMappings(ctx, fabricName)
	if err != nil {
		diags.AddError("Unable to read the NICo server mappings", err.Error())
		return
	}
	mapped := map[string]string{}
	for _, m := range current {
		if m.MachineID != nil && *m.MachineID != "" {
			mapped[m.ServerName] = *m.MachineID
		}
	}
	var machines []NicoMachine
	loaded := false
	out := map[string]string{}
	for server, ref := range inState {
		actual, ok := mapped[server]
		if !ok {
			continue
		}
		if actual == ref {
			out[server] = ref
			continue
		}
		if !loaded {
			machines, err = r.client.ListNicoMachines(ctx, fabricName)
			if err != nil {
				diags.AddError("Unable to list NICo machines", err.Error())
				return
			}
			loaded = true
		}
		if id, ok := resolveNicoMachine(machines, ref); ok && id == actual {
			out[server] = ref
		} else {
			out[server] = actual
		}
	}
	m, d := types.MapValueFrom(ctx, types.StringType, out)
	diags.Append(d...)
	data.ServerMachines = m
}

func (r *NicoConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	// Fabric Manager has no API to remove NICo settings; they go with the fabric.
	resp.Diagnostics.AddWarning("NICo settings left on the fabric",
		"Fabric Manager has no API to remove NICo settings, so they stay on the fabric until the fabric is deleted. The resource was removed from Terraform state.")
}

func (r *NicoConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("fabric_name"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// nicoAppliedSiteKey holds, in private state, the site this resource last
// saved. FM stores any siteId it is sent, so a site changed outside Terraform
// is only seen as a difference from this.
const nicoAppliedSiteKey = "applied_site"

func appliedSite(site types.String) []byte {
	b, _ := json.Marshal(knownString(site))
	return b
}

// ModifyPlan plans an update when site_id is unset and FM's site is no longer
// the one this resource saved, so apply picks the site from NICo again.
func (r *NicoConfigResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var chosen, inState types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("site_id"), &chosen)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("site_id"), &inState)...)
	if resp.Diagnostics.HasError() || !chosen.IsNull() {
		return
	}
	raw, d := req.Private.GetKey(ctx, nicoAppliedSiteKey)
	resp.Diagnostics.Append(d...)
	var applied string
	if len(raw) == 0 || json.Unmarshal(raw, &applied) != nil {
		return // imported: nothing saved by this resource yet
	}
	if applied != knownString(inState) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("site_id"), types.StringUnknown())...)
	}
}

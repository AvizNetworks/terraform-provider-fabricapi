package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &NvcmConfigResource{}
	_ resource.ResourceWithImportState    = &NvcmConfigResource{}
	_ resource.ResourceWithValidateConfig = &NvcmConfigResource{}
)

const (
	nvcmAuthNone   = "NONE"
	nvcmAuthOauth2 = "OAUTH2"
)

func NewNvcmConfigResource() resource.Resource {
	return &NvcmConfigResource{}
}

// NvcmConfigResource saves a fabric's NVIDIA NVCM connection and Nautobot
// location, as the ONES UI's NVCM dialog does: nvcm/connection/test (Verify),
// nvcm/connection (save), then nvcm/config.
type NvcmConfigResource struct {
	client *APIClient
}

type NvcmConfigResourceModel struct {
	FabricName        types.String `tfsdk:"fabric_name"`
	NautobotURL       types.String `tfsdk:"nautobot_url"`
	NautobotToken     types.String `tfsdk:"nautobot_token"`
	WorkflowURL       types.String `tfsdk:"workflow_url"`
	RenderURL         types.String `tfsdk:"render_url"`
	AuthMode          types.String `tfsdk:"auth_mode"`
	TokenURL          types.String `tfsdk:"token_url"`
	ClientID          types.String `tfsdk:"client_id"`
	ClientSecret      types.String `tfsdk:"client_secret"`
	Scope             types.String `tfsdk:"scope"`
	Audience          types.String `tfsdk:"audience"`
	CaCertificates    types.String `tfsdk:"ca_certificates"`
	NautobotLocation  types.String `tfsdk:"nautobot_location"`
	NautobotNamespace types.String `tfsdk:"nautobot_namespace"`
	ID                types.String `tfsdk:"id"`
}

func (r *NvcmConfigResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nvcm_config"
}

func (r *NvcmConfigResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	oauth := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc + " `auth_mode = \"OAUTH2\"` only.", Optional: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Connects a fabric to NVIDIA NVCM, which configures its E-W switches, and sets where its devices go in Nautobot — the ONES UI's NVCM dialog. " +
			"The fabric must be an `NVIDIA SpX RA` fabric with `network_config.ew_config_manager = \"NVCM\"`. " +
			"Each apply checks the connection first (`nvcm/connection/test`) and fails, listing the failed checks, without saving. A check against an NVCM that does not answer can take about 2 minutes. " +
			"Destroying the resource deletes the NVCM connection; Fabric Manager has no API to remove the Nautobot location, which goes with the fabric.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to configure. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"nautobot_url": schema.StringAttribute{MarkdownDescription: "Nautobot URL.", Required: true},
			"nautobot_token": schema.StringAttribute{
				MarkdownDescription: "Nautobot API token. Fabric Manager never returns it, so a change made outside Terraform is not detected.",
				Required:            true,
				Sensitive:           true,
			},
			"workflow_url": schema.StringAttribute{MarkdownDescription: "NVCM workflow service URL.", Required: true},
			"render_url":   schema.StringAttribute{MarkdownDescription: "NVCM render service URL.", Required: true},
			"auth_mode": schema.StringAttribute{
				MarkdownDescription: "NVCM authentication: `NONE` (default, NVCM authentication off) or `OAUTH2` (client credentials; needs `token_url`, `client_id` and `client_secret`).",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(nvcmAuthNone),
				Validators:          []validator.String{stringvalidator.OneOf(nvcmAuthNone, nvcmAuthOauth2)},
			},
			"token_url": oauth("OAuth2 token URL."),
			"client_id": oauth("OAuth2 client ID."),
			"client_secret": schema.StringAttribute{
				MarkdownDescription: "OAuth2 client secret. `auth_mode = \"OAUTH2\"` only. Never returned by Fabric Manager.",
				Optional:            true,
				Sensitive:           true,
			},
			"scope":           oauth("OAuth2 scope."),
			"audience":        oauth("OAuth2 audience."),
			"ca_certificates": schema.StringAttribute{MarkdownDescription: "PEM CA certificates to trust for the NVCM and Nautobot URLs.", Optional: true},
			"nautobot_location": schema.StringAttribute{
				MarkdownDescription: "Nautobot location the fabric's E-W devices are placed in.",
				Required:            true,
			},
			"nautobot_namespace": schema.StringAttribute{
				MarkdownDescription: "Nautobot namespace Fabric Manager uses for the fabric.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The fabric name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *NvcmConfigResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (m NvcmConfigResourceModel) oauthAttrs() map[string]types.String {
	return map[string]types.String{
		"token_url":     m.TokenURL,
		"client_id":     m.ClientID,
		"client_secret": m.ClientSecret,
		"scope":         m.Scope,
		"audience":      m.Audience,
	}
}

func (r *NvcmConfigResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data NvcmConfigResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || data.AuthMode.IsUnknown() {
		return
	}
	mode := nvcmAuthNone
	if !data.AuthMode.IsNull() {
		mode = data.AuthMode.ValueString()
	}
	for name, v := range data.oauthAttrs() {
		set := !v.IsNull() && !v.IsUnknown() && strings.TrimSpace(v.ValueString()) != ""
		if mode == nvcmAuthNone && set {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Setting not used without OAuth2",
				name+" only applies with auth_mode = \"OAUTH2\"; Fabric Manager refuses it with \"NONE\".")
		}
	}
	if mode == nvcmAuthOauth2 {
		for _, name := range []string{"token_url", "client_id", "client_secret"} {
			if v := data.oauthAttrs()[name]; v.IsNull() || (!v.IsUnknown() && strings.TrimSpace(v.ValueString()) == "") {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Missing OAuth2 setting",
					name+" is required with auth_mode = \"OAUTH2\".")
			}
		}
	}
}

// connection builds the body as the UI does: only the fields that apply, blank ones left out.
func (m NvcmConfigResourceModel) connection() NvcmConnection {
	c := NvcmConnection{
		NautobotURL:    knownString(m.NautobotURL),
		NautobotToken:  knownString(m.NautobotToken),
		WorkflowURL:    knownString(m.WorkflowURL),
		RenderURL:      knownString(m.RenderURL),
		AuthMode:       firstNonEmpty(knownString(m.AuthMode), nvcmAuthNone),
		CaCertificates: knownString(m.CaCertificates),
	}
	if c.AuthMode == nvcmAuthOauth2 {
		c.TokenURL = knownString(m.TokenURL)
		c.ClientID = knownString(m.ClientID)
		c.ClientSecret = knownString(m.ClientSecret)
		c.Scope = knownString(m.Scope)
		c.Audience = knownString(m.Audience)
	}
	return c
}

func (r *NvcmConfigResource) apply(ctx context.Context, data *NvcmConfigResourceModel, diags *diag.Diagnostics) {
	fabricName := data.FabricName.ValueString()
	conn := data.connection()

	test, err := r.client.TestNvcmConnection(ctx, fabricName, conn)
	if err != nil {
		diags.AddError("Unable to test the NVCM connection", err.Error())
		return
	}
	if !test.Passed() {
		detail := firstNonEmpty(test.Message, "Could not connect to NVCM")
		if failed := test.FailedChecks(); failed != "" {
			detail += "\nFailed checks:\n" + failed
		}
		diags.AddError("NVCM connection check failed", detail)
		return
	}
	if err := r.client.SaveNvcmConnection(ctx, fabricName, conn); err != nil {
		diags.AddError("Unable to save the NVCM connection", err.Error())
		return
	}
	data.ID = types.StringValue(fabricName)

	location := knownString(data.NautobotLocation)
	stored, err := r.client.GetNvcmSettings(ctx, fabricName)
	if err != nil {
		diags.AddError("Unable to read the NVCM settings", err.Error())
		return
	}
	if stored == nil || stored.NautobotLocation != location {
		if err := r.client.SaveNvcmSettings(ctx, fabricName, NvcmSettings{NautobotLocation: location}); err != nil {
			diags.AddAttributeError(path.Root("nautobot_location"), "Unable to save the NVCM settings", err.Error())
			return
		}
		if stored, err = r.client.GetNvcmSettings(ctx, fabricName); err != nil {
			diags.AddError("Unable to read the NVCM settings", err.Error())
			return
		}
	}
	data.NautobotNamespace = types.StringValue("")
	if stored != nil {
		data.NautobotNamespace = types.StringValue(stored.NautobotNamespace)
	}
}

func (r *NvcmConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data NvcmConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, &resp.Diagnostics)
	if data.ID.IsUnknown() {
		return
	}
	// The connection was saved even if the location failed: keep it in state.
	if data.NautobotNamespace.IsUnknown() {
		data.NautobotNamespace = types.StringValue("")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *NvcmConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data NvcmConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// keepURL keeps the configured URL when FM's differs only by the trailing '/'
// FM drops.
func keepURL(inState types.String, fromAPI string) types.String {
	if strings.TrimRight(knownString(inState), "/") == strings.TrimRight(fromAPI, "/") {
		return inState
	}
	return types.StringValue(fromAPI)
}

func optionalFromAPI(inState types.String, fromAPI *string) types.String {
	if fromAPI == nil || *fromAPI == "" {
		if inState.IsNull() {
			return inState
		}
		return types.StringNull()
	}
	return types.StringValue(*fromAPI)
}

func (r *NvcmConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data NvcmConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := data.FabricName.ValueString()

	conn, err := r.client.GetNvcmConnection(ctx, fabricName)
	if isNicoNvcmNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read the NVCM connection", err.Error())
		return
	}
	if conn == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	data.NautobotURL = keepURL(data.NautobotURL, conn.NautobotURL)
	data.WorkflowURL = keepURL(data.WorkflowURL, conn.WorkflowURL)
	data.RenderURL = keepURL(data.RenderURL, conn.RenderURL)
	data.AuthMode = types.StringValue(firstNonEmpty(conn.AuthMode, nvcmAuthNone))
	if conn.TokenURL != nil && *conn.TokenURL != "" {
		data.TokenURL = keepURL(data.TokenURL, *conn.TokenURL)
	} else {
		data.TokenURL = optionalFromAPI(data.TokenURL, nil)
	}
	data.ClientID = optionalFromAPI(data.ClientID, conn.ClientID)
	data.Scope = optionalFromAPI(data.Scope, conn.Scope)
	data.Audience = optionalFromAPI(data.Audience, conn.Audience)
	if conn.CaCertificates == nil || strings.TrimSpace(*conn.CaCertificates) != strings.TrimSpace(knownString(data.CaCertificates)) {
		data.CaCertificates = optionalFromAPI(data.CaCertificates, conn.CaCertificates)
	}
	data.ID = types.StringValue(fabricName)

	settings, err := r.client.GetNvcmSettings(ctx, fabricName)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read the NVCM settings", err.Error())
		return
	}
	if settings == nil {
		data.NautobotLocation = types.StringValue("")
		data.NautobotNamespace = types.StringValue("")
	} else {
		data.NautobotLocation = types.StringValue(settings.NautobotLocation)
		data.NautobotNamespace = types.StringValue(settings.NautobotNamespace)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *NvcmConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data NvcmConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteNvcmConnection(ctx, data.FabricName.ValueString())
	if err != nil && !isNicoNvcmNotFound(err) {
		resp.Diagnostics.AddError("Unable to delete the NVCM connection", err.Error())
	}
}

func (r *NvcmConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("fabric_name"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

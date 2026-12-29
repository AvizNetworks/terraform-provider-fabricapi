package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &NmxcDomainActionResource{}

func NewNmxcDomainActionResource() resource.Resource {
	return &NmxcDomainActionResource{}
}

// NmxcDomainActionResource is an action-style resource for the two NMX-C
// domain-admin operations that have no CRUD shape: manual reconnect (reset)
// of a DEGRADED domain, and a destructive factory-reset. It runs the chosen
// action on create and again whenever `triggers` changes; destroy only
// forgets it (there is nothing to undo).
type NmxcDomainActionResource struct {
	client *APIClient
}

type NmxcDomainActionResourceModel struct {
	DomainID      types.String `tfsdk:"domain_id"`
	Action        types.String `tfsdk:"action"`
	Triggers      types.Map    `tfsdk:"triggers"`
	Message       types.String `tfsdk:"message"`
	BackupApplied types.String `tfsdk:"backup_applied"`
	ID            types.String `tfsdk:"id"`
}

const (
	nmxcActionReset        = "reset"
	nmxcActionFactoryReset = "factory_reset"
)

func (r *NmxcDomainActionResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nmxc_domain_action"
}

func (r *NmxcDomainActionResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Runs an NMX-C domain-admin action: `reset` (manual reconnect of a DEGRADED domain, `POST /api/nmxc/domains/{id}/reset`) or " +
			"`factory_reset` (**destructive** - deletes every partition on the controller and re-applies Fabric Manager's saved config, `POST /api/nmxc/domains/{id}/factory-reset`). " +
			"Neither endpoint is permission-gated by Fabric Manager (unlike the rest of the NMX-C API), so any caller that can reach the API can run these. " +
			"Action-style resource: runs on create and whenever `triggers` changes; destroy only removes it from state.",
		Attributes: map[string]schema.Attribute{
			"domain_id": schema.StringAttribute{
				MarkdownDescription: "NMX-C domain id to act on (the numeric `domainId` from `fabricapi_nmxc_inventory`, as a string).",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"action": schema.StringAttribute{
				MarkdownDescription: "`reset` or `factory_reset`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(nmxcActionReset, nmxcActionFactoryReset)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"triggers": schema.MapAttribute{
				MarkdownDescription: "Arbitrary values; changing any of them runs the action again.",
				Optional:            true,
				ElementType:         types.StringType,
				PlanModifiers:       []planmodifier.Map{mapplanmodifier.RequiresReplace()},
			},
			"message": schema.StringAttribute{
				MarkdownDescription: "Fabric Manager's result message.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"backup_applied": schema.StringAttribute{
				MarkdownDescription: "`factory_reset` only: the restored static config, as a JSON string (raw proto serialization). Empty for `reset`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *NmxcDomainActionResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *NmxcDomainActionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data NmxcDomainActionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domainID := strings.TrimSpace(data.DomainID.ValueString())
	var (
		result *NmxcDomainActionResult
		err    error
	)
	switch data.Action.ValueString() {
	case nmxcActionReset:
		result, err = r.client.ResetNmxcDomain(ctx, domainID)
	case nmxcActionFactoryReset:
		result, err = r.client.FactoryResetNmxcDomain(ctx, domainID)
	default:
		resp.Diagnostics.AddError("Unknown action", fmt.Sprintf("action must be %q or %q.", nmxcActionReset, nmxcActionFactoryReset))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("NMX-C domain action failed", err.Error())
		return
	}

	data.Message = types.StringValue(result.Message)
	data.BackupApplied = strOrNull(result.BackupApplied)
	data.ID = types.StringValue(fmt.Sprintf("nmxcaction:%s/%s", domainID, data.Action.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *NmxcDomainActionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State.Raw = req.State.Raw
}

func (r *NmxcDomainActionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", "Change `triggers` to run the action again.")
}

func (r *NmxcDomainActionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

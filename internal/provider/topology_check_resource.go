package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &TopologyCheckResource{}

func NewTopologyCheckResource() resource.Resource {
	return &TopologyCheckResource{}
}

// TopologyCheckResource is an action-style resource around the synchronous
// live topology check (POST /fabrics/{fabric}/checkTopology): it re-collects
// LLDP from the fabric's devices and diffs it against the deployed intent,
// in the same HTTP response. It runs on create and again whenever `triggers`
// changes; destroy only forgets it. For a background/async audit instead,
// see fabricapi_topology_audit; the two share one guard per fabric and
// refuse to run concurrently.
type TopologyCheckResource struct {
	client *APIClient
}

type topologyLinkCheckModel struct {
	Device                  types.String `tfsdk:"device"`
	LocalInterface          types.String `tfsdk:"local_interface"`
	RemoteDevice            types.String `tfsdk:"remote_device"`
	RemoteInterface         types.String `tfsdk:"remote_interface"`
	ObservedRemoteDevice    types.String `tfsdk:"observed_remote_device"`
	ObservedRemoteInterface types.String `tfsdk:"observed_remote_interface"`
	Status                  types.String `tfsdk:"status"`
	Message                 types.String `tfsdk:"message"`
}

type TopologyCheckResourceModel struct {
	FabricName      types.String             `tfsdk:"fabric_name"`
	Triggers        types.Map                `tfsdk:"triggers"`
	Valid           types.Bool               `tfsdk:"valid"`
	ValidationError types.String             `tfsdk:"validation_error"`
	Links           []topologyLinkCheckModel `tfsdk:"links"`
	ID              types.String             `tfsdk:"id"`
}

func (r *TopologyCheckResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_topology_check"
}

func (r *TopologyCheckResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Runs a synchronous, on-demand live topology check (`POST /fabrics/{fabric}/checkTopology`): Fabric Manager re-collects LLDP " +
			"from the fabric's devices and diffs it against the deployed intent, in the same HTTP response. " +
			"Refuses with a `CHECK_IN_PROGRESS` error if a check (this one, or the async `fabricapi_topology_audit`) is already running against the same fabric. " +
			"Action-style resource: runs on create and whenever `triggers` changes; destroy only removes it from state.",
		Attributes: map[string]schema.Attribute{
			"fabric_name": schema.StringAttribute{
				MarkdownDescription: "Fabric to check. If unset, uses the provider-level fabric.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"triggers": schema.MapAttribute{
				MarkdownDescription: "Arbitrary values; changing any of them runs the check again.",
				Optional:            true,
				ElementType:         types.StringType,
				PlanModifiers:       []planmodifier.Map{mapplanmodifier.RequiresReplace()},
			},
			"valid": schema.BoolAttribute{
				MarkdownDescription: "Whether the live topology matched the deployed intent. Check this, not just whether the resource applied cleanly: " +
					"a run that failed before any link check executed still applies successfully with `valid = false` and a `validation_error`.",
				Computed: true,
			},
			"validation_error": schema.StringAttribute{
				MarkdownDescription: "Set when the check failed before any link could be verified (e.g. SSH/LLDP collection error).",
				Computed:            true,
			},
			"links": schema.ListNestedAttribute{
				MarkdownDescription: "Per-link results.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"device":                    computedString("Local device."),
						"local_interface":           computedString("Local interface."),
						"remote_device":             computedString("Remote device per the deployed intent."),
						"remote_interface":          computedString("Remote interface per the deployed intent."),
						"observed_remote_device":    computedString("Remote device actually observed via LLDP."),
						"observed_remote_interface": computedString("Remote interface actually observed via LLDP."),
						"status": schema.StringAttribute{
							MarkdownDescription: "`PASS`, `MISSING_LINK`, `MISMATCH`, `UNVERIFIABLE`, `UNEXPECTED_LINK`, `SKIPPED`, or `VALIDATION_ERROR`.",
							Computed:            true,
						},
						"message": computedString("Detail, if any."),
					},
				},
			},
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *TopologyCheckResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *TopologyCheckResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data TopologyCheckResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fabricName := resolveFabricName(r.client.Fabric, data.FabricName)
	if strings.TrimSpace(fabricName) == "" {
		resp.Diagnostics.AddError("Missing fabric", "Set `fabric_name` on this resource or `fabric` on the provider.")
		return
	}

	result, err := r.client.CheckTopology(ctx, fabricName)
	if err != nil {
		resp.Diagnostics.AddError("Topology check failed", err.Error())
		return
	}

	data.FabricName = types.StringValue(fabricName)
	data.Valid = types.BoolValue(result.Valid)
	data.ValidationError = strOrNull(result.ValidationError)
	data.Links = make([]topologyLinkCheckModel, 0, len(result.Links))
	for _, l := range result.Links {
		data.Links = append(data.Links, topologyLinkCheckModel{
			Device:                  types.StringValue(l.Device),
			LocalInterface:          types.StringValue(l.LocalInterface),
			RemoteDevice:            types.StringValue(l.RemoteDevice),
			RemoteInterface:         types.StringValue(l.RemoteInterface),
			ObservedRemoteDevice:    types.StringValue(l.ObservedRemoteDevice),
			ObservedRemoteInterface: types.StringValue(l.ObservedRemoteInterface),
			Status:                  types.StringValue(l.Status),
			Message:                 strOrNull(l.Message),
		})
	}
	data.ID = types.StringValue(fmt.Sprintf("topologycheck:%s", fabricName))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *TopologyCheckResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State.Raw = req.State.Raw
}

func (r *TopologyCheckResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", "Change `triggers` to run the check again.")
}

func (r *TopologyCheckResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

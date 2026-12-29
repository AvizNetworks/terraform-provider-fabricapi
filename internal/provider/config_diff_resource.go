package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &ConfigDiffResource{}

func NewConfigDiffResource() resource.Resource {
	return &ConfigDiffResource{}
}

// ConfigDiffResource is an action-style resource around POST
// /getConfigDiff: it live-SSHes into a device and diffs its running config
// against what Fabric Manager orchestrated. Despite the GET-sounding API
// name this is NOT read-only - FM disables the device's telemetry before
// connecting and resumes it after, so each run has a brief real side effect
// on the device. Runs on create and again whenever `triggers` changes;
// destroy only forgets it.
type ConfigDiffResource struct {
	client *APIClient
}

type ConfigDiffResourceModel struct {
	IP                 types.String `tfsdk:"ip"`
	Triggers           types.Map    `tfsdk:"triggers"`
	OrchestratedConfig types.String `tfsdk:"orchestrated_config"`
	CurrentConfig      types.String `tfsdk:"current_config"`
	ID                 types.String `tfsdk:"id"`
}

func (r *ConfigDiffResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_config_diff"
}

func (r *ConfigDiffResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Diffs a device's live running config against what Fabric Manager orchestrated for it (`POST /getConfigDiff`). " +
			"**Not read-only**: Fabric Manager disables the device's telemetry before connecting over SSH and resumes it afterward, so every run " +
			"has a brief real side effect on the device. Action-style resource: runs on create and whenever `triggers` changes; destroy only removes it from state.",
		Attributes: map[string]schema.Attribute{
			"ip": schema.StringAttribute{
				MarkdownDescription: "Device IP to diff.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"triggers": schema.MapAttribute{
				MarkdownDescription: "Arbitrary values; changing any of them runs the diff again.",
				Optional:            true,
				ElementType:         types.StringType,
				PlanModifiers:       []planmodifier.Map{mapplanmodifier.RequiresReplace()},
			},
			"orchestrated_config": schema.StringAttribute{
				MarkdownDescription: "The config Fabric Manager believes it pushed to this device.",
				Computed:            true,
			},
			"current_config": schema.StringAttribute{
				MarkdownDescription: "The device's actual running config, read live over SSH.",
				Computed:            true,
			},
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *ConfigDiffResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *ConfigDiffResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ConfigDiffResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ip := data.IP.ValueString()
	result, err := r.client.GetConfigDiff(ctx, ip)
	if err != nil {
		resp.Diagnostics.AddError("Config diff failed", err.Error())
		return
	}

	data.OrchestratedConfig = types.StringValue(result.OrchestratedConfig)
	data.CurrentConfig = types.StringValue(result.CurrentConfig)
	data.ID = types.StringValue(fmt.Sprintf("configdiff:%s", ip))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ConfigDiffResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State.Raw = req.State.Raw
}

func (r *ConfigDiffResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", "Change `triggers` to run the diff again.")
}

func (r *ConfigDiffResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

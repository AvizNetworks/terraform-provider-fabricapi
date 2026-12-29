package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ======================================================= day1 config status ===

var _ datasource.DataSource = &Day1ConfigStatusDataSource{}

func NewDay1ConfigStatusDataSource() datasource.DataSource {
	return &Day1ConfigStatusDataSource{}
}

type Day1ConfigStatusDataSource struct {
	client *APIClient
}

type day1ConfigStatusRowDS struct {
	Hostname             types.String `tfsdk:"hostname"`
	IP                   types.String `tfsdk:"ip"`
	ConfigStatus         types.String `tfsdk:"config_status"`
	VerificationStatus   types.String `tfsdk:"verification_status"`
	ConfigLogs           types.String `tfsdk:"config_logs"`
	VerificationLogs     types.String `tfsdk:"verification_logs"`
	LastOrchestrated     types.String `tfsdk:"last_orchestrated"`
	LastBackup           types.String `tfsdk:"last_backup"`
}

type Day1ConfigStatusDataSourceModel struct {
	IntentName           types.String             `tfsdk:"intent_name"`
	IsOrchestrationOver  types.Bool               `tfsdk:"is_orchestration_over"`
	Devices              []day1ConfigStatusRowDS  `tfsdk:"devices"`
	ID                   types.String             `tfsdk:"id"`
}

func (d *Day1ConfigStatusDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_day1_config_status"
}

func (d *Day1ConfigStatusDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads per-device Day-1 orchestration/verification status for an intent (`GET /getDay1ConfigStatus?intentName=...`). " +
			"`config_status`/`verification_status` are Fabric Manager's literal `\"0\"`/`\"1\"` strings, not booleans. " +
			"If the intent doesn't exist (not yet uploaded, or orchestration hasn't started), `devices` is empty and `is_orchestration_over` is `false`.",
		Attributes: map[string]schema.Attribute{
			"intent_name": requiredDSString("Intent to check."),
			"is_orchestration_over": schema.BoolAttribute{
				MarkdownDescription: "`false` when the intent has no orchestration status yet (not uploaded, or not started). Not meaningful once `devices` is non-empty.",
				Computed:            true,
			},
			"devices": schema.ListNestedAttribute{
				MarkdownDescription: "Per-device status rows.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"hostname":             computedString("Device hostname, if known."),
						"ip":                   computedString("Device IP."),
						"config_status":         computedString("`\"0\"` or `\"1\"`: whether config push succeeded."),
						"verification_status":   computedString("`\"0\"` or `\"1\"`: whether post-push verification succeeded."),
						"config_logs":           computedString("Config push log."),
						"verification_logs":     computedString("Verification log."),
						"last_orchestrated":     computedString("Timestamp of the last orchestration, or `Not Orchestrated Yet`."),
						"last_backup":           computedString("Timestamp of the last config backup, or `Not Backed Up Yet`."),
					},
				},
			},
			"id": computedString("The intent name."),
		},
	}
}

func (d *Day1ConfigStatusDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*APIClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type", fmt.Sprintf("Expected *APIClient, got: %T", req.ProviderData))
		return
	}
	d.client = client
}

func (d *Day1ConfigStatusDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data Day1ConfigStatusDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	intentName := data.IntentName.ValueString()
	rows, err := d.client.GetDay1ConfigStatus(ctx, intentName)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Day-1 config status", err.Error())
		return
	}

	data.IsOrchestrationOver = types.BoolValue(false)
	data.Devices = make([]day1ConfigStatusRowDS, 0, len(rows))
	for _, row := range rows {
		if row.IsOrchestrationOver != nil {
			data.IsOrchestrationOver = types.BoolValue(*row.IsOrchestrationOver)
			continue
		}
		data.Devices = append(data.Devices, day1ConfigStatusRowDS{
			Hostname:           strOrNull(row.Hostname),
			IP:                 types.StringValue(row.IP),
			ConfigStatus:       types.StringValue(row.ConfigStatus),
			VerificationStatus: types.StringValue(row.VerificationStatus),
			ConfigLogs:         types.StringValue(row.ConfigLogs),
			VerificationLogs:   types.StringValue(row.VerificationLogs),
			LastOrchestrated:   types.StringValue(row.LastOrchestrated),
			LastBackup:         types.StringValue(row.LastBackup),
		})
	}
	if len(data.Devices) > 0 {
		data.IsOrchestrationOver = types.BoolValue(true)
	}
	data.ID = types.StringValue(intentName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// =========================================================== intent validation ===

var _ datasource.DataSource = &IntentValidationDataSource{}

func NewIntentValidationDataSource() datasource.DataSource {
	return &IntentValidationDataSource{}
}

type IntentValidationDataSource struct {
	client *APIClient
}

type IntentValidationDataSourceModel struct {
	IntentName types.String `tfsdk:"intent_name"`
	Valid      types.Bool   `tfsdk:"valid"`
	Logs       types.String `tfsdk:"logs"`
	ID         types.String `tfsdk:"id"`
}

func (d *IntentValidationDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_intent_validation"
}

func (d *IntentValidationDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads whether an intent's last derivation succeeded (`GET /getIntentValidation?intentName=...`). " +
			"Note: Fabric Manager reports a false-positive `valid = true` while a just-uploaded intent is still being parsed in the background - " +
			"re-check after giving it a moment if you just uploaded a new intent.",
		Attributes: map[string]schema.Attribute{
			"intent_name": requiredDSString("Intent to check."),
			"valid": schema.BoolAttribute{
				MarkdownDescription: "Whether the intent's last derivation produced no errors.",
				Computed:            true,
			},
			"logs":  computedString("Derivation log/error detail."),
			"id":    computedString("The intent name."),
		},
	}
}

func (d *IntentValidationDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*APIClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type", fmt.Sprintf("Expected *APIClient, got: %T", req.ProviderData))
		return
	}
	d.client = client
}

func (d *IntentValidationDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data IntentValidationDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	intentName := data.IntentName.ValueString()
	result, err := d.client.GetIntentValidation(ctx, intentName)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read intent validation", err.Error())
		return
	}
	data.Valid = types.BoolValue(result.Status)
	data.Logs = types.StringValue(result.Logs)
	data.ID = types.StringValue(intentName)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// ===================================================== intent derivation logs ===

var _ datasource.DataSource = &IntentDerivationLogsDataSource{}

func NewIntentDerivationLogsDataSource() datasource.DataSource {
	return &IntentDerivationLogsDataSource{}
}

type IntentDerivationLogsDataSource struct {
	client *APIClient
}

type IntentDerivationLogsDataSourceModel struct {
	Device             types.String `tfsdk:"device"`
	Found              types.Bool   `tfsdk:"found"`
	OrchestratedConfig types.String `tfsdk:"orchestrated_config"`
	DerivedConfig      types.String `tfsdk:"derived_config"`
	ID                 types.String `tfsdk:"id"`
}

func (d *IntentDerivationLogsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_intent_derivation_logs"
}

func (d *IntentDerivationLogsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the raw intent-derivation log for one device (`GET /getIntentDerivationLogs?device=<ip>`). " +
			"`derived_config` is only populated for leaf/ToR devices. Unlike its sibling intent/config-drift endpoints, " +
			"Fabric Manager does not gate this one behind any permission.",
		Attributes: map[string]schema.Attribute{
			"device": requiredDSString("Device IP to look up."),
			"found": schema.BoolAttribute{
				MarkdownDescription: "Whether Fabric Manager has devicefacts for this IP yet.",
				Computed:            true,
			},
			"orchestrated_config": computedString("The orchestrated config FM derived for this device."),
			"derived_config":      computedString("The device's own derived config (leaf/ToR only; empty otherwise)."),
			"id":                  computedString("The device IP."),
		},
	}
}

func (d *IntentDerivationLogsDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*APIClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type", fmt.Sprintf("Expected *APIClient, got: %T", req.ProviderData))
		return
	}
	d.client = client
}

func (d *IntentDerivationLogsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data IntentDerivationLogsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	device := data.Device.ValueString()
	log, err := d.client.GetIntentDerivationLogs(ctx, device)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read intent derivation logs", err.Error())
		return
	}
	if log == nil {
		data.Found = types.BoolValue(false)
		data.OrchestratedConfig = types.StringValue("")
		data.DerivedConfig = types.StringValue("")
	} else {
		data.Found = types.BoolValue(true)
		data.OrchestratedConfig = types.StringValue(log.OrchestratedConfig)
		data.DerivedConfig = types.StringValue(log.DerivedConfig)
	}
	data.ID = types.StringValue(device)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

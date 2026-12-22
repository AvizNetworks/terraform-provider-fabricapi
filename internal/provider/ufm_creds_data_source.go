package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &UfmCredsValidateDataSource{}

func NewUfmCredsValidateDataSource() datasource.DataSource {
	return &UfmCredsValidateDataSource{}
}

// UfmCredsValidateDataSource checks arbitrary UFM connection details (POST
// /ValidateUfmCreds) without needing an existing fabric - the Day-0 check
// done before a UFM URL/username/password is saved onto a fabric at all.
type UfmCredsValidateDataSource struct {
	client *APIClient
}

type UfmCredsValidateDataSourceModel struct {
	UfmUrl   types.String `tfsdk:"ufm_url"`
	Username types.String `tfsdk:"username"`
	Password types.String `tfsdk:"password"`
	Valid    types.Bool   `tfsdk:"valid"`
	Message  types.String `tfsdk:"message"`
	ID       types.String `tfsdk:"id"`
}

func (d *UfmCredsValidateDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ufm_creds_validate"
}

func (d *UfmCredsValidateDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Checks UFM connection details against the live UFM controller (`POST /ValidateUfmCreds`), independent of any stored fabric. " +
			"A failed credential check is still a successful read (`valid = false`); only a malformed request (empty field) fails the data source itself. " +
			"Re-run on every plan/apply - use to gate a `fabricapi_fabric` apply on working UFM credentials before Fabric Manager tries to use them.",
		Attributes: map[string]schema.Attribute{
			"ufm_url": schema.StringAttribute{
				MarkdownDescription: "UFM controller URL, e.g. `https://ufm-host:443`.",
				Required:            true,
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "UFM username.",
				Required:            true,
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "UFM password. Sent once per read and never stored by Fabric Manager through this endpoint.",
				Required:            true,
				Sensitive:           true,
			},
			"valid": schema.BoolAttribute{
				MarkdownDescription: "Whether Fabric Manager could authenticate to UFM with these credentials.",
				Computed:            true,
			},
			"message": schema.StringAttribute{
				MarkdownDescription: "Fabric Manager's human-readable result, e.g. `SUCCESS - UFM credentials are valid and connectable.`",
				Computed:            true,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "Data source identifier (the UFM URL).",
				Computed:            true,
			},
		},
	}
}

func (d *UfmCredsValidateDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *UfmCredsValidateDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state UfmCredsValidateDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ufmURL := state.UfmUrl.ValueString()
	result, err := d.client.ValidateUfmCreds(ctx, ufmURL, state.Username.ValueString(), state.Password.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to validate UFM credentials", err.Error())
		return
	}

	state.Valid = types.BoolValue(result.Valid)
	state.Message = types.StringValue(result.Message)
	state.ID = types.StringValue(strings.TrimSpace(ufmURL))

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

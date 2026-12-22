package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"gopkg.in/yaml.v3"
)

// Checks fabricapi_fabric_deploy runs before uploading anything, matching the
// ONES UI's Deploy page, which keeps Deploy disabled until NICo and NVCM are
// "Completed", plus the gateway token the UI leaves to a manual YAML edit.

const gatewayTokenPlaceholder = "REPLACE_WITH_GATEWAY_API_TOKEN"

// FabricDetails is the part of a GET /api/config/fabrics entry the deploy needs.
type FabricDetails struct {
	Name            string `json:"name"`
	Status          string `json:"status"`
	NicoEnabled     *bool  `json:"nicoEnabled"`
	EwConfigManager string `json:"ewConfigManager"`
}

// GetFabricDetails finds the fabric in the ONES fabric list. It returns nil
// when the fabric is not listed.
func (c *APIClient) GetFabricDetails(ctx context.Context, name string) (*FabricDetails, error) {
	respBody, status, err := c.doConfigRequest(ctx, http.MethodGet, "/api/config/fabrics", nil)
	if err != nil {
		return nil, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("API returned %d: %s", status, apiErrorBody(respBody))
	}
	var list []FabricDetails
	if err := json.Unmarshal(respBody, &list); err != nil {
		var wrapped struct {
			Data []FabricDetails `json:"data"`
		}
		if err2 := json.Unmarshal(respBody, &wrapped); err2 != nil {
			return nil, fmt.Errorf("unexpected fabric list: %w", err)
		}
		list = wrapped.Data
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, nil
}

// isGatewayHostname matches the UI's isGatewayDevice.
func isGatewayHostname(hostname string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(hostname)), "gateway-")
}

// isGpuServerHostname matches the UI's GPU servers for NICo: host-like names
// that are not DPUs.
func isGpuServerHostname(hostname string) bool {
	h := strings.ToLower(hostname)
	if strings.Contains(h, "dpu") {
		return false
	}
	for _, s := range []string{"hgx", "host", "rack", "node", "rtx"} {
		if strings.Contains(h, s) {
			return true
		}
	}
	return false
}

// yamlTier lists the device mappings of one Connectivity tier (e.g. "Host").
func yamlTier(doc *yaml.Node, tier string) []*yaml.Node {
	if doc == nil || len(doc.Content) == 0 {
		return nil
	}
	seq := findMappingValue(findMappingValue(doc.Content[0], "Connectivity"), tier)
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	var out []*yaml.Node
	for _, n := range seq.Content {
		if n.Kind == yaml.MappingNode {
			out = append(out, n)
		}
	}
	return out
}

func yamlDeviceName(n *yaml.Node) string {
	if v := findMappingValue(n, "switchName"); v != nil {
		return v.Value
	}
	if v := findMappingValue(n, "hostName"); v != nil {
		return v.Value
	}
	return ""
}

// gpuServersInYAML lists the GPU servers NICo must map, from the Host tier.
func gpuServersInYAML(doc *yaml.Node) []string {
	var out []string
	for _, n := range yamlTier(doc, "Host") {
		if name := yamlDeviceName(n); isGpuServerHostname(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// FabricDeployGatewayModel is the deploy's optional gateway block.
type FabricDeployGatewayModel struct {
	APIToken       types.String `tfsdk:"api_token"`
	ManagementPort types.Int64  `tfsdk:"management_port"`
	TLSVerify      types.Bool   `tfsdk:"tls_verify"`
}

func setTypedScalar(node *yaml.Node, tag, value string) {
	if node == nil {
		return
	}
	node.Kind = yaml.ScalarNode
	node.Tag = tag
	node.Style = 0
	node.Value = value
}

// setOrAddKey sets key in a mapping, adding it when missing.
func setOrAddKey(mapping *yaml.Node, key, tag, value string) {
	if v := findMappingValue(mapping, key); v != nil {
		setTypedScalar(v, tag, value)
		return
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
}

// injectGatewaySettings sets how ONES logs in to each gateway — the UI's
// "Modify YAML" step. With gateway.api_token the gateway gets that token;
// otherwise, unless the YAML already holds a real token, it gets the username
// and password of its row in `devices`
// (Credentials user/password, as in a working hand-edited gateway YAML), in
// place of the generated placeholder token. Port and TLS are set when given.
func injectGatewaySettings(doc *yaml.Node, gw *FabricDeployGatewayModel, devices []FabricDeviceInput) {
	byName := map[string]FabricDeviceInput{}
	for _, d := range devices {
		byName[strings.ToLower(strings.TrimSpace(d.Hostname))] = d
	}
	token := ""
	if gw != nil {
		token = knownString(gw.APIToken)
	}
	for _, n := range yamlTier(doc, "Gateway") {
		creds := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		existing := findMappingValue(findMappingValue(n, "Credentials"), "apiToken")
		hasRealToken := existing != nil && strings.TrimSpace(existing.Value) != "" && existing.Value != gatewayTokenPlaceholder
		switch d, ok := byName[strings.ToLower(yamlDeviceName(n))]; {
		case token != "":
			setOrAddKey(creds, "apiToken", "!!str", token)
		case hasRealToken:
			creds = nil // a custom_yaml already edited with a token
		case ok && strings.TrimSpace(d.Username) != "":
			setOrAddKey(creds, "user", "!!str", d.Username)
			setOrAddKey(creds, "password", "!!str", d.Password)
		default:
			creds = nil // leave the YAML's own credentials
		}
		if creds != nil {
			if old := findMappingValue(n, "Credentials"); old != nil {
				*old = *creds
			} else {
				n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "Credentials"}, creds)
			}
		}
		if gw == nil {
			continue
		}
		if !gw.ManagementPort.IsNull() && !gw.ManagementPort.IsUnknown() {
			setOrAddKey(n, "managementPort", "!!int", strconv.FormatInt(gw.ManagementPort.ValueInt64(), 10))
		}
		if !gw.TLSVerify.IsNull() && !gw.TLSVerify.IsUnknown() {
			setOrAddKey(n, "tlsVerify", "!!bool", strconv.FormatBool(gw.TLSVerify.ValueBool()))
		}
	}
}

// gatewaysWithoutLogin lists gateways ONES could not log in to: neither a
// real API token nor a username and password.
func gatewaysWithoutLogin(doc *yaml.Node) []string {
	var out []string
	for _, n := range yamlTier(doc, "Gateway") {
		creds := findMappingValue(n, "Credentials")
		value := func(k string) string {
			if v := findMappingValue(creds, k); v != nil {
				return strings.TrimSpace(v.Value)
			}
			return ""
		}
		hasToken := value("apiToken") != "" && value("apiToken") != gatewayTokenPlaceholder
		hasUser := value("user") != "" && value("password") != ""
		if !hasToken && !hasUser {
			out = append(out, yamlDeviceName(n))
		}
	}
	return out
}

// deployPreflight runs the UI's Deploy-page gates. doc is the YAML that will be
// deployed (fetched or custom_yaml), before the gateway settings are applied.
// It returns every problem found, so one apply shows them all.
func (r *FabricDeployResource) deployPreflight(ctx context.Context, fabricName string, doc *yaml.Node, devices []FabricDeviceInput, gw *FabricDeployGatewayModel) ([]string, []string, error) {
	var problems, warnings []string

	details, err := r.client.GetFabricDetails(ctx, fabricName)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to read fabric %q: %w", fabricName, err)
	}
	if details == nil {
		return nil, nil, fmt.Errorf("fabric %q was not found in ONES", fabricName)
	}

	if details.NicoEnabled != nil && *details.NicoEnabled {
		problems = append(problems, r.nicoDeployProblems(ctx, fabricName, gpuServersInYAML(doc))...)
	}
	if strings.EqualFold(details.EwConfigManager, ewConfigManagerNvcm) {
		problems = append(problems, r.nvcmDeployProblems(ctx, fabricName)...)
	}

	gateways := yamlTier(doc, "Gateway")
	switch {
	case len(gateways) == 0 && gw != nil:
		warnings = append(warnings, "`gateway` is set, but this fabric has no gateway (create it with network_config.gateway = true); it was ignored.")
	case len(gateways) > 0:
		listed := map[string]bool{}
		for _, d := range devices {
			listed[strings.ToLower(strings.TrimSpace(d.Hostname))] = true
		}
		for _, n := range gateways {
			if name := yamlDeviceName(n); !listed[strings.ToLower(name)] {
				problems = append(problems, fmt.Sprintf("Gateway %s is not in `devices`: add it with its management IP and its username and password (ONES logs in to the gateway with them, unless `gateway.api_token` is set).", name))
			}
		}
	}
	return problems, warnings, nil
}

func (r *FabricDeployResource) nicoDeployProblems(ctx context.Context, fabricName string, gpuServers []string) []string {
	status, err := r.client.GetNicoConfig(ctx, fabricName)
	if err != nil {
		return []string{fmt.Sprintf("NICo: unable to read its settings: %s", err)}
	}
	if !status.Configured || status.Config == nil {
		return []string{"NICo is not set up: this fabric has NICo enabled, but no NICo settings are saved. Add a fabricapi_nico_config for it (deploy after it, e.g. with depends_on)."}
	}
	mappings, err := r.client.ListNicoServerMappings(ctx, fabricName)
	if err != nil {
		return []string{fmt.Sprintf("NICo: unable to read the server mappings: %s", err)}
	}
	mapped := map[string]bool{}
	for _, m := range mappings {
		if m.MachineID != nil && *m.MachineID != "" {
			mapped[m.ServerName] = true
		}
	}
	var unmapped []string
	for _, s := range gpuServers {
		if !mapped[s] {
			unmapped = append(unmapped, s)
		}
	}
	if len(unmapped) > 0 {
		return []string{fmt.Sprintf("NICo is not set up: every GPU server must be mapped to a NICo machine. Not mapped: %s. Add them to fabricapi_nico_config.server_machines.", strings.Join(unmapped, ", "))}
	}
	return nil
}

func (r *FabricDeployResource) nvcmDeployProblems(ctx context.Context, fabricName string) []string {
	var problems []string
	conn, err := r.client.GetNvcmConnection(ctx, fabricName)
	switch {
	case err != nil && !isNicoNvcmNotFound(err):
		problems = append(problems, fmt.Sprintf("NVCM: unable to read its connection: %s", err))
	case conn == nil:
		problems = append(problems, "NVCM is not set up: this fabric's E-W switches are configured by NVCM, but no NVCM connection is saved. Add a fabricapi_nvcm_config for it (deploy after it, e.g. with depends_on).")
	}
	settings, err := r.client.GetNvcmSettings(ctx, fabricName)
	switch {
	case err != nil && !isNicoNvcmNotFound(err):
		problems = append(problems, fmt.Sprintf("NVCM: unable to read its settings: %s", err))
	case settings == nil || strings.TrimSpace(settings.NautobotLocation) == "":
		problems = append(problems, "NVCM is not set up: no Nautobot location is saved. Set fabricapi_nvcm_config.nautobot_location.")
	}
	return problems
}

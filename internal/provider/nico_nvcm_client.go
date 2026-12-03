package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// NICo and NVCM settings of a fabric. The ONES apiserver relays these calls
// unchanged to the FM instance that owns the fabric
// ({config_endpoint}/api/config/fabrics/{fabric}/nico/... and .../nvcm/...),
// the same calls the ONES UI's NICo and NVCM dialogs make.

// NicoConnection is the body of nico/test and nico/config (PUT). An empty
// ClientSecret keeps the stored one; an empty SiteID keeps the stored site.
type NicoConnection struct {
	Enabled      bool   `json:"enabled"`
	APIURL       string `json:"apiUrl"`
	TokenURL     string `json:"tokenUrl"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	ProviderOrg  string `json:"providerOrg"`
	TenantOrg    string `json:"tenantOrg"`
	SiteID       string `json:"siteId,omitempty"`
}

// NicoSite is a NICo site, as the connection test lists them.
type NicoSite struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// NicoTestResult is the nico/test answer. A 200 can still carry Success false.
type NicoTestResult struct {
	Success bool       `json:"success"`
	Message string     `json:"message"`
	Sites   []NicoSite `json:"sites"`
}

// NicoStoredConfig is the connection as FM returns it, never with the secret.
type NicoStoredConfig struct {
	Enabled                bool   `json:"enabled"`
	APIURL                 string `json:"apiUrl"`
	TokenURL               string `json:"tokenUrl"`
	ClientID               string `json:"clientId"`
	ProviderOrg            string `json:"providerOrg"`
	TenantOrg              string `json:"tenantOrg"`
	SiteID                 string `json:"siteId"`
	ClientSecretConfigured bool   `json:"clientSecretConfigured"`
}

// NicoConfigStatus is the nico/config (GET) answer.
type NicoConfigStatus struct {
	Configured bool              `json:"configured"`
	Config     *NicoStoredConfig `json:"config"`
}

// NicoMachine is a NICo machine of the fabric's site.
type NicoMachine struct {
	MachineID    string  `json:"machineId"`
	Status       string  `json:"status"`
	HasDpu       bool    `json:"hasDpu"`
	Serial       *string `json:"serial"`
	MappedServer *string `json:"mappedServer"`
}

// NicoServerMapping is which NICo machine a GPU server is mapped to.
type NicoServerMapping struct {
	ServerName string  `json:"serverName"`
	MachineID  *string `json:"machineId"`
}

// NvcmConnection is the body of nvcm/connection/test and nvcm/connection (PUT).
// FM refuses unknown fields and the OAuth2 fields with auth mode NONE, so blank
// fields are left out; a left-out secret keeps the stored one.
type NvcmConnection struct {
	NautobotURL    string `json:"nautobotUrl"`
	NautobotToken  string `json:"nautobotToken,omitempty"`
	WorkflowURL    string `json:"workflowUrl"`
	RenderURL      string `json:"renderUrl"`
	AuthMode       string `json:"authMode"`
	TokenURL       string `json:"tokenUrl,omitempty"`
	ClientID       string `json:"clientId,omitempty"`
	ClientSecret   string `json:"clientSecret,omitempty"`
	Scope          string `json:"scope,omitempty"`
	Audience       string `json:"audience,omitempty"`
	CaCertificates string `json:"caCertificates,omitempty"`
}

// NvcmStoredConnection is the connection as FM returns it, never with secrets.
type NvcmStoredConnection struct {
	NautobotURL    string  `json:"nautobotUrl"`
	WorkflowURL    string  `json:"workflowUrl"`
	RenderURL      string  `json:"renderUrl"`
	AuthMode       string  `json:"authMode"`
	TokenURL       *string `json:"tokenUrl"`
	ClientID       *string `json:"clientId"`
	Scope          *string `json:"scope"`
	Audience       *string `json:"audience"`
	CaCertificates *string `json:"caCertificates"`
}

// NvcmSettings is the fabric's NVCM settings (nvcm/config).
type NvcmSettings struct {
	NautobotLocation  string `json:"nautobotLocation"`
	NautobotNamespace string `json:"nautobotNamespace,omitempty"`
}

// NvcmCheck is one check of an NVCM connection test.
type NvcmCheck struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"` // PASSED, FAILED or SKIPPED
	Message string `json:"message"`
}

// nvcmEnvelope is FM's NVCM answer: { status, message, data }. "Not set yet"
// comes as status "error" with an error code and no data.
type nvcmEnvelope struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (e nvcmEnvelope) checks() []NvcmCheck {
	var d struct {
		Checks []NvcmCheck `json:"checks"`
	}
	_ = json.Unmarshal(e.Data, &d)
	return d.Checks
}

// NvcmTestResult is the nvcm/connection/test answer. Failed checks still come
// as 200, so Passed reads the checks too.
type NvcmTestResult struct {
	Status  string
	Message string
	Checks  []NvcmCheck
}

func (r NvcmTestResult) Passed() bool {
	if r.Status != "success" {
		return false
	}
	for _, c := range r.Checks {
		if c.Status == "FAILED" {
			return false
		}
	}
	return true
}

// FailedChecks lists the failed checks, one per line.
func (r NvcmTestResult) FailedChecks() string {
	var lines []string
	for _, c := range r.Checks {
		if c.Status == "FAILED" {
			lines = append(lines, fmt.Sprintf("- %s: %s", firstNonEmpty(c.Name, c.ID), c.Message))
		}
	}
	return strings.Join(lines, "\n")
}

func nicoNvcmPath(fabricName, p string) string {
	return "/api/config/fabrics/" + url.PathEscape(fabricName) + "/" + p
}

// nicoNvcmRequest makes the call and decodes a 2xx answer into out (if set).
func (c *APIClient) nicoNvcmRequest(ctx context.Context, method, fabricName, p string, body, out any) error {
	respBody, status, err := c.doConfigRequest(ctx, method, nicoNvcmPath(fabricName, p), body)
	if err != nil {
		return err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nicoNvcmError(status, respBody)
	}
	if out == nil || len(strings.TrimSpace(string(respBody))) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("unexpected response from %s %s: %w (body: %s)", method, p, err, apiErrorBody(respBody))
	}
	return nil
}

// NicoNvcmAPIError is a non-2xx answer, with FM's error code when it sent one
// (e.g. NVCM_CONFIG_LOCKED, NVCM_CONNECTION_CHECK_FAILED).
type NicoNvcmAPIError struct {
	Status  int
	Code    string
	Message string
	Checks  []NvcmCheck
	Body    string
}

func (e *NicoNvcmAPIError) Error() string {
	msg := fmt.Sprintf("API returned %d", e.Status)
	if e.Code != "" {
		msg += " " + e.Code
	}
	switch {
	case e.Message != "":
		msg += ": " + e.Message
	case e.Body != "":
		msg += ": " + e.Body
	}
	if failed := (NvcmTestResult{Status: "error", Checks: e.Checks}).FailedChecks(); failed != "" {
		msg += "\nFailed checks:\n" + failed
	}
	return msg
}

func nicoNvcmError(status int, body []byte) error {
	e := &NicoNvcmAPIError{Status: status, Body: apiErrorBody(body)}
	var env struct {
		nvcmEnvelope
		Success *bool `json:"success"`
	}
	if json.Unmarshal(body, &env) == nil {
		e.Message = env.Message
		if env.Error != nil {
			e.Code = env.Error.Code
			if env.Error.Message != "" {
				e.Message = env.Error.Message
			}
		}
		e.Checks = env.checks()
	}
	return e
}

// isNicoNvcmNotFound reports a 404 (the fabric or its settings are gone).
func isNicoNvcmNotFound(err error) bool {
	apiErr, ok := err.(*NicoNvcmAPIError)
	return ok && apiErr.Status == http.StatusNotFound
}

// TestNicoConnection checks the credentials and org access without saving,
// and lists NICo's sites.
func (c *APIClient) TestNicoConnection(ctx context.Context, fabricName string, conn NicoConnection) (*NicoTestResult, error) {
	var out NicoTestResult
	if err := c.nicoNvcmRequest(ctx, http.MethodPost, fabricName, "nico/test", conn, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SaveNicoConfig stores the fabric's NICo connection.
func (c *APIClient) SaveNicoConfig(ctx context.Context, fabricName string, conn NicoConnection) error {
	return c.nicoNvcmRequest(ctx, http.MethodPut, fabricName, "nico/config", conn, nil)
}

// GetNicoConfig reads the fabric's NICo connection.
func (c *APIClient) GetNicoConfig(ctx context.Context, fabricName string) (*NicoConfigStatus, error) {
	var out NicoConfigStatus
	if err := c.nicoNvcmRequest(ctx, http.MethodGet, fabricName, "nico/config", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListNicoMachines lists the machines of the fabric's NICo site. FM lists them
// only once the NICo settings are saved.
func (c *APIClient) ListNicoMachines(ctx context.Context, fabricName string) ([]NicoMachine, error) {
	var out []NicoMachine
	if err := c.nicoNvcmRequest(ctx, http.MethodGet, fabricName, "nico/machines", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListNicoServerMappings lists which NICo machine each GPU server is mapped to.
func (c *APIClient) ListNicoServerMappings(ctx context.Context, fabricName string) ([]NicoServerMapping, error) {
	var out []NicoServerMapping
	if err := c.nicoNvcmRequest(ctx, http.MethodGet, fabricName, "nico/servers", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// MapNicoServer maps a GPU server to a NICo machine. FM rejects a machine
// still mapped to another server.
func (c *APIClient) MapNicoServer(ctx context.Context, fabricName, serverName, machineID string) error {
	return c.nicoNvcmRequest(ctx, http.MethodPut, fabricName, "nico/servers/"+url.PathEscape(serverName),
		map[string]string{"machineId": machineID}, nil)
}

// TestNvcmConnection checks a connection against NVCM without saving it.
func (c *APIClient) TestNvcmConnection(ctx context.Context, fabricName string, conn NvcmConnection) (*NvcmTestResult, error) {
	var env nvcmEnvelope
	if err := c.nicoNvcmRequest(ctx, http.MethodPost, fabricName, "nvcm/connection/test", conn, &env); err != nil {
		return nil, err
	}
	return &NvcmTestResult{Status: env.Status, Message: env.Message, Checks: env.checks()}, nil
}

// SaveNvcmConnection runs the same checks, then saves the connection. A failed
// check is a 422 NVCM_CONNECTION_CHECK_FAILED carrying the checks.
func (c *APIClient) SaveNvcmConnection(ctx context.Context, fabricName string, conn NvcmConnection) error {
	return c.nicoNvcmRequest(ctx, http.MethodPut, fabricName, "nvcm/connection?force=false", conn, nil)
}

// GetNvcmConnection reads the connection, or nil when none is saved.
func (c *APIClient) GetNvcmConnection(ctx context.Context, fabricName string) (*NvcmStoredConnection, error) {
	var env nvcmEnvelope
	if err := c.nicoNvcmRequest(ctx, http.MethodGet, fabricName, "nvcm/connection", nil, &env); err != nil {
		return nil, err
	}
	if env.Status != "success" || len(env.Data) == 0 || string(env.Data) == "null" {
		return nil, nil
	}
	var out NvcmStoredConnection
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return nil, fmt.Errorf("unexpected NVCM connection: %w", err)
	}
	return &out, nil
}

// DeleteNvcmConnection removes the fabric's NVCM connection.
func (c *APIClient) DeleteNvcmConnection(ctx context.Context, fabricName string) error {
	return c.nicoNvcmRequest(ctx, http.MethodDelete, fabricName, "nvcm/connection", nil, nil)
}

// SaveNvcmSettings stores where the fabric's E-W devices go in Nautobot.
func (c *APIClient) SaveNvcmSettings(ctx context.Context, fabricName string, settings NvcmSettings) error {
	return c.nicoNvcmRequest(ctx, http.MethodPut, fabricName, "nvcm/config",
		map[string]string{"nautobotLocation": settings.NautobotLocation}, nil)
}

// GetNvcmSettings reads the NVCM settings, or nil when none are saved.
func (c *APIClient) GetNvcmSettings(ctx context.Context, fabricName string) (*NvcmSettings, error) {
	var env nvcmEnvelope
	if err := c.nicoNvcmRequest(ctx, http.MethodGet, fabricName, "nvcm/config", nil, &env); err != nil {
		return nil, err
	}
	if env.Status != "success" || len(env.Data) == 0 || string(env.Data) == "null" {
		return nil, nil
	}
	var out NvcmSettings
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return nil, fmt.Errorf("unexpected NVCM settings: %w", err)
	}
	return &out, nil
}

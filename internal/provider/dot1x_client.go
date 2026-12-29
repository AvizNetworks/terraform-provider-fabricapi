package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// This file holds the client methods for Fabric Manager's 802.1X (dot1x) API:
//
//	GET|PUT|PATCH|DELETE /fabrics/{fabric}/dot1x/config
//	POST                 /fabrics/{fabric}/dot1x/config/sync
//	GET                  /fabrics/{fabric}/dot1x/config/drift
//	PATCH                /fabrics/{fabric}/tenants/{tenant}/allocation-mode
//	GET                  /fabrics/{fabric}/dot1x/sessions
//	GET                  /fabrics/{fabric}/tenants/{tenant}/dot1x/sessions
//	POST                 /fabrics/{fabric}/tenants/{tenant}/dot1x/reauthenticate
//	GET                  /fabrics/{fabric}/dot1x/radius-export
//
// Writes are sent synchronously (no Prefer: respond-async): FM answers once the
// job has reached every east-west leaf. Errors use the ApiResponse envelope; the
// per-field or per-leaf reasons in its data are appended to the error message.

// Dot1xRadiusServerRequest is the radiusServer object of a PUT/PATCH body.
type Dot1xRadiusServerRequest struct {
	Address      string `json:"address"`
	SharedSecret string `json:"sharedSecret"`
	AuthPort     int64  `json:"authPort"`
	AcctPort     int64  `json:"acctPort"`
	Vrf          string `json:"vrf"`
}

// Dot1xTxIdentity is the txIdentityRequest object, in requests and responses.
type Dot1xTxIdentity struct {
	Enabled  bool  `json:"enabled"`
	Delay    int64 `json:"delay"`
	Interval int64 `json:"interval"`
}

// Dot1xConfigRequest is a full PUT body. Every field is sent so that the stored
// configuration matches it exactly.
type Dot1xConfigRequest struct {
	RadiusServer             Dot1xRadiusServerRequest `json:"radiusServer"`
	ReauthenticationInterval int64                    `json:"reauthenticationInterval"`
	ReauthTimeoutIgnore      bool                     `json:"reauthTimeoutIgnore"`
	TxIdentityRequest        Dot1xTxIdentity          `json:"txIdentityRequest"`
	PreAuthLldp              string                   `json:"preAuthLldp"`
	OnFailure                string                   `json:"onFailure,omitempty"`
}

// Dot1xRadiusServerView is the radiusServer object FM returns; never the secret.
type Dot1xRadiusServerView struct {
	Address         string `json:"address"`
	SharedSecretSet bool   `json:"sharedSecretSet"`
	AuthPort        int64  `json:"authPort"`
	AcctPort        int64  `json:"acctPort"`
	Vrf             string `json:"vrf"`
}

// Dot1xConfigStatus is how far the configuration has reached the leaves.
type Dot1xConfigStatus struct {
	State         string `json:"state"`
	LeavesTotal   int64  `json:"leavesTotal"`
	LeavesApplied int64  `json:"leavesApplied"`
	LastJobID     string `json:"lastJobId"`
	LastAppliedAt string `json:"lastAppliedAt"`
}

// Dot1xConfig is GET /fabrics/{fabric}/dot1x/config.
type Dot1xConfig struct {
	RadiusServer             Dot1xRadiusServerView `json:"radiusServer"`
	ReauthenticationInterval int64                 `json:"reauthenticationInterval"`
	ReauthTimeoutIgnore      bool                  `json:"reauthTimeoutIgnore"`
	TxIdentityRequest        Dot1xTxIdentity       `json:"txIdentityRequest"`
	PreAuthLldp              string                `json:"preAuthLldp"`
	Version                  int64                 `json:"version"`
	Status                   Dot1xConfigStatus     `json:"status"`
	TenantCount              int64                 `json:"tenantCount"`
	DynamicTenantCount       int64                 `json:"dynamicTenantCount"`
}

// Dot1xWarning is a non-fatal remark FM makes about a configuration.
type Dot1xWarning struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Dot1xLeafResult is one leaf's outcome in a job.
type Dot1xLeafResult struct {
	Hostname  string `json:"hostname"`
	State     string `json:"state"`
	ErrorCode string `json:"errorCode"`
	Message   string `json:"message"`
}

// Dot1xJob is the job a write ran (or queued).
type Dot1xJob struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	State    string `json:"state"`
	Message  string `json:"message"`
	Progress struct {
		Total     int64 `json:"total"`
		Succeeded int64 `json:"succeeded"`
		NoChange  int64 `json:"noChange"`
		Failed    int64 `json:"failed"`
		Skipped   int64 `json:"skipped"`
		Pending   int64 `json:"pending"`
	} `json:"progress"`
	Leaves []Dot1xLeafResult `json:"leaves"`
}

// Dot1xWriteResult is the data of a successful write response.
type Dot1xWriteResult struct {
	Config   *Dot1xConfig   `json:"config"`
	Warnings []Dot1xWarning `json:"warnings"`
	Job      *Dot1xJob      `json:"job"`
}

// Dot1xLeafDrift is one leaf of GET .../dot1x/config/drift.
type Dot1xLeafDrift struct {
	Hostname    string   `json:"hostname"`
	State       string   `json:"state"`
	Differences []string `json:"differences"`
	Message     string   `json:"message"`
}

// Dot1xSession is one port of GET .../dot1x/sessions.
type Dot1xSession struct {
	Hostname    string `json:"hostname"`
	Interface   string `json:"interface"`
	ServerName  string `json:"serverName"`
	TenantName  string `json:"tenantName"`
	ExpectedVrf string `json:"expectedVrf"`
	State       string `json:"state"`
	ActualVrf   string `json:"actualVrf"`
	Username    string `json:"username"`
	MacAddress  string `json:"macAddress"`
	AuthType    string `json:"authType"`
	SessionID   string `json:"sessionId"`
}

type dot1xSessionPage struct {
	Sessions          []Dot1xSession `json:"sessions"`
	Total             int64          `json:"total"`
	NextCursor        string         `json:"nextCursor"`
	UnreachableLeaves []string       `json:"unreachableLeaves"`
}

// Dot1xSessionFilter narrows a sessions query. Empty fields are not sent.
type Dot1xSessionFilter struct {
	TenantName         string
	Hostname           string
	ServerName         string
	State              string
	IncludeUnallocated *bool
}

// Dot1xSessions is every page of a sessions query, joined.
type Dot1xSessions struct {
	Sessions          []Dot1xSession
	Total             int64
	UnreachableLeaves []string
}

// Dot1xPortRef names one leaf port for a re-authentication.
type Dot1xPortRef struct {
	Hostname  string `json:"hostname"`
	Interface string `json:"interface"`
}

// Dot1xReauthPort is one port's outcome of a re-authentication.
type Dot1xReauthPort struct {
	Hostname   string `json:"hostname"`
	Interface  string `json:"interface"`
	MacAddress string `json:"macAddress"`
	Result     string `json:"result"`
	ErrorCode  string `json:"errorCode"`
	Message    string `json:"message"`
}

// Dot1xReauthResult is POST .../dot1x/reauthenticate.
type Dot1xReauthResult struct {
	TenantName      string            `json:"tenantName"`
	Deauthenticated int64             `json:"deauthenticated"`
	Skipped         int64             `json:"skipped"`
	Failed          int64             `json:"failed"`
	Ports           []Dot1xReauthPort `json:"ports"`
}

// Dot1xRadiusExport is GET .../dot1x/radius-export in JSON form.
type Dot1xRadiusExport struct {
	Vendor struct {
		Name        string `json:"name"`
		ID          int64  `json:"id"`
		Attribute   string `json:"attribute"`
		AttributeID int64  `json:"attributeId"`
		Type        string `json:"type"`
	} `json:"vendor"`
	Clients []struct {
		Hostname      string `json:"hostname"`
		NasIPAddress  string `json:"nasIpAddress"`
		NasIdentifier string `json:"nasIdentifier"`
	} `json:"clients"`
	PortMappings []struct {
		NasIdentifier string `json:"nasIdentifier"`
		NasPortID     string `json:"nasPortId"`
		VrfName       string `json:"vrfName"`
		TenantName    string `json:"tenantName"`
		ServerName    string `json:"serverName"`
	} `json:"portMappings"`
}

// dot1xVersionHeader is the If-Match value for a configuration version, in the
// form FM's ETag uses.
func dot1xVersionHeader(version int64) string {
	return `"` + strconv.FormatInt(version, 10) + `"`
}

// isDot1xNotConfigured reports whether err says the fabric has no 802.1X configuration.
func isDot1xNotConfigured(err error) bool {
	var apiErr *FMAPIError
	return errors.As(err, &apiErr) && apiErr.Code == "DOT1X_NOT_CONFIGURED"
}

// doDot1x sends one request to FM and returns the raw body of a 2xx response.
// A non-2xx response becomes an *FMAPIError whose message also carries the
// reasons FM puts in data (field errors, failed leaves, failed ports).
func (c *APIClient) doDot1x(ctx context.Context, method, path string, query url.Values, body any, headers map[string]string) ([]byte, int, error) {
	u := strings.TrimRight(c.Endpoint, "/") + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	h := map[string]string{"Accept": "application/json"}
	for k, v := range headers {
		h[k] = v
	}
	raw, status, err := c.doRequestRawWithHeaders(ctx, method, u, body, 60*time.Minute, h)
	if err != nil {
		return nil, status, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		apiErr := parseFMError(status, raw)
		if extra := dot1xErrorReasons(raw); extra != "" {
			apiErr.Message = strings.TrimSpace(apiErr.Message + " " + extra)
		}
		return nil, status, apiErr
	}
	if looksLikeHTML(raw) {
		return nil, status, fmt.Errorf(
			"%s %s returned an HTML page instead of a Fabric Manager response. The provider `endpoint` (FABRIC_API_ENDPOINT) "+
				"probably points at the ONES gateway, which does not proxy this route; point it at Fabric Manager directly, e.g. https://<ones-host>:8443",
			method, u,
		)
	}
	return raw, status, nil
}

// dot1xErrorReasons lists the reasons in an error body's data: data.details
// (refused request), data.job.leaves (failed job) and data.ports (failed
// re-authentication). Empty when there are none.
func dot1xErrorReasons(raw []byte) string {
	var env struct {
		Data struct {
			Details []struct {
				Hostname string `json:"hostname"`
				Field    string `json:"field"`
				Value    any    `json:"value"`
				Reason   string `json:"reason"`
			} `json:"details"`
			Job *struct {
				Leaves []Dot1xLeafResult `json:"leaves"`
			} `json:"job"`
			Ports []Dot1xReauthPort `json:"ports"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ""
	}
	var out []string
	for _, d := range env.Data.Details {
		var b strings.Builder
		if d.Hostname != "" {
			b.WriteString(d.Hostname + ": ")
		}
		if d.Field != "" {
			b.WriteString(d.Field)
			if d.Value != nil {
				fmt.Fprintf(&b, "=%v", d.Value)
			}
			b.WriteString(" ")
		}
		b.WriteString(d.Reason)
		out = append(out, strings.TrimSpace(b.String()))
	}
	if env.Data.Job != nil {
		for _, l := range env.Data.Job.Leaves {
			if l.State == "failed" {
				out = append(out, fmt.Sprintf("%s: %s %s", l.Hostname, l.ErrorCode, l.Message))
			}
		}
	}
	for _, p := range env.Data.Ports {
		if p.Result == "failed" {
			out = append(out, fmt.Sprintf("%s %s: %s %s", p.Hostname, p.Interface, p.ErrorCode, p.Message))
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "Details: " + strings.Join(out, "; ")
}

// doDot1xData sends a request and decodes the data field of the success envelope.
func doDot1xData[T any](ctx context.Context, c *APIClient, method, path string, query url.Values, body any, headers map[string]string) (*T, int, error) {
	raw, status, err := c.doDot1x(ctx, method, path, query, body, headers)
	if err != nil {
		return nil, status, err
	}
	var env fmEnvelope[T]
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, status, fmt.Errorf("decode %s %s response: %w (body=%s)", method, path, err, apiErrorBody(raw))
	}
	return &env.Data, status, nil
}

func dot1xConfigPath(fabricName string) string {
	return fmPath("fabrics", fabricName, "dot1x", "config")
}

// GetDot1xConfig reads the fabric's 802.1X configuration. It returns (nil, nil)
// when the fabric has none; a missing fabric is an error (isFMNotFound).
func (c *APIClient) GetDot1xConfig(ctx context.Context, fabricName string) (*Dot1xConfig, error) {
	cfg, _, err := doDot1xData[Dot1xConfig](ctx, c, http.MethodGet, dot1xConfigPath(fabricName), nil, nil, nil)
	if isDot1xNotConfigured(err) {
		return nil, nil
	}
	return cfg, err
}

// PutDot1xConfig creates the configuration (version 0: no If-Match) or replaces
// it (If-Match: that version). acknowledgeDisruption lets FM make hosts
// re-authenticate.
func (c *APIClient) PutDot1xConfig(ctx context.Context, fabricName string, body Dot1xConfigRequest, version int64, acknowledgeDisruption bool) (*Dot1xWriteResult, error) {
	var headers map[string]string
	if version > 0 {
		headers = map[string]string{"If-Match": dot1xVersionHeader(version)}
	}
	q := url.Values{}
	if acknowledgeDisruption {
		q.Set("acknowledgeDisruption", "true")
	}
	res, _, err := doDot1xData[Dot1xWriteResult](ctx, c, http.MethodPut, dot1xConfigPath(fabricName), q, body, headers)
	return res, err
}

// PatchDot1xConfig changes only the fields in body.
func (c *APIClient) PatchDot1xConfig(ctx context.Context, fabricName string, body map[string]any, version int64, acknowledgeDisruption bool) (*Dot1xWriteResult, error) {
	q := url.Values{}
	if acknowledgeDisruption {
		q.Set("acknowledgeDisruption", "true")
	}
	headers := map[string]string{"If-Match": dot1xVersionHeader(version)}
	res, _, err := doDot1xData[Dot1xWriteResult](ctx, c, http.MethodPatch, dot1xConfigPath(fabricName), q, body, headers)
	return res, err
}

// DeleteDot1xConfig removes 802.1X from every east-west leaf and then the
// stored configuration. An already missing configuration is not an error.
func (c *APIClient) DeleteDot1xConfig(ctx context.Context, fabricName string, version int64, onFailure string) error {
	var body any
	if onFailure != "" {
		body = map[string]any{"onFailure": onFailure}
	}
	headers := map[string]string{"If-Match": dot1xVersionHeader(version)}
	_, _, err := c.doDot1x(ctx, http.MethodDelete, dot1xConfigPath(fabricName), nil, body, headers)
	if isDot1xNotConfigured(err) {
		return nil
	}
	return err
}

// SyncDot1xConfig pushes the stored configuration to every east-west leaf again.
func (c *APIClient) SyncDot1xConfig(ctx context.Context, fabricName, onFailure string) (*Dot1xWriteResult, error) {
	var body any
	if onFailure != "" {
		body = map[string]any{"onFailure": onFailure}
	}
	res, _, err := doDot1xData[Dot1xWriteResult](ctx, c, http.MethodPost, dot1xConfigPath(fabricName)+"/sync", nil, body, nil)
	return res, err
}

// GetDot1xDrift reads every east-west leaf and reports how it compares with the configuration.
func (c *APIClient) GetDot1xDrift(ctx context.Context, fabricName string) ([]Dot1xLeafDrift, error) {
	res, _, err := doDot1xData[struct {
		Leaves []Dot1xLeafDrift `json:"leaves"`
	}](ctx, c, http.MethodGet, dot1xConfigPath(fabricName)+"/drift", nil, nil, nil)
	if err != nil {
		return nil, err
	}
	return res.Leaves, nil
}

// SetTenantAllocationMode switches a tenant between "static" and "dynamic"
// (only while no server is allocated to it) and returns the mode FM stored.
func (c *APIClient) SetTenantAllocationMode(ctx context.Context, fabricName, tenantName, mode string) (string, error) {
	res, _, err := doDot1xData[struct {
		AllocationMode string `json:"allocationMode"`
	}](ctx, c, http.MethodPatch, fmPath("fabrics", fabricName, "tenants", tenantName, "allocation-mode"), nil,
		map[string]any{"allocationMode": mode}, nil)
	if err != nil {
		return "", err
	}
	return res.AllocationMode, nil
}

// dot1xSessionPageLimit is the largest page FM serves.
const dot1xSessionPageLimit = 500

// ListDot1xSessions reads the live 802.1X state of the dynamic ports, following
// nextCursor until every page is read. With filter.TenantName set it uses the
// tenant-scoped endpoint.
func (c *APIClient) ListDot1xSessions(ctx context.Context, fabricName string, filter Dot1xSessionFilter) (*Dot1xSessions, error) {
	path := fmPath("fabrics", fabricName, "dot1x", "sessions")
	q := url.Values{}
	if filter.TenantName != "" {
		path = fmPath("fabrics", fabricName, "tenants", filter.TenantName, "dot1x", "sessions")
	} else if filter.IncludeUnallocated != nil {
		q.Set("includeUnallocated", strconv.FormatBool(*filter.IncludeUnallocated))
	}
	if filter.Hostname != "" {
		q.Set("hostname", filter.Hostname)
	}
	if filter.ServerName != "" {
		q.Set("serverName", filter.ServerName)
	}
	if filter.State != "" {
		q.Set("state", filter.State)
	}
	q.Set("limit", strconv.Itoa(dot1xSessionPageLimit))

	out := &Dot1xSessions{Sessions: []Dot1xSession{}}
	unreachable := map[string]bool{}
	seenCursors := map[string]bool{}
	for {
		page, _, err := doDot1xData[dot1xSessionPage](ctx, c, http.MethodGet, path, q, nil, nil)
		if err != nil {
			return nil, err
		}
		out.Sessions = append(out.Sessions, page.Sessions...)
		out.Total = page.Total
		for _, l := range page.UnreachableLeaves {
			if !unreachable[l] {
				unreachable[l] = true
				out.UnreachableLeaves = append(out.UnreachableLeaves, l)
			}
		}
		if page.NextCursor == "" || seenCursors[page.NextCursor] {
			break
		}
		seenCursors[page.NextCursor] = true
		q.Set("cursor", page.NextCursor)
	}
	return out, nil
}

// ReauthenticateDot1xTenant de-authenticates the 802.1X sessions on a tenant's
// ports (all of them, or only ports) so the hosts log in again. force skips
// FM's check that the RADIUS server is reachable.
func (c *APIClient) ReauthenticateDot1xTenant(ctx context.Context, fabricName, tenantName string, ports []Dot1xPortRef, force bool) (*Dot1xReauthResult, error) {
	var body any
	if len(ports) > 0 {
		body = map[string]any{"ports": ports}
	}
	q := url.Values{}
	if force {
		q.Set("force", "true")
	}
	res, _, err := doDot1xData[Dot1xReauthResult](ctx, c, http.MethodPost,
		fmPath("fabrics", fabricName, "tenants", tenantName, "dot1x", "reauthenticate"), q, body, nil)
	return res, err
}

func dot1xRadiusExportPath(fabricName string) string {
	return fmPath("fabrics", fabricName, "dot1x", "radius-export")
}

// GetDot1xRadiusExport returns the RADIUS server's data as JSON.
func (c *APIClient) GetDot1xRadiusExport(ctx context.Context, fabricName string) (*Dot1xRadiusExport, error) {
	res, _, err := doDot1xData[Dot1xRadiusExport](ctx, c, http.MethodGet, dot1xRadiusExportPath(fabricName), nil, nil, nil)
	return res, err
}

// GetDot1xRadiusExportFreeRadius returns the same data rendered as FreeRADIUS
// configuration text.
func (c *APIClient) GetDot1xRadiusExportFreeRadius(ctx context.Context, fabricName string) (string, error) {
	q := url.Values{"format": []string{"freeradius"}}
	raw, _, err := c.doDot1x(ctx, http.MethodGet, dot1xRadiusExportPath(fabricName), q, nil,
		map[string]string{"Accept": "text/plain, */*"})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

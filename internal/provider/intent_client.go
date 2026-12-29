package provider

import (
	"context"
	"net/http"
	"net/url"
)

// This file holds the client methods for Fabric Manager's Day-1
// intent/config drift APIs: the per-device orchestration/verification status
// of an intent, whether the last derived intent is valid, a synchronous
// live topology check, a live device-vs-orchestrated config diff, and the
// raw intent-derivation logs for one device. None of these use the
// ApiResponse envelope; most return raw, inconsistently-cased JSON.

// Day1ConfigStatusRow is one element of GET /getDay1ConfigStatus. When the
// named intent doesn't exist at all, FM answers a single-element list whose
// only field is IsOrchestrationOver (false) - every other field is then
// empty. ConfigStatus/VerificationStatus are the literal strings "0"/"1",
// not booleans.
type Day1ConfigStatusRow struct {
	Hostname             string `json:"hostname,omitempty"`
	IP                   string `json:"ip,omitempty"`
	ConfigStatus         string `json:"config_status,omitempty"`
	VerificationStatus   string `json:"verification_status,omitempty"`
	ConfigLogs           string `json:"config_logs,omitempty"`
	VerificationLogs     string `json:"verification_logs,omitempty"`
	LastOrchestrated     string `json:"last_orchestrated,omitempty"`
	LastBackup           string `json:"last_backup,omitempty"`
	IsOrchestrationOver  *bool  `json:"isorchestrationover,omitempty"`
}

// GetDay1ConfigStatus reads per-device Day-1 orchestration/verification
// status for an intent (GET /getDay1ConfigStatus?intentName=...).
func (c *APIClient) GetDay1ConfigStatus(ctx context.Context, intentName string) ([]Day1ConfigStatusRow, error) {
	var out []Day1ConfigStatusRow
	q := url.Values{"intentName": {intentName}}
	if _, err := doFMJSON(ctx, c, http.MethodGet, "getDay1ConfigStatus", q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// IntentValidationResult is the single element of GET /getIntentValidation.
// Status true means the intent is valid (no errors) - the name is really
// "ok", not an enum. A never-uploaded/never-parsed intent gives Status=false
// with an explanatory Logs message.
type IntentValidationResult struct {
	Status bool   `json:"status"`
	Logs   string `json:"logs"`
}

// GetIntentValidation reads whether the named intent's last derivation
// succeeded (GET /getIntentValidation?intentName=...). Note: FM reports a
// false-positive Status=true while a just-uploaded intent is still being
// parsed in the background - re-check after giving it time.
func (c *APIClient) GetIntentValidation(ctx context.Context, intentName string) (*IntentValidationResult, error) {
	var rows []IntentValidationResult
	q := url.Values{"intentName": {intentName}}
	if _, err := doFMJSON(ctx, c, http.MethodGet, "getIntentValidation", q, nil, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return &IntentValidationResult{}, nil
	}
	return &rows[0], nil
}

// TopologyLinkCheck is one link's result from POST
// /fabrics/{fabric}/checkTopology. Status is one of PASS, MISSING_LINK,
// MISMATCH, UNVERIFIABLE, UNEXPECTED_LINK, SKIPPED, VALIDATION_ERROR.
type TopologyLinkCheck struct {
	Device                  string `json:"device"`
	LocalInterface          string `json:"localInterface"`
	RemoteDevice            string `json:"remoteDevice"`
	RemoteInterface         string `json:"remoteInterface"`
	ObservedRemoteDevice    string `json:"observedRemoteDevice"`
	ObservedRemoteInterface string `json:"observedRemoteInterface"`
	Status                  string `json:"status"`
	Message                 string `json:"message"`
}

// TopologyCheckResult is the body of POST /fabrics/{fabric}/checkTopology.
// Success true does not imply Valid true: a run that failed before any link
// check executed still answers success=true with valid=false, a single
// synthetic VALIDATION_ERROR link, and ValidationError explaining why -
// check Valid, not Success, for pass/fail.
type TopologyCheckResult struct {
	Success         bool                `json:"success"`
	Valid           bool                `json:"valid"`
	Links           []TopologyLinkCheck `json:"links"`
	ValidationError string              `json:"validationError,omitempty"`
}

// CheckTopology runs a synchronous, on-demand live topology check: FM
// re-collects LLDP from the fabric's devices and diffs it against the
// deployed intent (POST /fabrics/{fabric}/checkTopology, no body). This
// shares its comparison engine with the async Topology Audit feature, but
// runs inline in the HTTP response instead of returning an operation id to
// poll; the two mutually exclude each other per fabric (FM refuses with 409
// CHECK_IN_PROGRESS if either is already running).
func (c *APIClient) CheckTopology(ctx context.Context, fabricName string) (*TopologyCheckResult, error) {
	var out TopologyCheckResult
	if _, err := doFMJSON(ctx, c, http.MethodPost, fmPath("fabrics", fabricName, "checkTopology"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ConfigDiffResult is the body of POST /getConfigDiff.
type ConfigDiffResult struct {
	IP                  string `json:"ip"`
	OrchestratedConfig  string `json:"orchestrated_config"`
	CurrentConfig       string `json:"current_config"`
}

// GetConfigDiff live-SSHes into a device and diffs its running config
// against what Fabric Manager orchestrated (POST /getConfigDiff, body
// {"ip": "..."}). Despite the GET-sounding name this is NOT read-only: FM
// disables the device's telemetry before connecting and resumes it
// afterward, so each call has a real (brief) side effect on the device.
func (c *APIClient) GetConfigDiff(ctx context.Context, ip string) (*ConfigDiffResult, error) {
	var out ConfigDiffResult
	body := map[string]string{"ip": ip}
	if _, err := doFMJSON(ctx, c, http.MethodPost, "getConfigDiff", nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// IntentDerivationLog is the body of GET /getIntentDerivationLogs. The
// "derieved_config" field name is a verbatim-preserved typo in Fabric
// Manager's own wire format, only populated when the device is a leaf/ToR.
type IntentDerivationLog struct {
	IP                 string `json:"ip"`
	OrchestratedConfig string `json:"orchestrated_config"`
	DerivedConfig      string `json:"derieved_config"`
}

// GetIntentDerivationLogs reads the intent-derivation log for one device
// (GET /getIntentDerivationLogs?device=<ip>). Returns nil if FM has no
// devicefacts for that IP yet. Note: unlike every sibling endpoint in this
// file, Fabric Manager does not gate this one behind any permission.
func (c *APIClient) GetIntentDerivationLogs(ctx context.Context, device string) (*IntentDerivationLog, error) {
	var rows []IntentDerivationLog
	q := url.Values{"device": {device}}
	if _, err := doFMJSON(ctx, c, http.MethodGet, "getIntentDerivationLogs", q, nil, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

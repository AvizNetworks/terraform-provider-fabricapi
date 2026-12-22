package provider

import (
	"context"
	"net/http"
	"strconv"
)

// This file holds the client methods for Fabric Manager's cable
// profile / PFC-QoS API: per-switch cable-length profiles (global, covering
// many switches by scope, or per-switch, covering specific ports), which
// drive each switch's PFC buffer/priority configuration. Every write here is
// used in Fabric Manager's default synchronous mode (no `Prefer:
// respond-async`), so a 2xx response always carries the finished result -
// there is nothing to poll. Optimistic concurrency on update/delete is via
// If-Match carrying the profile's `version` (FM also accepts a bare version
// number, not just a quoted ETag). A fabric whose east-west switches are
// NVCM-managed refuses every write here (422 FABRIC_NVCM_MANAGED) - these
// must be configured through NVCM instead.

// CableProfileScope narrows a global profile to specific scalable units
// and/or roles. Both empty (the zero value) means "every switch in the
// fabric."
type CableProfileScope struct {
	SuIds []string `json:"su_ids,omitempty"`
	Roles []string `json:"roles,omitempty"`
}

// CableProfileSwitchStatus is one switch's apply status within a profile.
type CableProfileSwitchStatus struct {
	Hostname     string `json:"hostname"`
	SuID         string `json:"su_id"`
	State        string `json:"state"`
	NvueRevision string `json:"nvue_revision"`
	AppliedAt    string `json:"applied_at"`
	ErrorCode    string `json:"error_code,omitempty"`
	Message      string `json:"message,omitempty"`
}

// CableProfileStatusSummary tallies CableProfileSwitchStatus.State across a
// profile's switches.
type CableProfileStatusSummary struct {
	Total    int64 `json:"total"`
	Applied  int64 `json:"applied"`
	NoChange int64 `json:"no_change"`
	Failed   int64 `json:"failed"`
}

// CableProfileStatus is the `status` block common to global and switch
// profile responses. Ports is only populated for switch profiles.
type CableProfileStatus struct {
	State       string                     `json:"state"`
	LastJobID   string                     `json:"last_job_id"`
	Drifted     bool                       `json:"drifted"`
	Summary     CableProfileStatusSummary  `json:"summary"`
	Switches    []CableProfileSwitchStatus `json:"switches"`
	Ports       *int64                     `json:"ports,omitempty"`
	NvueRevision string                    `json:"nvue_revision,omitempty"`
	AppliedAt   string                     `json:"applied_at,omitempty"`
	Message     string                     `json:"message,omitempty"`
}

// ------------------------------------------------------------- global ---

// GlobalCableProfileCreate is the POST body for a global cable profile.
type GlobalCableProfileCreate struct {
	Name             string             `json:"name"`
	Description      string             `json:"description,omitempty"`
	CableLengthM     int64              `json:"cable_length_m"`
	SwitchPriorities []int64            `json:"switch_priorities,omitempty"`
	Scope            *CableProfileScope `json:"scope,omitempty"`
	OnFailure        string             `json:"on_failure,omitempty"`
}

// GlobalCableProfilePatch is the PATCH body for a global cable profile - the
// same mutable fields as create, minus `name` (FM rejects name in a PATCH).
type GlobalCableProfilePatch struct {
	Description      string             `json:"description,omitempty"`
	CableLengthM     int64              `json:"cable_length_m,omitempty"`
	SwitchPriorities []int64            `json:"switch_priorities,omitempty"`
	Scope            *CableProfileScope `json:"scope,omitempty"`
	OnFailure        string             `json:"on_failure,omitempty"`
}

// GlobalCableProfileResponse is a global cable profile as FM returns it.
type GlobalCableProfileResponse struct {
	Name             string              `json:"name"`
	Description      string              `json:"description"`
	CableLengthM     int64               `json:"cable_length_m"`
	SwitchPriorities []int64             `json:"switch_priorities"`
	Scope            CableProfileScope   `json:"scope"`
	OnFailure        string              `json:"on_failure"`
	Version          int64               `json:"version"`
	CreatedAt        string              `json:"created_at"`
	CreatedBy        string              `json:"created_by"`
	UpdatedAt        string              `json:"updated_at"`
	UpdatedBy        string              `json:"updated_by"`
	Status           CableProfileStatus  `json:"status"`
}

type cableProfileWriteResult[T any] struct {
	Profile  T                `json:"profile"`
	Warnings []string         `json:"warnings,omitempty"`
}

func ifMatchHeader(version int64) map[string]string {
	return map[string]string{"If-Match": strconv.FormatInt(version, 10)}
}

func globalCableProfilePath(fabricName string, name ...string) string {
	parts := []string{"fabrics", fabricName, "qos", "cable-profiles", "global"}
	parts = append(parts, name...)
	return fmPath(parts...)
}

// CreateGlobalCableProfile: POST /fabrics/{fabric}/qos/cable-profiles/global.
func (c *APIClient) CreateGlobalCableProfile(ctx context.Context, fabricName string, spec GlobalCableProfileCreate) (*GlobalCableProfileResponse, error) {
	res, _, err := doFMDataHeaders[cableProfileWriteResult[GlobalCableProfileResponse]](ctx, c, http.MethodPost, globalCableProfilePath(fabricName), nil, spec, nil)
	if err != nil {
		return nil, err
	}
	return &res.Profile, nil
}

// GetGlobalCableProfile: GET /fabrics/{fabric}/qos/cable-profiles/global/{name}.
func (c *APIClient) GetGlobalCableProfile(ctx context.Context, fabricName, name string) (*GlobalCableProfileResponse, error) {
	return doFMData[GlobalCableProfileResponse](ctx, c, http.MethodGet, globalCableProfilePath(fabricName, name), nil, nil)
}

// UpdateGlobalCableProfile: PATCH /fabrics/{fabric}/qos/cable-profiles/global/{name},
// with If-Match carrying the profile's current version.
func (c *APIClient) UpdateGlobalCableProfile(ctx context.Context, fabricName, name string, version int64, patch GlobalCableProfilePatch) (*GlobalCableProfileResponse, error) {
	res, _, err := doFMDataHeaders[cableProfileWriteResult[GlobalCableProfileResponse]](ctx, c, http.MethodPatch, globalCableProfilePath(fabricName, name), nil, patch, ifMatchHeader(version))
	if err != nil {
		return nil, err
	}
	return &res.Profile, nil
}

// DeleteGlobalCableProfile: DELETE /fabrics/{fabric}/qos/cable-profiles/global/{name},
// with If-Match carrying the profile's current version. Resets the profile's
// switches back to `default-global` (100m) before removing the record.
func (c *APIClient) DeleteGlobalCableProfile(ctx context.Context, fabricName, name string, version int64) error {
	_, _, err := doFMDataHeaders[struct{}](ctx, c, http.MethodDelete, globalCableProfilePath(fabricName, name), nil, nil, ifMatchHeader(version))
	return err
}

// -------------------------------------------------------------- switch ---

// SwitchCableProfileCreate is the POST body for a per-switch cable profile.
type SwitchCableProfileCreate struct {
	Name             string   `json:"name"`
	Description      string   `json:"description,omitempty"`
	CableLengthM     int64    `json:"cable_length_m"`
	SwitchPriorities []int64  `json:"switch_priorities,omitempty"`
	Interfaces       []string `json:"interfaces"`
}

// SwitchCableProfilePatch is the PATCH body for a per-switch cable profile -
// the same mutable fields as create, minus `name`.
type SwitchCableProfilePatch struct {
	Description      string   `json:"description,omitempty"`
	CableLengthM     int64    `json:"cable_length_m,omitempty"`
	SwitchPriorities []int64  `json:"switch_priorities,omitempty"`
	Interfaces       []string `json:"interfaces,omitempty"`
}

// SwitchCableProfileResponse is a per-switch cable profile as FM returns it.
type SwitchCableProfileResponse struct {
	Hostname         string             `json:"hostname"`
	Name             string             `json:"name"`
	Description      string             `json:"description"`
	CableLengthM     int64              `json:"cable_length_m"`
	SwitchPriorities []int64            `json:"switch_priorities"`
	Interfaces       []string           `json:"interfaces"`
	SuID             string             `json:"su_id"`
	Role             string             `json:"role"`
	Version          int64              `json:"version"`
	CreatedAt        string             `json:"created_at"`
	CreatedBy        string             `json:"created_by"`
	UpdatedAt        string             `json:"updated_at"`
	UpdatedBy        string             `json:"updated_by"`
	Status           CableProfileStatus `json:"status"`
}

func switchCableProfilePath(fabricName, hostname string, name ...string) string {
	parts := []string{"fabrics", fabricName, "qos", "cable-profiles", "switches", hostname}
	parts = append(parts, name...)
	return fmPath(parts...)
}

// CreateSwitchCableProfile: POST /fabrics/{fabric}/qos/cable-profiles/switches/{hostname}.
func (c *APIClient) CreateSwitchCableProfile(ctx context.Context, fabricName, hostname string, spec SwitchCableProfileCreate) (*SwitchCableProfileResponse, error) {
	res, _, err := doFMDataHeaders[cableProfileWriteResult[SwitchCableProfileResponse]](ctx, c, http.MethodPost, switchCableProfilePath(fabricName, hostname), nil, spec, nil)
	if err != nil {
		return nil, err
	}
	return &res.Profile, nil
}

// GetSwitchCableProfile: GET /fabrics/{fabric}/qos/cable-profiles/switches/{hostname}/{name}.
func (c *APIClient) GetSwitchCableProfile(ctx context.Context, fabricName, hostname, name string) (*SwitchCableProfileResponse, error) {
	return doFMData[SwitchCableProfileResponse](ctx, c, http.MethodGet, switchCableProfilePath(fabricName, hostname, name), nil, nil)
}

// UpdateSwitchCableProfile: PATCH .../switches/{hostname}/{name}, with If-Match.
func (c *APIClient) UpdateSwitchCableProfile(ctx context.Context, fabricName, hostname, name string, version int64, patch SwitchCableProfilePatch) (*SwitchCableProfileResponse, error) {
	res, _, err := doFMDataHeaders[cableProfileWriteResult[SwitchCableProfileResponse]](ctx, c, http.MethodPatch, switchCableProfilePath(fabricName, hostname, name), nil, patch, ifMatchHeader(version))
	if err != nil {
		return nil, err
	}
	return &res.Profile, nil
}

// DeleteSwitchCableProfile: DELETE .../switches/{hostname}/{name}, with If-Match.
func (c *APIClient) DeleteSwitchCableProfile(ctx context.Context, fabricName, hostname, name string, version int64) error {
	_, _, err := doFMDataHeaders[struct{}](ctx, c, http.MethodDelete, switchCableProfilePath(fabricName, hostname, name), nil, nil, ifMatchHeader(version))
	return err
}

// ----------------------------------------------------------------- PFC ---

// SwitchPfcProfile is one cable profile currently live on a switch, as seen
// by reading the switch itself - "managed_by_ones" distinguishes profiles
// this API created from ones configured out of band (brownfield).
type SwitchPfcProfile struct {
	Name             string  `json:"name"`
	CableLengthM     int64   `json:"cable_length_m"`
	SwitchPriorities []int64 `json:"switch_priorities"`
	Interfaces       string  `json:"interfaces"`
	Ports            int64   `json:"ports"`
	ManagedByOnes    bool    `json:"managed_by_ones"`
}

// SwitchPfcView is the body of GET /fabrics/{fabric}/switches/{hostname}/qos/pfc.
type SwitchPfcView struct {
	Hostname     string             `json:"hostname"`
	RoceLossless bool               `json:"roce_lossless"`
	Profiles     []SwitchPfcProfile `json:"profiles"`
}

// GetSwitchPfc reads a switch's live PFC/cable-profile state directly
// (GET /fabrics/{fabric}/switches/{hostname}/qos/pfc) - this is brownfield
// visibility: it shows what's configured right now regardless of who
// configured it, not Fabric Manager's own profile records. 503
// DEVICE_UNREACHABLE if the switch doesn't answer.
func (c *APIClient) GetSwitchPfc(ctx context.Context, fabricName, hostname string) (*SwitchPfcView, error) {
	return doFMData[SwitchPfcView](ctx, c, http.MethodGet, fmPath("fabrics", fabricName, "switches", hostname, "qos", "pfc"), nil, nil)
}

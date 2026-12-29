package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// This file holds the client methods for NVIDIA NMX-C (NVLink domain)
// management: registering/deregistering domains on a fabric, probing
// reachability before registering, reading the fabric-wide NMX-C inventory
// and health snapshot, and the two domain-admin actions (reset,
// factory-reset). All of it is served by Fabric Manager under /fabrics/... or
// /api/nmxc/... and reached through the provider's `endpoint`.

// ------------------------------------------------------ domains ADD/DELETE ---

// NmxcDomainSpec is one entry of the `domains` list in PATCH
// /fabrics/{fabric}/nmxc/domains. Host/Port/UseTls only matter for ADD;
// DELETE only needs DomainName.
type NmxcDomainSpec struct {
	DomainName string `json:"domainName"`
	Host       string `json:"host,omitempty"`
	Port       int64  `json:"port,omitempty"`
	UseTls     bool   `json:"useTls,omitempty"`
}

type nmxcDomainsRequest struct {
	Operation string           `json:"operation"`
	Domains   []NmxcDomainSpec `json:"domains"`
}

// NmxcDomainFailure is one failed entry in a domains ADD/DELETE response.
// Reason is only populated for DELETE failures (e.g. "ACTIVE_TENANTS").
type NmxcDomainFailure struct {
	DomainName string `json:"domainName"`
	Error      string `json:"error"`
	Reason     string `json:"reason,omitempty"`
}

// NmxcDomainsResult is the body of PATCH /fabrics/{fabric}/nmxc/domains,
// whether the response was 200 (Success=true), 207 (partial), or 502 (total
// failure, Success=false). Each domain in a request is processed
// independently, so a batch can partially succeed even on a single HTTP call.
type NmxcDomainsResult struct {
	Success         bool                `json:"success"`
	Operation       string              `json:"operation"`
	NotRegistered   []NmxcDomainFailure `json:"notRegistered,omitempty"`
	NotDeregistered []NmxcDomainFailure `json:"notDeregistered,omitempty"`
}

// nmxcDomainsOp sends the PATCH and decodes the body regardless of whether FM
// answered 200, 207 (partial), or 502 (total failure) - all three carry the
// same JSON shape and must be inspected for per-domain failures. Any other
// status (400 bad request, 404 unknown fabric, 503 NMX-C disabled) becomes a
// plain *FMAPIError.
func (c *APIClient) nmxcDomainsOp(ctx context.Context, fabricName string, body nmxcDomainsRequest) (*NmxcDomainsResult, error) {
	u := strings.TrimRight(c.Endpoint, "/") + "/" + fmPath("fabrics", fabricName, "nmxc", "domains")
	raw, status, err := c.doRequestRawWithHeaders(ctx, http.MethodPatch, u, body, 60*time.Minute, map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	if status == http.StatusOK || status == http.StatusMultiStatus || status == http.StatusBadGateway {
		var out NmxcDomainsResult
		if jsonErr := json.Unmarshal(raw, &out); jsonErr == nil {
			return &out, nil
		}
	}
	return nil, parseFMError(status, raw)
}

// RegisterNmxcDomains registers one or more NMX-C domains on a fabric
// (operation=ADD). The returned result's NotRegistered lists any domain that
// failed; a nil error with a non-empty NotRegistered means partial success.
func (c *APIClient) RegisterNmxcDomains(ctx context.Context, fabricName string, domains []NmxcDomainSpec) (*NmxcDomainsResult, error) {
	return c.nmxcDomainsOp(ctx, fabricName, nmxcDomainsRequest{Operation: "ADD", Domains: domains})
}

// DeregisterNmxcDomains removes one or more NMX-C domains from a fabric
// (operation=DELETE). FM refuses to deregister a domain that still has
// tenant partitions assigned (NotDeregistered entry with Reason
// "ACTIVE_TENANTS") - offboard those tenants first.
func (c *APIClient) DeregisterNmxcDomains(ctx context.Context, fabricName string, domainNames []string) (*NmxcDomainsResult, error) {
	domains := make([]NmxcDomainSpec, 0, len(domainNames))
	for _, name := range domainNames {
		domains = append(domains, NmxcDomainSpec{DomainName: name})
	}
	return c.nmxcDomainsOp(ctx, fabricName, nmxcDomainsRequest{Operation: "DELETE", Domains: domains})
}

// ------------------------------------------------------------------ probe ---

// NmxcProbeRequest is one entry of POST /fabrics/{fabric}/nmxc/domains/probe.
type NmxcProbeRequest struct {
	Host   string `json:"host"`
	Port   int64  `json:"port,omitempty"`
	UseTls bool   `json:"useTls,omitempty"`
}

// NmxcProbeResult is one entry of the probe response, in request order.
// Reachable means the NMX-C controller answered at all; Configured means it
// additionally reports CONFIG_DONE. Error explains either a connectivity or a
// configuration problem.
type NmxcProbeResult struct {
	Host       string `json:"host"`
	Port       int64  `json:"port"`
	Reachable  bool   `json:"reachable"`
	Configured bool   `json:"configured"`
	Error      string `json:"error,omitempty"`
}

// ProbeNmxcDomains checks reachability/configuration of candidate NMX-C
// controllers before registering them. Always answers 200 (per-entry
// reachable/configured/error), even when every controller is unreachable;
// only a malformed request (empty/missing domains or host) is an error here.
func (c *APIClient) ProbeNmxcDomains(ctx context.Context, fabricName string, domains []NmxcProbeRequest) ([]NmxcProbeResult, error) {
	var out []NmxcProbeResult
	body := map[string]any{"domains": domains}
	if _, err := doFMJSON(ctx, c, http.MethodPost, fmPath("fabrics", fabricName, "nmxc", "domains", "probe"), nil, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// --------------------------------------------------------------- inventory ---

type NmxcInventorySummary struct {
	DomainCount       int64 `json:"domainCount"`
	TotalGpuCount     int64 `json:"totalGpuCount"`
	FreeGpuCount      int64 `json:"freeGpuCount"`
	AllocatedGpuCount int64 `json:"allocatedGpuCount"`
	ServerCount       int64 `json:"serverCount"`
}

type NmxcPartition struct {
	PartitionID    int64  `json:"partitionId"`
	PartitionName  string `json:"partitionName"`
	TenantID       int64  `json:"tenantId"`
	TenantName     string `json:"tenantName"`
	ResiliencyMode string `json:"resiliencyMode"`
	Status         string `json:"status"`
	GpuCount       int64  `json:"gpuCount"`
}

type NmxcGpu struct {
	GpuUid       string `json:"gpuUid"`
	GpuID        int64  `json:"gpuId"`
	HealthStatus string `json:"healthStatus"`
	PartitionID  int64  `json:"partitionId"`
	TenantID     int64  `json:"tenantId"`
	TenantName   string `json:"tenantName"`
	SystemUid    string `json:"systemUid"`
}

type NmxcServer struct {
	ServerName    string    `json:"serverName"`
	TrayIndex     int64     `json:"trayIndex"`
	TotalGpus     int64     `json:"totalGpus"`
	FreeGpus      int64     `json:"freeGpus"`
	AllocatedGpus int64     `json:"allocatedGpus"`
	TenantID      int64     `json:"tenantId"`
	TenantName    string    `json:"tenantName"`
	Gpus          []NmxcGpu `json:"gpus"`
}

type NmxcDomainInventory struct {
	DomainID          int64           `json:"domainId"`
	DomainName        string          `json:"domainName"`
	ConnectionState   string          `json:"connectionState"`
	NmxcHost          string          `json:"nmxcHost"`
	NmxcPort          int64           `json:"nmxcPort"`
	MaxGpus           int64           `json:"maxGpus"`
	MaxPartitions     int64           `json:"maxPartitions"`
	TopologyType      string          `json:"topologyType"`
	LastSyncedAt      string          `json:"lastSyncedAt"`
	GpuCount          int64           `json:"gpuCount"`
	FreeGpuCount      int64           `json:"freeGpuCount"`
	AllocatedGpuCount int64           `json:"allocatedGpuCount"`
	ServerCount       int64           `json:"serverCount"`
	Partitions        []NmxcPartition `json:"partitions"`
	Servers           []NmxcServer    `json:"servers"`
}

// NmxcInventory is the body of GET /fabrics/{fabric}/nmxc/inventory, served
// entirely from Fabric Manager's local DB plus in-memory connection state (no
// live gRPC calls).
type NmxcInventory struct {
	FabricName    string                `json:"fabricName"`
	FabricType    string                `json:"fabricType"`
	Success       bool                  `json:"success"`
	OverallHealth string                `json:"overallHealth"`
	Summary       NmxcInventorySummary  `json:"summary"`
	Domains       []NmxcDomainInventory `json:"domains"`
}

// GetNmxcInventory reads the fabric-wide NMX-C domain/GPU inventory and
// health snapshot. OverallHealth is HEALTHY if every domain is ACTIVE,
// DEGRADED if any is RECONNECTING, UNHEALTHY if any is DEGRADED.
func (c *APIClient) GetNmxcInventory(ctx context.Context, fabricName string) (*NmxcInventory, error) {
	var out NmxcInventory
	if _, err := doFMJSON(ctx, c, http.MethodGet, fmPath("fabrics", fabricName, "nmxc", "inventory"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// --------------------------------------------------------- domain actions ---

// NmxcDomainActionResult is the body of a successful reset or factory-reset.
// BackupApplied is only populated by factory-reset, and is itself a string
// containing JSON (the raw proto serialization of the restored static
// config), not a nested object.
type NmxcDomainActionResult struct {
	DomainID      string `json:"domainId"`
	Action        string `json:"action"`
	Message       string `json:"message"`
	BackupApplied string `json:"backupApplied,omitempty"`
}

// ResetNmxcDomain triggers manual reconnection of a DEGRADED domain (POST
// /api/nmxc/domains/{id}/reset). FM refuses (409) if the domain isn't
// currently DEGRADED, and 404s if the domain id isn't registered anywhere.
// This only kicks off the retry; there is no operation to poll - re-read
// GetNmxcInventory to see the result.
func (c *APIClient) ResetNmxcDomain(ctx context.Context, domainID string) (*NmxcDomainActionResult, error) {
	var out NmxcDomainActionResult
	if _, err := doFMJSON(ctx, c, http.MethodPost, fmPath("api", "nmxc", "domains", domainID, "reset"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FactoryResetNmxcDomain runs a full FactoryReset on the NMX-C controller for
// a domain: every partition on the controller is deleted and FM's saved
// static config is re-applied. Destructive. Blocks until the controller is
// back to ACTIVE or the attempt fails (POST
// /api/nmxc/domains/{id}/factory-reset).
func (c *APIClient) FactoryResetNmxcDomain(ctx context.Context, domainID string) (*NmxcDomainActionResult, error) {
	var out NmxcDomainActionResult
	if _, err := doFMJSON(ctx, c, http.MethodPost, fmPath("api", "nmxc", "domains", domainID, "factory-reset"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

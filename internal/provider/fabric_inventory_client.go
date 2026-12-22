package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// This file holds the client methods for a fabric's pre-deploy device
// inventory (the `inventory` table FM derives Day-0 config from) and for
// narrow, partial edits to fabric-level settings. These are genuinely
// separate FM operations on separate tables - see EditInventoryData vs
// EditFabricData below.

// InventoryDevice is one device row, as both read (GET) and written
// (editInventoryData's full-replace PATCH) use it. Password is write-only:
// Fabric Manager never returns a stored password in a GET response, and a
// blank/omitted Password on write leaves that hostname's existing stored
// password in place (matched by hostname+fabricName) rather than clearing it.
type InventoryDevice struct {
	IPAddress     string `json:"ipAddress"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	Hostname      string `json:"hostname"`
	DeviceType    string `json:"deviceType,omitempty"`
	DeviceRole    string `json:"deviceRole,omitempty"`
	Sku           string `json:"sku,omitempty"`
	InterfaceData string `json:"interfaceData,omitempty"`
	Status        string `json:"status,omitempty"`
	FabricName    string `json:"fabricName"`
	// ExecuteConfig: FM only special-cases the literal value "no" (skip config
	// push, topology-only device); any other value means "configure normally".
	ExecuteConfig string `json:"executeConfig,omitempty"`
	UfmSystemName string `json:"ufmSystemName,omitempty"`
}

// GetInventoryByFabricName reads a fabric's pre-deploy device inventory (GET
// /getInventoryByFabricName/{name}). Returns an empty list (not 404) for an
// unknown fabric name.
func (c *APIClient) GetInventoryByFabricName(ctx context.Context, fabricName string) ([]InventoryDevice, error) {
	var out []InventoryDevice
	if _, err := doFMJSON(ctx, c, http.MethodGet, fmPath("getInventoryByFabricName", fabricName), nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// EditInventoryData replaces a fabric's ENTIRE device inventory in one call
// (PATCH /fabrics/{fabric}/editInventoryData): Fabric Manager deletes every
// existing row for the fabric and inserts the posted list as brand-new rows.
// This is the only safe reconciling primitive among FM's inventory-write
// APIs (addInventoryData/updateInventoryData have no upsert guarantee and can
// silently no-op or duplicate) - always send the FULL desired device list,
// never a partial one. Every device's FabricName must equal fabricName: FM
// does not cross-check it against the path, so a mismatch silently
// misattributes that device. An empty list is rejected (400); use
// DeleteInventoryByHostnames to shrink down to zero.
func (c *APIClient) EditInventoryData(ctx context.Context, fabricName string, devices []InventoryDevice) error {
	_, _, err := c.doFM(ctx, http.MethodPatch, fmPath("fabrics", fabricName, "editInventoryData"), nil, devices, "")
	return err
}

// InventoryDeleteResult is the body of DELETE /fabrics/{fabric}/inventory,
// returned for both success and partial-match responses.
type InventoryDeleteResult struct {
	NotFound []string `json:"notFound"`
	Message  string   `json:"message"`
}

// maxInventoryDeleteHostnames mirrors Fabric Manager's own limit.
const maxInventoryDeleteHostnames = 200

// DeleteInventoryByHostnames removes specific devices from a fabric's
// inventory by hostname (DELETE /fabrics/{fabric}/inventory), without
// touching the rest. Hostnames FM didn't find are reported in NotFound
// without failing the call - including when none matched at all (a 404
// there is treated as an already-done delete, not an error), so this is safe
// to call during an idempotent destroy. Chunks requests over
// maxInventoryDeleteHostnames.
func (c *APIClient) DeleteInventoryByHostnames(ctx context.Context, fabricName string, hostnames []string) (*InventoryDeleteResult, error) {
	all := &InventoryDeleteResult{}
	for start := 0; start < len(hostnames); start += maxInventoryDeleteHostnames {
		end := start + maxInventoryDeleteHostnames
		if end > len(hostnames) {
			end = len(hostnames)
		}
		res, err := c.deleteInventoryChunk(ctx, fabricName, hostnames[start:end])
		if err != nil {
			return nil, err
		}
		all.NotFound = append(all.NotFound, res.NotFound...)
		all.Message = res.Message
	}
	return all, nil
}

func (c *APIClient) deleteInventoryChunk(ctx context.Context, fabricName string, hostnames []string) (*InventoryDeleteResult, error) {
	u := strings.TrimRight(c.Endpoint, "/") + "/" + fmPath("fabrics", fabricName, "inventory")
	raw, status, err := c.doRequestRawWithHeaders(ctx, http.MethodDelete, u, hostnames, 60*time.Minute, map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK, http.StatusMultiStatus, http.StatusNotFound:
		var out InventoryDeleteResult
		if jsonErr := json.Unmarshal(raw, &out); jsonErr == nil {
			return &out, nil
		}
	}
	return nil, parseFMError(status, raw)
}

// --------------------------------------------------------- fabric settings ---

// FabricSettingsUpdate is a partial PATCH body for /fabrics/{fabric}/editFabricData.
// Every field is a pointer: nil means "don't touch". This client only
// exposes a narrow, low-risk subset of the ~30 fields that endpoint accepts -
// the rest (gateway mode, NOS types, EVPN-MH, NVCM/NICo ownership, etc.) have
// gated business rules (rejected once Day-0 has started, license checks,
// mode-change guards) that this provider does not model.
type FabricSettingsUpdate struct {
	Description *string `json:"description,omitempty"`
	// Cnpq is the fabric-level ECN "cnp queue" setting (default "ucq6" on a
	// new fabric). Not a separate endpoint - just one more field here.
	Cnpq         *string `json:"cnpq,omitempty"`
	NumOfSus     *int64  `json:"numOfSus,omitempty"`
	MaxNumOfSus  *int64  `json:"maxNumOfSus,omitempty"`
}

// EditFabricData partially updates fabric-level settings (PATCH
// /fabrics/{fabric}/editFabricData) - it edits the `fabrics` table row only,
// and never touches device inventory (see EditInventoryData for that).
// Fields left nil in update are untouched server-side.
func (c *APIClient) EditFabricData(ctx context.Context, fabricName string, update FabricSettingsUpdate) error {
	_, _, err := c.doFM(ctx, http.MethodPatch, fmPath("fabrics", fabricName, "editFabricData"), nil, update, "")
	return err
}

// -------------------------------------------------- UFM port/host inventory ---

// InventoryPort is one allocatable port on a UFM-fabric host.
type InventoryPort struct {
	PortGuid        string `json:"portGuid"`
	Dname           string `json:"dname"`
	PortName        string `json:"portName"`
	PortState       string `json:"portState"`
	LinkSpeedActive string `json:"linkSpeedActive"`
	TenantID        int64  `json:"tenantId"`
	TenantName      string `json:"tenantName"`
	PkeyValue       string `json:"pkeyValue"`
	Allocated       bool   `json:"allocated"`
	AllocatedAt     string `json:"allocatedAt"`
	LastSyncedAt    string `json:"lastSyncedAt"`
}

// InventoryPortHost is one host's ports on a UFM fabric.
type InventoryPortHost struct {
	Hostname             string          `json:"hostname"`
	UfmSystemName        string          `json:"ufmSystemName"`
	IPAddress            string          `json:"ipAddress"`
	SystemGuid           string          `json:"systemGuid"`
	PortCount            int64           `json:"portCount"`
	AvailableCount       int64           `json:"availableCount"`
	AllocatedCount       int64           `json:"allocatedCount"`
	LastConfiguredTenant string          `json:"lastConfiguredTenant"`
	Ports                []InventoryPort `json:"ports"`
}

// InventoryPorts is the body of GET /fabrics/{fabric}/inventoryPorts.
type InventoryPorts struct {
	FabricName         string              `json:"fabricName"`
	HostCount          int64               `json:"hostCount"`
	TotalPortCount      int64              `json:"totalPortCount"`
	AvailablePortCount int64               `json:"availablePortCount"`
	AllocatedPortCount int64               `json:"allocatedPortCount"`
	Hosts              []InventoryPortHost `json:"hosts"`
}

// GetInventoryPorts reads per-host port allocation for a UFM/InfiniBand
// fabric (GET /fabrics/{fabric}/inventoryPorts). Errors with NOT_UFM_FABRIC
// on a non-UFM fabric - gate on fabric type before calling.
func (c *APIClient) GetInventoryPorts(ctx context.Context, fabricName string) (*InventoryPorts, error) {
	var out InventoryPorts
	if _, err := doFMJSON(ctx, c, http.MethodGet, fmPath("fabrics", fabricName, "inventoryPorts"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// InventoryHost is one host as reported live by UFM.
type InventoryHost struct {
	SystemGuid string `json:"systemGuid"`
	Hostname   string `json:"hostname"`
	IPAddress  string `json:"ipAddress"`
	State      string `json:"state"`
	Vendor     string `json:"vendor"`
	Role       string `json:"role"`
	Type       string `json:"type"`
	PortCount  int64  `json:"portCount"`
}

// InventoryHosts is the body of GET /fabrics/{fabric}/inventoryHosts.
type InventoryHosts struct {
	FabricName string          `json:"fabricName"`
	Timestamp  string          `json:"timestamp"`
	HostCount  int64           `json:"hostCount"`
	Source     string          `json:"source"`
	Hosts      []InventoryHost `json:"hosts"`
}

// GetInventoryHosts queries UFM live (not FM's local DB) for a fabric's
// current hosts (GET /fabrics/{fabric}/inventoryHosts) - useful before an
// inventory sync has populated anything. Errors with NOT_UFM_FABRIC on a
// non-UFM fabric. Expect this call's latency/availability to track the live
// UFM appliance, unlike GetInventoryByFabricName/GetInventoryPorts which only
// read Fabric Manager's own DB.
func (c *APIClient) GetInventoryHosts(ctx context.Context, fabricName string) (*InventoryHosts, error) {
	var out InventoryHosts
	if _, err := doFMJSON(ctx, c, http.MethodGet, fmPath("fabrics", fabricName, "inventoryHosts"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// This file holds the client for Fabric Manager's NetOps API: VLAN creation, VLAN
// membership and port state on a single switch (Cumulus, Arista EOS or SONiC).
//
//	POST /netops/{ip}          {"action": "vlan|vlanmember|portchange", "params": {...}}
//	GET  /netops/{ip}/vlans    the VLANs and per-port VLAN membership of the switch
//
// Both are synchronous. A request that the switch refuses or fails comes back as a
// non-2xx response whose body names the reason per switch; parseFMError carries that
// into the error.

const (
	netOpsActionVlan       = "vlan"
	netOpsActionVlanMember = "vlanmember"

	netOpsTaggingTrunk  = "trunk"
	netOpsTaggingAccess = "access"
)

// NetOpsDeviceOutcome is what a NetOps request did on one switch.
type NetOpsDeviceOutcome struct {
	IPAddress string `json:"ipAddress"`
	NOS       string `json:"nos"`
	Success   bool   `json:"success"`
	Refused   bool   `json:"refused"`
	Message   string `json:"message"`
}

// NetOpsResult is the body of a successful NetOps response.
type NetOpsResult struct {
	Success bool                  `json:"success"`
	Message string                `json:"message"`
	Devices []NetOpsDeviceOutcome `json:"devices"`
}

// DevicePortVlan is one port's VLAN membership.
type DevicePortVlan struct {
	Name          string  `json:"name"`
	Mode          string  `json:"mode"`
	AccessVlan    *int64  `json:"accessVlan"`
	TrunkVlans    []int64 `json:"trunkVlans"`
	TrunkAllVlans bool    `json:"trunkAllVlans"`
	AdminState    string  `json:"adminState"`
}

// DeviceVlans is the VLANs and per-port VLAN membership of one switch.
type DeviceVlans struct {
	IPAddress string           `json:"ipAddress"`
	NOS       string           `json:"nos"`
	Vlans     []int64          `json:"vlans"`
	Ports     []DevicePortVlan `json:"ports"`
}

// HasVlan reports whether the switch has the VLAN.
func (d *DeviceVlans) HasVlan(id int64) bool {
	for _, v := range d.Vlans {
		if v == id {
			return true
		}
	}
	return false
}

// portMatches reports whether a port as the user wrote it is the port the switch
// names. A bare number is the front panel port of that number, whatever the NOS
// calls it (Ethernet1 on SONiC and EOS, swp1 on Cumulus).
func portMatches(given, onDevice string) bool {
	given = strings.TrimSpace(given)
	if strings.EqualFold(given, onDevice) {
		return true
	}
	if _, err := strconv.Atoi(given); err == nil {
		return strings.EqualFold(onDevice, "Ethernet"+given) || strings.EqualFold(onDevice, "swp"+given)
	}
	return false
}

// MembersOf lists the ports that explicitly carry the VLAN in the tagging mode.
// A trunk with no VLAN list carries every VLAN and is not listed.
func (d *DeviceVlans) MembersOf(vlanID int64, tagging string) []string {
	var out []string
	for _, p := range d.Ports {
		if tagging == netOpsTaggingTrunk {
			for _, v := range p.TrunkVlans {
				if v == vlanID {
					out = append(out, p.Name)
					break
				}
			}
		} else if p.AccessVlan != nil && *p.AccessVlan == vlanID {
			out = append(out, p.Name)
		}
	}
	return out
}

// NetOps: POST /netops/{ip}. Returns an error carrying the switch's own reason
// when the request is refused or fails.
func (c *APIClient) NetOps(ctx context.Context, deviceIP, action string, params map[string]any) (*NetOpsResult, error) {
	body := map[string]any{"action": action, "params": params}
	raw, _, err := c.doFM(ctx, http.MethodPost, fmPath("netops", deviceIP), nil, body, "")
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	// Fabric Manager before structured NetOps results answered a bare true/false, and
	// answered false with HTTP 200 for a failure, without saying why.
	switch string(trimmed) {
	case "true":
		return &NetOpsResult{Success: true}, nil
	case "false":
		return nil, fmt.Errorf("Fabric Manager reported that the %s request failed on %s but gave no reason; "+
			"it is an older version without structured NetOps results, so check its log", action, deviceIP)
	}
	var out NetOpsResult
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, fmt.Errorf("decode POST netops/%s response: %w (body=%s)", deviceIP, err, apiErrorBody(raw))
	}
	return &out, nil
}

// CreateVlan creates the VLAN on the switch; one that already exists is left as is.
func (c *APIClient) CreateVlan(ctx context.Context, deviceIP string, vlanID int64) error {
	_, err := c.NetOps(ctx, deviceIP, netOpsActionVlan, map[string]any{"vlanId": vlanID, "operation": "create"})
	return err
}

// DeleteVlan deletes the VLAN; Fabric Manager refuses while ports or an SVI still use it.
func (c *APIClient) DeleteVlan(ctx context.Context, deviceIP string, vlanID int64) error {
	_, err := c.NetOps(ctx, deviceIP, netOpsActionVlan, map[string]any{"vlanId": vlanID, "operation": "delete"})
	return err
}

// VlanMembers adds ports to, removes them from, or sets the exact ports of a VLAN.
// operation is "add", "remove" or "set"; set makes the given ports the only members
// in that tagging mode.
func (c *APIClient) VlanMembers(ctx context.Context, deviceIP string, vlanID int64, tagging, operation string, ports []string) error {
	_, err := c.NetOps(ctx, deviceIP, netOpsActionVlanMember, map[string]any{
		"vlanId":      vlanID,
		"operation":   operation,
		"taggingMode": tagging,
		"memberPorts": strings.Join(ports, ","),
	})
	return err
}

// GetDeviceVlans: GET /netops/{ip}/vlans, read from the switch itself.
func (c *APIClient) GetDeviceVlans(ctx context.Context, deviceIP string) (*DeviceVlans, error) {
	var out DeviceVlans
	if _, err := doFMJSON(ctx, c, http.MethodGet, fmPath("netops", deviceIP, "vlans"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

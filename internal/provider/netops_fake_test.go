package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// fakeSwitch is one switch behind the fake FM's NetOps API. It mirrors what the real
// planners do that the provider relies on: every operation is idempotent, membership
// needs an existing VLAN and existing ports, a VLAN in use cannot be deleted, and
// "set" makes the listed ports the only members of the VLAN in that tagging mode.
// Refusals answer 422 and failures 502, both with the per-switch reason in the body.
type fakeSwitch struct {
	nos   string
	vlans map[int64]bool
	ports map[string]*fakePort
}

type fakePort struct {
	access int64
	trunk  map[int64]bool
	down   bool
}

func newFakeSwitch(nos string, portNames ...string) *fakeSwitch {
	s := &fakeSwitch{nos: nos, vlans: map[int64]bool{}, ports: map[string]*fakePort{}}
	for _, n := range portNames {
		s.ports[n] = &fakePort{trunk: map[int64]bool{}}
	}
	return s
}

func (s *fakeSwitch) portNamed(given string) (string, bool) {
	for name := range s.ports {
		if portMatches(given, name) {
			return name, true
		}
	}
	return "", false
}

func (s *fakeSwitch) members(vlan int64, tagged bool) []string {
	var out []string
	for name, p := range s.ports {
		if (tagged && p.trunk[vlan]) || (!tagged && p.access == vlan) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func netOpsReply(w http.ResponseWriter, ip, nos string, ok, refused bool, msg string) {
	status := http.StatusOK
	if !ok {
		status = http.StatusBadGateway
		if refused {
			status = http.StatusUnprocessableEntity
		}
	}
	summary := "NetOps succeeded."
	if !ok {
		summary = "NetOps failed on 1 of 1 switch(es)."
	}
	writeJSON(w, status, map[string]any{
		"success": ok, "message": summary,
		"devices": []map[string]any{{"ipAddress": ip, "nos": nos, "success": ok, "refused": refused, "message": msg}},
	})
}

func (f *fakeFM) serveNetOps(w http.ResponseWriter, r *http.Request, parts []string, raw []byte) {
	ip := parts[1]
	sw, known := f.netops[ip]
	if !known {
		writeJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "No such device: " + ip, "devices": []any{}})
		return
	}
	if r.Method == http.MethodGet && len(parts) == 3 && parts[2] == "vlans" {
		var vlans []int64
		for v := range sw.vlans {
			vlans = append(vlans, v)
		}
		sort.Slice(vlans, func(i, j int) bool { return vlans[i] < vlans[j] })
		var names []string
		for n := range sw.ports {
			names = append(names, n)
		}
		sort.Strings(names)
		ports := []map[string]any{}
		for _, n := range names {
			p := sw.ports[n]
			var trunk []int64
			for v := range p.trunk {
				trunk = append(trunk, v)
			}
			sort.Slice(trunk, func(i, j int) bool { return trunk[i] < trunk[j] })
			var access any
			mode := "none"
			if p.access != 0 {
				access, mode = p.access, "access"
			}
			if len(trunk) > 0 {
				mode = "trunk"
			}
			admin := "up"
			if p.down {
				admin = "down"
			}
			ports = append(ports, map[string]any{"name": n, "mode": mode, "accessVlan": access, "trunkVlans": trunk, "trunkAllVlans": false, "adminState": admin})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ipAddress": ip, "nos": sw.nos, "vlans": vlans, "ports": ports})
		return
	}
	if r.Method != http.MethodPost || len(parts) != 2 {
		writeJSON(w, http.StatusNotFound, envelopeErr("NOT_FOUND", "no fake route for "+r.Method+" "+r.URL.Path))
		return
	}
	var req struct {
		Action string         `json:"action"`
		Params map[string]any `json:"params"`
	}
	_ = json.Unmarshal(raw, &req)
	vlanF, _ := req.Params["vlanId"].(float64)
	vlan := int64(vlanF)
	if vlan < 1 || vlan > 4094 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": fmt.Sprintf("vlanId must be one VLAN from 1 to 4094, not '%v'.", req.Params["vlanId"]), "devices": []any{}})
		return
	}
	op, _ := req.Params["operation"].(string)
	refuse := func(msg string) { netOpsReply(w, ip, sw.nos, false, true, msg) }

	switch req.Action {
	case "vlan":
		switch op {
		case "create":
			sw.vlans[vlan] = true
		case "delete":
			if !sw.vlans[vlan] {
				break
			}
			var users []string
			for n, p := range sw.ports {
				if p.trunk[vlan] || p.access == vlan {
					users = append(users, n)
				}
			}
			if len(users) > 0 {
				sort.Strings(users)
				refuse(fmt.Sprintf("VLAN %d is still used by %v; remove them first.", vlan, users))
				return
			}
			delete(sw.vlans, vlan)
		}
	case "vlanmember":
		mode, _ := req.Params["taggingMode"].(string)
		tagged := mode == "trunk"
		var given []string
		for _, p := range strings.Split(fmt.Sprint(req.Params["memberPorts"]), ",") {
			if p = strings.TrimSpace(p); p != "" {
				given = append(given, p)
			}
		}
		var names []string
		for _, g := range given {
			n, ok := sw.portNamed(g)
			if !ok {
				refuse(fmt.Sprintf("No such port on the switch: [%s].", g))
				return
			}
			names = append(names, n)
		}
		if op == "set" {
			for _, m := range sw.members(vlan, tagged) {
				keep := false
				for _, n := range names {
					keep = keep || n == m
				}
				if !keep {
					sw.setMember(m, vlan, tagged, false)
				}
			}
			op = "add"
		}
		if op == "add" && !sw.vlans[vlan] {
			refuse(fmt.Sprintf("VLAN %d does not exist; create it first.", vlan))
			return
		}
		for _, n := range names {
			sw.setMember(n, vlan, tagged, op == "add")
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "Unsupported action type.", "devices": []any{}})
		return
	}
	netOpsReply(w, ip, sw.nos, true, false, "Applied.")
}

func (s *fakeSwitch) setMember(port string, vlan int64, tagged, add bool) {
	p := s.ports[port]
	switch {
	case tagged && add:
		p.trunk[vlan] = true
	case tagged:
		delete(p.trunk, vlan)
	case add:
		p.access = vlan
	case p.access == vlan:
		p.access = 0
	}
}

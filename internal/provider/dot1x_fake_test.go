package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// fakeDot1xState is the fake Fabric Manager's 802.1X and tenant data. It
// mirrors the SES_FM rules the provider depends on (Dot1xConfigService,
// Dot1xTenantModeService, Dot1xSessionService):
//   - GET config: 404 DOT1X_NOT_CONFIGURED without one, 404 NOT_FOUND for an unknown fabric
//   - PUT on an existing config, PATCH and DELETE need If-Match (428 without, 412 when stale)
//   - a change to the RADIUS server, timers or tx identity is disruptive: refused with 409
//     DISRUPTION_NOT_ACKNOWLEDGED while dynamic tenants exist, unless acknowledgeDisruption=true
//   - PATCH of radiusServer.address needs sharedSecret too
//   - DELETE is refused with 409 DYNAMIC_TENANTS_EXIST while dynamic tenants exist
//   - a dynamic tenant needs a config (409 DOT1X_NOT_CONFIGURED); the mode changes only while
//     the tenant has no servers (409 TENANT_HAS_ALLOCATED_SERVERS)
//   - sessions are paged with limit/cursor
type fakeDot1xState struct {
	configs  map[string]*fakeDot1xConfig // fabric -> config
	tenants  map[string]*fakeTenant      // fabric/tenant -> tenant
	sessions map[string][]Dot1xSession   // fabric -> sessions
	drift    map[string][]Dot1xLeafDrift // fabric -> leaves
	leaves   []string
}

type fakeDot1xConfig struct {
	Address, Secret, Vrf string
	AuthPort, AcctPort   int64
	Reauth               int64
	TimeoutIgnore        bool
	Tx                   Dot1xTxIdentity
	Lldp                 string
	Version              int64
}

type fakeTenant struct {
	Name, Description string
	MaxGpus           int64
	Mode              string
	Servers           []string
}

func (f *fakeFM) dot1xState() *fakeDot1xState {
	if f.dot1x == nil {
		f.dot1x = &fakeDot1xState{
			configs:  map[string]*fakeDot1xConfig{},
			tenants:  map[string]*fakeTenant{},
			sessions: map[string][]Dot1xSession{},
			drift:    map[string][]Dot1xLeafDrift{},
			leaves:   []string{"leaf1", "leaf2"},
		}
	}
	return f.dot1x
}

func (c *fakeDot1xConfig) view(st *fakeDot1xState, fabric string) map[string]any {
	total, dynamic := 0, 0
	for k, t := range st.tenants {
		if strings.HasPrefix(k, fabric+"/") {
			total++
			if t.Mode == "dynamic" {
				dynamic++
			}
		}
	}
	return map[string]any{
		"radiusServer": map[string]any{
			"address": c.Address, "sharedSecretSet": c.Secret != "",
			"authPort": c.AuthPort, "acctPort": c.AcctPort, "vrf": c.Vrf,
		},
		"reauthenticationInterval": c.Reauth,
		"reauthTimeoutIgnore":      c.TimeoutIgnore,
		"txIdentityRequest":        map[string]any{"enabled": c.Tx.Enabled, "delay": c.Tx.Delay, "interval": c.Tx.Interval},
		"preAuthLldp":              c.Lldp,
		"version":                  c.Version,
		"status": map[string]any{
			"state": "applied", "leavesTotal": len(st.leaves), "leavesApplied": len(st.leaves),
			"lastJobId": fmt.Sprintf("job-%d", c.Version), "lastAppliedAt": "2026-12-28T00:00:00Z",
		},
		"tenantCount":        total,
		"dynamicTenantCount": dynamic,
	}
}

func (st *fakeDot1xState) dynamicTenants(fabric string) int {
	n := 0
	for k, t := range st.tenants {
		if strings.HasPrefix(k, fabric+"/") && t.Mode == "dynamic" {
			n++
		}
	}
	return n
}

func (st *fakeDot1xState) job(action string, version int64) map[string]any {
	leaves := make([]map[string]any, 0, len(st.leaves))
	for _, l := range st.leaves {
		leaves = append(leaves, map[string]any{"hostname": l, "state": "applied"})
	}
	return map[string]any{
		"id": fmt.Sprintf("job-%d", version), "type": action, "state": "succeeded",
		"progress": map[string]any{"total": len(st.leaves), "succeeded": len(st.leaves)},
		"leaves":   leaves,
	}
}

func dot1xErr(w http.ResponseWriter, status int, code, msg string, details ...map[string]any) {
	body := envelopeErr(code, msg)
	if len(details) > 0 {
		body["data"] = map[string]any{"details": details}
	}
	writeJSON(w, status, body)
}

// checkIfMatch applies FM's If-Match rule; false means a response was written.
func checkIfMatch(w http.ResponseWriter, r *http.Request, version int64) bool {
	h := strings.TrimSpace(r.Header.Get("If-Match"))
	if h == "" {
		dot1xErr(w, http.StatusPreconditionRequired, "PRECONDITION_REQUIRED", "If-Match is required.")
		return false
	}
	if h == "*" {
		return true
	}
	h = strings.Trim(strings.TrimPrefix(h, "W/"), `"`)
	if h != strconv.FormatInt(version, 10) {
		dot1xErr(w, http.StatusPreconditionFailed, "PRECONDITION_FAILED",
			fmt.Sprintf("If-Match names version %s but the current version is %d.", h, version))
		return false
	}
	return true
}

func num(v any) (int64, bool) {
	f, ok := v.(float64)
	return int64(f), ok
}

// applyDot1xBody writes the fields present in body onto c.
func applyDot1xBody(c *fakeDot1xConfig, body map[string]any) {
	if rs, ok := body["radiusServer"].(map[string]any); ok {
		if v, ok := rs["address"].(string); ok {
			c.Address = v
		}
		if v, ok := rs["sharedSecret"].(string); ok {
			c.Secret = v
		}
		if v, ok := num(rs["authPort"]); ok {
			c.AuthPort = v
		}
		if v, ok := num(rs["acctPort"]); ok {
			c.AcctPort = v
		}
		if v, ok := rs["vrf"].(string); ok {
			c.Vrf = v
		}
	}
	if v, ok := num(body["reauthenticationInterval"]); ok {
		c.Reauth = v
	}
	if v, ok := body["reauthTimeoutIgnore"].(bool); ok {
		c.TimeoutIgnore = v
	}
	if tx, ok := body["txIdentityRequest"].(map[string]any); ok {
		if v, ok := tx["enabled"].(bool); ok {
			c.Tx.Enabled = v
		}
		if v, ok := num(tx["delay"]); ok {
			c.Tx.Delay = v
		}
		if v, ok := num(tx["interval"]); ok {
			c.Tx.Interval = v
		}
	}
	if v, ok := body["preAuthLldp"].(string); ok {
		c.Lldp = v
	}
}

func disruptive(a, b fakeDot1xConfig) bool {
	return a.Address != b.Address || a.Secret != b.Secret || a.AuthPort != b.AuthPort || a.AcctPort != b.AcctPort ||
		a.Vrf != b.Vrf || a.Reauth != b.Reauth || a.TimeoutIgnore != b.TimeoutIgnore || a.Tx != b.Tx
}

// serveDot1x answers the 802.1X and tenant routes; false when the path is not one of them.
// Called with f.mu held.
func (f *fakeFM) serveDot1x(w http.ResponseWriter, r *http.Request, parts []string, raw []byte) bool {
	if len(parts) < 3 || parts[0] != "fabrics" {
		return false
	}
	fabric := parts[1]
	isDot1x := parts[2] == "dot1x"
	isTenantRoute := parts[2] == "tenants" && (len(parts) == 3 || len(parts) == 4 ||
		(len(parts) == 5 && parts[4] == "allocation-mode") ||
		(len(parts) >= 6 && parts[4] == "dot1x"))
	if !isDot1x && !isTenantRoute {
		return false
	}
	if !f.fabrics[fabric] {
		dot1xErr(w, http.StatusNotFound, "NOT_FOUND", "Fabric '"+fabric+"' does not exist.")
		return true
	}
	st := f.dot1xState()
	var body map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	if isDot1x {
		f.serveDot1xFabric(w, r, st, fabric, parts[3:], body)
	} else {
		f.serveFakeTenant(w, r, st, fabric, parts[3:], body)
	}
	return true
}

func (f *fakeFM) serveDot1xFabric(w http.ResponseWriter, r *http.Request, st *fakeDot1xState, fabric string, rest []string, body map[string]any) {
	route := r.Method + " " + strings.Join(rest, "/")
	cfg := st.configs[fabric]
	notConfigured := func() {
		dot1xErr(w, http.StatusNotFound, "DOT1X_NOT_CONFIGURED", "Fabric '"+fabric+"' has no 802.1X configuration.")
	}
	ack := r.URL.Query().Get("acknowledgeDisruption") == "true"

	switch route {
	case "GET config":
		if cfg == nil {
			notConfigured()
			return
		}
		writeJSON(w, http.StatusOK, envelopeOK(cfg.view(st, fabric)))

	case "PUT config":
		rs, _ := body["radiusServer"].(map[string]any)
		var details []map[string]any
		if rs == nil || rs["address"] == nil {
			details = append(details, map[string]any{"field": "radiusServer.address", "reason": "is required"})
		}
		if rs == nil || rs["sharedSecret"] == nil {
			details = append(details, map[string]any{"field": "radiusServer.sharedSecret", "reason": "is required"})
		}
		if len(details) > 0 {
			dot1xErr(w, http.StatusBadRequest, "VALIDATION_FAILED", "The request is invalid.", details...)
			return
		}
		next := fakeDot1xConfig{AuthPort: 1812, AcctPort: 1813, Vrf: "mgmt", Reauth: 60, TimeoutIgnore: true,
			Tx: Dot1xTxIdentity{Enabled: true, Delay: 1, Interval: 1}, Lldp: "both"}
		created := cfg == nil
		if !created {
			if !checkIfMatch(w, r, cfg.Version) {
				return
			}
			next.Version = cfg.Version
		}
		applyDot1xBody(&next, body)
		if !created && disruptive(*cfg, next) && !ack && st.dynamicTenants(fabric) > 0 {
			dot1xErr(w, http.StatusConflict, "DISRUPTION_NOT_ACKNOWLEDGED", "Repeat the request with acknowledgeDisruption=true.")
			return
		}
		next.Version++
		st.configs[fabric] = &next
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		data := map[string]any{"config": next.view(st, fabric), "job": st.job("apply", next.Version)}
		if next.Reauth == 0 {
			data["warnings"] = []map[string]any{{"code": "REAUTH_DISABLED", "field": "reauthenticationInterval", "message": "0 disables re-authentication"}}
		}
		writeJSON(w, status, envelopeOK(data))

	case "PATCH config":
		if cfg == nil {
			notConfigured()
			return
		}
		if !checkIfMatch(w, r, cfg.Version) {
			return
		}
		next := *cfg
		if rs, ok := body["radiusServer"].(map[string]any); ok {
			if a, ok := rs["address"].(string); ok && a != cfg.Address && rs["sharedSecret"] == nil {
				dot1xErr(w, http.StatusBadRequest, "VALIDATION_FAILED", "The request is invalid.",
					map[string]any{"field": "radiusServer.sharedSecret", "reason": "is required when radiusServer.address changes"})
				return
			}
		}
		applyDot1xBody(&next, body)
		if disruptive(*cfg, next) && !ack && st.dynamicTenants(fabric) > 0 {
			dot1xErr(w, http.StatusConflict, "DISRUPTION_NOT_ACKNOWLEDGED", "Repeat the request with acknowledgeDisruption=true.")
			return
		}
		next.Version++
		st.configs[fabric] = &next
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{"config": next.view(st, fabric), "job": st.job("apply", next.Version)}))

	case "DELETE config":
		if cfg == nil {
			notConfigured()
			return
		}
		if !checkIfMatch(w, r, cfg.Version) {
			return
		}
		if st.dynamicTenants(fabric) > 0 {
			dot1xErr(w, http.StatusConflict, "DYNAMIC_TENANTS_EXIST", "Fabric '"+fabric+"' has dynamic tenants.")
			return
		}
		delete(st.configs, fabric)
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{"config": nil, "job": st.job("delete", cfg.Version)}))

	case "POST config/sync":
		if cfg == nil {
			notConfigured()
			return
		}
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{"config": cfg.view(st, fabric), "job": st.job("sync", cfg.Version)}))

	case "GET config/drift":
		if cfg == nil {
			notConfigured()
			return
		}
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{"leaves": st.drift[fabric]}))

	case "GET sessions":
		f.writeSessionPage(w, r, st.sessions[fabric], "")

	case "GET radius-export":
		clients := []map[string]any{}
		for _, l := range st.leaves {
			clients = append(clients, map[string]any{"hostname": l, "nasIpAddress": "10.0.0." + l[len(l)-1:], "nasIdentifier": l})
		}
		mappings := []map[string]any{}
		for _, s := range st.sessions[fabric] {
			if s.TenantName != "" {
				mappings = append(mappings, map[string]any{"nasIdentifier": s.Hostname, "nasPortId": s.Interface,
					"vrfName": s.ExpectedVrf, "tenantName": s.TenantName, "serverName": s.ServerName})
			}
		}
		if r.URL.Query().Get("format") == "freeradius" {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, "# FreeRADIUS export for %s\nclient leaf1 {\n}\n", fabric)
			return
		}
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{
			"vendor":  map[string]any{"name": "Nvidia", "id": 5703, "attribute": "Nvidia-VRF-Name", "attributeId": 2, "type": "string"},
			"clients": clients, "portMappings": mappings,
		}))

	default:
		dot1xErr(w, http.StatusNotFound, "NOT_FOUND", "no fake route for "+route)
	}
}

// writeSessionPage serves sessions (filtered by tenant when set) with FM's limit/cursor paging.
func (f *fakeFM) writeSessionPage(w http.ResponseWriter, r *http.Request, all []Dot1xSession, tenant string) {
	q := r.URL.Query()
	var match []Dot1xSession
	for _, s := range all {
		if (tenant == "" || s.TenantName == tenant) &&
			(q.Get("hostname") == "" || s.Hostname == q.Get("hostname")) &&
			(q.Get("state") == "" || s.State == q.Get("state")) &&
			(tenant != "" || q.Get("includeUnallocated") == "true" || s.TenantName != "") {
			match = append(match, s)
		}
	}
	limit := 100
	if v, err := strconv.Atoi(q.Get("limit")); err == nil {
		if v < 1 || v > 500 {
			dot1xErr(w, http.StatusBadRequest, "VALIDATION_FAILED", "limit must be an integer between 1 and 500")
			return
		}
		limit = v
	}
	start, _ := strconv.Atoi(q.Get("cursor"))
	end := start + limit
	if end > len(match) {
		end = len(match)
	}
	page := map[string]any{"sessions": match[start:end], "total": len(match)}
	if end < len(match) {
		page["nextCursor"] = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, envelopeOK(page))
}

func (f *fakeFM) serveFakeTenant(w http.ResponseWriter, r *http.Request, st *fakeDot1xState, fabric string, rest []string, body map[string]any) {
	if len(rest) == 0 {
		if r.Method != http.MethodPost {
			dot1xErr(w, http.StatusNotFound, "NOT_FOUND", "no fake route")
			return
		}
		name, _ := body["tenantName"].(string)
		mode := "static"
		if m, ok := body["allocationMode"].(string); ok {
			mode = m
		}
		if mode == "dynamic" && st.configs[fabric] == nil {
			dot1xErr(w, http.StatusConflict, "DOT1X_NOT_CONFIGURED", "Fabric '"+fabric+"' has no 802.1X configuration.")
			return
		}
		maxGpus, _ := num(body["maxGpusAllowed"])
		desc, _ := body["description"].(string)
		st.tenants[fabric+"/"+name] = &fakeTenant{Name: name, Description: desc, MaxGpus: maxGpus, Mode: mode}
		writeJSON(w, http.StatusCreated, map[string]any{"tenant": map[string]any{"name": name, "description": desc, "maxGpusAllowed": maxGpus}})
		return
	}
	key := fabric + "/" + rest[0]
	t := st.tenants[key]
	if t == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("Tenant does not exist."))
		return
	}
	switch {
	case len(rest) == 1 && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"tenant": map[string]any{
			"name": t.Name, "description": t.Description, "maxGpusAllowed": t.MaxGpus,
			"allotedGpus": strings.Join(t.Servers, ","), "allocationMode": t.Mode,
		}})
	case len(rest) == 1 && r.Method == http.MethodDelete:
		delete(st.tenants, key)
		writeJSON(w, http.StatusOK, map[string]any{"status": "success"})
	case len(rest) == 2 && rest[1] == "allocation-mode" && r.Method == http.MethodPatch:
		mode, _ := body["allocationMode"].(string)
		if mode != "static" && mode != "dynamic" {
			dot1xErr(w, http.StatusBadRequest, "VALIDATION_FAILED", "allocationMode must be static or dynamic")
			return
		}
		if len(t.Servers) > 0 {
			dot1xErr(w, http.StatusConflict, "TENANT_HAS_ALLOCATED_SERVERS", "Tenant '"+t.Name+"' has allocated servers.")
			return
		}
		if mode == "dynamic" && st.configs[fabric] == nil {
			dot1xErr(w, http.StatusConflict, "DOT1X_NOT_CONFIGURED", "Fabric '"+fabric+"' has no 802.1X configuration.")
			return
		}
		t.Mode = mode
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{"fabricName": fabric, "tenantName": t.Name, "allocationMode": mode}))
	case len(rest) == 3 && rest[2] == "sessions" && r.Method == http.MethodGet:
		f.writeSessionPage(w, r, st.sessions[fabric], t.Name)
	case len(rest) == 3 && rest[2] == "reauthenticate" && r.Method == http.MethodPost:
		if t.Mode != "dynamic" {
			dot1xErr(w, http.StatusConflict, "ALLOCATION_MODE_NOT_ALLOWED", "Tenant '"+t.Name+"' is static.")
			return
		}
		var ports []map[string]any
		for _, s := range st.sessions[fabric] {
			if s.TenantName == t.Name {
				ports = append(ports, map[string]any{"hostname": s.Hostname, "interface": s.Interface,
					"macAddress": s.MacAddress, "result": "deauthenticated"})
			}
		}
		if want, ok := body["ports"].([]any); ok {
			ports = nil
			for _, p := range want {
				pm := p.(map[string]any)
				ports = append(ports, map[string]any{"hostname": pm["hostname"], "interface": pm["interface"], "result": "deauthenticated"})
			}
		}
		writeJSON(w, http.StatusOK, envelopeOK(map[string]any{"tenantName": t.Name, "deauthenticated": len(ports),
			"skipped": 0, "failed": 0, "ports": ports}))
	default:
		dot1xErr(w, http.StatusNotFound, "NOT_FOUND", "no fake route")
	}
}

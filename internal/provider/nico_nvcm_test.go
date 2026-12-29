package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// fakeNicoNvcm is a stateful stand-in for the apiserver's NICo/NVCM relay of
// one fabric ("f1").
type fakeNicoNvcm struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	sites    []NicoSite // nil: an FM without site support
	nicoOK   bool
	nico     *NicoConnection
	machines []NicoMachine
	mapping  map[string]string
	nvcm     *NvcmConnection
	nvcmFail bool
	location string
	calls    []string
	bodies   map[string]map[string]any
}

func newFakeNicoNvcm(t *testing.T) *fakeNicoNvcm {
	f := &fakeNicoNvcm{
		t:       t,
		nicoOK:  true,
		sites:   []NicoSite{{ID: "site-a", Name: "Site A", Status: "Registered"}},
		mapping: map[string]string{},
		bodies:  map[string]map[string]any{},
	}
	s1, s2 := "SN1", "SN2"
	f.machines = []NicoMachine{{MachineID: "m-1", Serial: &s1, HasDpu: true}, {MachineID: "m-2", Serial: &s2, HasDpu: true}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeNicoNvcm) reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeNicoNvcm) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	p := strings.TrimPrefix(r.URL.Path, "/api/config/fabrics/f1/")
	key := r.Method + " " + p
	f.calls = append(f.calls, key)
	var body map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
		f.bodies[key] = body
	}
	if r.Header.Get("Authorization") != "test-token" {
		f.reply(w, 401, map[string]any{"message": "no token"})
		return
	}

	switch {
	case key == "POST nico/test":
		if !f.nicoOK {
			f.reply(w, 200, map[string]any{"success": false, "message": "invalid client credentials"})
			return
		}
		out := map[string]any{"success": true, "message": "Connected to NICo"}
		if f.sites != nil {
			out["sites"] = f.sites
		}
		f.reply(w, 200, out)
	case key == "PUT nico/config":
		var c NicoConnection
		_ = json.Unmarshal(raw, &c)
		if c.ClientSecret == "" && f.nico != nil {
			c.ClientSecret = f.nico.ClientSecret
		}
		if c.SiteID == "" && f.nico != nil {
			c.SiteID = f.nico.SiteID
		}
		if f.nico != nil && f.nico.SiteID != c.SiteID {
			f.mapping = map[string]string{} // another site's machines
		}
		f.nico = &c
		f.reply(w, 200, map[string]any{"success": true})
	case key == "GET nico/config":
		if f.nico == nil {
			f.reply(w, 200, map[string]any{"configured": false, "config": nil})
			return
		}
		c := *f.nico
		f.reply(w, 200, map[string]any{"configured": true, "config": map[string]any{
			"enabled": c.Enabled, "apiUrl": c.APIURL, "tokenUrl": c.TokenURL, "clientId": c.ClientID,
			"providerOrg": c.ProviderOrg, "tenantOrg": c.TenantOrg, "siteId": c.SiteID, "clientSecretConfigured": true,
		}})
	case key == "GET nico/machines":
		if f.nico == nil {
			f.reply(w, 409, map[string]any{"error": map[string]any{"code": "NICO_NOT_CONFIGURED", "message": "save NICo settings first"}})
			return
		}
		f.reply(w, 200, f.machines)
	case key == "GET nico/servers":
		out := []map[string]any{}
		for s, m := range f.mapping {
			out = append(out, map[string]any{"serverName": s, "machineId": m})
		}
		f.reply(w, 200, out)
	case r.Method == http.MethodPut && strings.HasPrefix(p, "nico/servers/"):
		server := strings.TrimPrefix(p, "nico/servers/")
		m, _ := body["machineId"].(string)
		for s, other := range f.mapping {
			if other == m && s != server {
				f.reply(w, 409, map[string]any{"error": map[string]any{"code": "NICO_MACHINE_IN_USE", "message": "machine mapped to " + s}})
				return
			}
		}
		f.mapping[server] = m
		f.reply(w, 200, map[string]any{"serverName": server, "machineId": m})

	case key == "POST nvcm/connection/test":
		f.reply(w, 200, f.nvcmTestResult())
	case key == "PUT nvcm/connection":
		if f.nvcmFail {
			res := f.nvcmTestResult()
			res["error"] = map[string]any{"code": "NVCM_CONNECTION_CHECK_FAILED", "message": "a check failed"}
			f.reply(w, 422, res)
			return
		}
		var c NvcmConnection
		_ = json.Unmarshal(raw, &c)
		c.NautobotURL = strings.TrimRight(c.NautobotURL, "/") // FM drops a trailing '/'
		f.nvcm = &c
		f.reply(w, 200, map[string]any{"status": "success", "message": "saved"})
	case key == "GET nvcm/connection":
		if f.nvcm == nil {
			f.reply(w, 200, map[string]any{"status": "error", "error": map[string]any{"code": "NVCM_CONNECTION_NOT_FOUND"}})
			return
		}
		c := *f.nvcm
		f.reply(w, 200, map[string]any{"status": "success", "data": map[string]any{
			"nautobotUrl": c.NautobotURL, "workflowUrl": c.WorkflowURL, "renderUrl": c.RenderURL, "authMode": c.AuthMode,
			"tokenUrl": nilIfEmpty(c.TokenURL), "clientId": nilIfEmpty(c.ClientID), "scope": nil, "audience": nil, "caCertificates": nil,
		}})
	case key == "DELETE nvcm/connection":
		f.nvcm = nil
		f.reply(w, 200, map[string]any{"status": "success"})
	case key == "PUT nvcm/config":
		f.location, _ = body["nautobotLocation"].(string)
		f.reply(w, 200, map[string]any{"status": "success"})
	case key == "GET nvcm/config":
		if f.location == "" {
			f.reply(w, 200, map[string]any{"status": "error", "error": map[string]any{"code": "NVCM_CONFIG_NOT_FOUND"}})
			return
		}
		f.reply(w, 200, map[string]any{"status": "success", "data": map[string]any{"nautobotLocation": f.location, "nautobotNamespace": "ns-f1"}})
	default:
		f.reply(w, 404, map[string]any{"message": "not found: " + key})
	}
}

func (f *fakeNicoNvcm) nvcmTestResult() map[string]any {
	check := map[string]any{"id": "nautobot", "name": "Nautobot reachable", "status": "PASSED", "message": "ok"}
	if f.nvcmFail {
		check["status"], check["message"] = "FAILED", "connection refused"
	}
	return map[string]any{"status": "success", "message": "checked", "data": map[string]any{"checks": []any{check}}}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (f *fakeNicoNvcm) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == key {
			n++
		}
	}
	return n
}

func (f *fakeNicoNvcm) set(fn func()) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		fn()
	}
}

func (f *fakeNicoNvcm) check(fn func() error) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		return fn()
	}
}

func nicoConfig(f *fakeNicoNvcm, extra string) string {
	return fmt.Sprintf(`
provider "fabricapi" {
  endpoint        = %[1]q
  config_endpoint = %[1]q
  fabric          = "f1"
  access_token    = "test-token"
}

resource "fabricapi_nico_config" "n" {
  fabric_name   = "f1"
  api_url       = "http://nico:18388"
  token_url     = "http://kc:18082/realms/nico"
  client_id     = "nico-api"
  client_secret = "s3cret"
  provider_org  = "prov"
  tenant_org    = "ten"
  %[2]s
}
`, f.srv.URL, extra)
}

func TestNicoConfigResource(t *testing.T) {
	f := newFakeNicoNvcm(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{
			{
				// One site: picked automatically; servers mapped by serial and by ID.
				Config: nicoConfig(f, `server_machines = { "hgx-su00-h00" = "SN1", "hgx-su00-h01" = "m-2" }`),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "site_id", "site-a"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "server_machines.hgx-su00-h00", "SN1"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "sites.#", "1"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "sites.0.id", "site-a"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "machines.#", "2"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "machines.0.serial", "SN1"),
					f.check(func() error {
						b := f.bodies["PUT nico/config"]
						if b["siteId"] != "site-a" || b["enabled"] != true || b["clientSecret"] != "s3cret" || b["apiUrl"] != "http://nico:18388" {
							return fmt.Errorf("nico/config body = %v", b)
						}
						if f.mapping["hgx-su00-h00"] != "m-1" || f.mapping["hgx-su00-h01"] != "m-2" {
							return fmt.Errorf("mapping = %v", f.mapping)
						}
						return nil
					}),
				),
			},
			{
				// Same config: no change planned (the serial still names the mapped machine).
				Config:   nicoConfig(f, `server_machines = { "hgx-su00-h00" = "SN1", "hgx-su00-h01" = "m-2" }`),
				PlanOnly: true,
			},
			{
				// FM stores any siteId it is sent; with site_id unset, apply picks the real one again.
				PreConfig: f.set(func() { f.nico.SiteID = "bogus-site" }),
				Config:    nicoConfig(f, `server_machines = { "hgx-su00-h00" = "SN1", "hgx-su00-h01" = "m-2" }`),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "site_id", "site-a"),
					f.check(func() error {
						if f.nico.SiteID != "site-a" {
							return fmt.Errorf("site = %q, want site-a", f.nico.SiteID)
						}
						return nil
					}),
				),
			},
			{
				// Several sites and none chosen: the error lists them.
				PreConfig: f.set(func() {
					f.sites = []NicoSite{{ID: "site-a", Name: "Site A"}, {ID: "site-b", Name: "Site B", Status: "Registered"}}
				}),
				Config:      nicoConfig(f, `site_id = ""`),
				ExpectError: regexp.MustCompile(`(?s)NICo has 2 sites.*site-a \(Site A\).*site-b \(Site B, Registered\)`),
			},
			{
				// Choosing the other site re-maps the servers (FM drops the old site's).
				Config: nicoConfig(f, `
  site_id         = "site-b"
  server_machines = { "hgx-su00-h00" = "m-2" }`),
				Check: f.check(func() error {
					if f.nico.SiteID != "site-b" || len(f.mapping) != 1 || f.mapping["hgx-su00-h00"] != "m-2" {
						return fmt.Errorf("site=%s mapping=%v", f.nico.SiteID, f.mapping)
					}
					return nil
				}),
			},
			{
				// A mapping changed outside Terraform is put back.
				PreConfig: f.set(func() { f.mapping["hgx-su00-h00"] = "m-1" }),
				Config: nicoConfig(f, `
  site_id         = "site-b"
  server_machines = { "hgx-su00-h00" = "m-2" }`),
				Check: f.check(func() error {
					if f.mapping["hgx-su00-h00"] != "m-2" {
						return fmt.Errorf("mapping = %v", f.mapping)
					}
					return nil
				}),
			},
			{
				Config: nicoConfig(f, `
  site_id         = "site-b"
  server_machines = { "hgx-su00-h00" = "SN9" }`),
				ExpectError: regexp.MustCompile(`(?s)"SN9" is not the ID or serial.*m-1, serial SN1`),
			},
			{
				PreConfig:   f.set(func() { f.nicoOK = false }),
				Config:      nicoConfig(f, `site_id = "site-b"`),
				ExpectError: regexp.MustCompile(`invalid client credentials`),
			},
			{
				// Back to a working config so destroy runs cleanly.
				PreConfig: f.set(func() { f.nicoOK = true }),
				Config:    nicoConfig(f, `site_id = "site-b"`),
			},
		},
	})
}

func TestNicoConfigResource_ConnectionFirstThenMapping(t *testing.T) {
	// Step 2 of the guide: connection only, then read the machines from state and map.
	f := newFakeNicoNvcm(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{
			{
				Config: nicoConfig(f, ""),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "site_id", "site-a"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "machines.#", "2"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "machines.1.serial", "SN2"),
					tfresource.TestCheckResourceAttr("fabricapi_nico_config.n", "machines.1.machine_id", "m-2"),
					f.check(func() error {
						if len(f.mapping) != 0 {
							return fmt.Errorf("nothing should be mapped yet: %v", f.mapping)
						}
						return nil
					}),
				),
			},
			{
				Config:   nicoConfig(f, ""),
				PlanOnly: true,
			},
			{
				Config: nicoConfig(f, `server_machines = { "hgx-su00-h00" = "SN2" }`),
				Check: f.check(func() error {
					if f.mapping["hgx-su00-h00"] != "m-2" {
						return fmt.Errorf("mapping = %v", f.mapping)
					}
					return nil
				}),
			},
		},
	})
}

func TestNicoConfigResource_OldFMWithoutSites(t *testing.T) {
	f := newFakeNicoNvcm(t)
	f.sites = nil
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{{
			Config: nicoConfig(f, ""),
			Check: f.check(func() error {
				if _, sent := f.bodies["PUT nico/config"]["siteId"]; sent {
					return fmt.Errorf("blank siteId should be left out")
				}
				return nil
			}),
		}},
	})
}

func TestPickNicoSite(t *testing.T) {
	one := []NicoSite{{ID: "a"}}
	two := []NicoSite{{ID: "a"}, {ID: "b"}}
	cases := []struct {
		sites   []NicoSite
		chosen  string
		want    string
		wantErr string
	}{
		{nil, "", "", ""},
		{nil, "x", "x", ""},
		{[]NicoSite{}, "", "", "no sites"},
		{one, "", "a", ""},
		{one, "z", "", "not a NICo site"},
		{two, "b", "b", ""},
		{two, "", "", "Set site_id"},
		{two, "z", "", "not a NICo site"},
	}
	for _, tc := range cases {
		got, err := pickNicoSite(tc.sites, tc.chosen)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("pickNicoSite(%v, %q) err = %v, want %q", tc.sites, tc.chosen, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("pickNicoSite(%v, %q) = %q, %v; want %q", tc.sites, tc.chosen, got, err, tc.want)
		}
	}
}

func nvcmConfig(f *fakeNicoNvcm, extra string) string {
	if !strings.Contains(extra, "nautobot_location") {
		extra += "\n  nautobot_location = \"dc1\""
	}
	return fmt.Sprintf(`
provider "fabricapi" {
  endpoint        = %[1]q
  config_endpoint = %[1]q
  fabric          = "f1"
  access_token    = "test-token"
}

resource "fabricapi_nvcm_config" "v" {
  fabric_name       = "f1"
  nautobot_url      = "https://nautobot.example/"
  nautobot_token    = "tok"
  workflow_url      = "https://wf.example"
  render_url        = "https://render.example"
  %[2]s
}
`, f.srv.URL, extra)
}

func TestNvcmConfigResource(t *testing.T) {
	f := newFakeNicoNvcm(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.nvcm != nil {
				return fmt.Errorf("NVCM connection not deleted")
			}
			return nil
		},
		Steps: []tfresource.TestStep{
			{
				Config: nvcmConfig(f, ""),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_nvcm_config.v", "auth_mode", "NONE"),
					tfresource.TestCheckResourceAttr("fabricapi_nvcm_config.v", "nautobot_namespace", "ns-f1"),
					f.check(func() error {
						b := f.bodies["PUT nvcm/connection"]
						if b["authMode"] != "NONE" || b["nautobotToken"] != "tok" {
							return fmt.Errorf("nvcm/connection body = %v", b)
						}
						for _, k := range []string{"tokenUrl", "clientId", "clientSecret", "scope", "audience", "caCertificates"} {
							if _, ok := b[k]; ok {
								return fmt.Errorf("%s should be left out with NONE", k)
							}
						}
						if f.location != "dc1" {
							return fmt.Errorf("location = %q", f.location)
						}
						return nil
					}),
				),
			},
			{
				// FM drops the trailing '/': no diff.
				Config:   nvcmConfig(f, ""),
				PlanOnly: true,
			},
			{
				Config:      nvcmConfig(f, `token_url = "https://kc"`),
				ExpectError: regexp.MustCompile(`only applies with auth_mode = "OAUTH2"`),
			},
			{
				Config:      nvcmConfig(f, `auth_mode = "OAUTH2"`),
				ExpectError: regexp.MustCompile(`client_secret is required`),
			},
			{
				PreConfig:   f.set(func() { f.nvcmFail = true }),
				Config:      nvcmConfig(f, `nautobot_location = "dc2"`),
				ExpectError: regexp.MustCompile(`(?s)NVCM connection check failed.*Nautobot reachable: connection refused`),
			},
			{
				PreConfig: f.set(func() { f.nvcmFail = false }),
				Config:    nvcmConfig(f, `nautobot_location = "dc2"`),
				Check: f.check(func() error {
					if f.location != "dc2" {
						return fmt.Errorf("location = %q", f.location)
					}
					return nil
				}),
			},
		},
	})
	if n := f.count("POST nvcm/connection/test"); n < 2 {
		t.Errorf("expected the connection to be tested before each save, got %d tests", n)
	}
}

func TestNicoNvcmAPIError(t *testing.T) {
	err := nicoNvcmError(422, []byte(`{"status":"error","error":{"code":"NVCM_CONNECTION_CHECK_FAILED","message":"a check failed"},"data":{"checks":[{"name":"Render","status":"FAILED","message":"timeout"}]}}`))
	msg := err.Error()
	for _, want := range []string{"422", "NVCM_CONNECTION_CHECK_FAILED", "a check failed", "Render: timeout"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
	if !isNicoNvcmNotFound(nicoNvcmError(404, nil)) {
		t.Error("404 should be not-found")
	}
}

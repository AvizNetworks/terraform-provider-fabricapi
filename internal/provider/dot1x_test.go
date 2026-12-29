package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// These tests drive the real Terraform CLI against the fake Fabric Manager in
// dot1x_fake_test.go.

func dot1xConfigHCL(f *fakeFM, extra string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "fabricapi_dot1x_config" "c" {
  radius_server = {
    address       = "10.9.9.9"
    shared_secret = "s3cret"
  }
  %s
}
`, extra)
}

func checkHeader(f *fakeFM, method, path, header, want string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		got := f.lastCall(method, path).Header.Get(header)
		if got != want {
			return fmt.Errorf("%s %s: header %s = %q, want %q", method, path, header, got, want)
		}
		return nil
	}
}

func TestDot1xConfigResource_Lifecycle(t *testing.T) {
	f := newFakeFM(t)
	addr := "fabricapi_dot1x_config.c"
	cfgPath := "/fabrics/fab1/dot1x/config"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				// Create: PUT with every field (FM's defaults filled in), no If-Match.
				Config: dot1xConfigHCL(f, ""),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", "fab1"),
					tfresource.TestCheckResourceAttr(addr, "fabric_name", "fab1"),
					tfresource.TestCheckResourceAttr(addr, "version", "1"),
					tfresource.TestCheckResourceAttr(addr, "state", "applied"),
					tfresource.TestCheckResourceAttr(addr, "leaves_total", "2"),
					tfresource.TestCheckResourceAttr(addr, "radius_server.auth_port", "1812"),
					tfresource.TestCheckResourceAttr(addr, "radius_server.vrf", "mgmt"),
					tfresource.TestCheckResourceAttr(addr, "radius_server.shared_secret_set", "true"),
					tfresource.TestCheckResourceAttr(addr, "pre_auth_lldp", "both"),
					tfresource.TestCheckResourceAttr(addr, "warnings.#", "0"),
					checkHeader(f, http.MethodPut, cfgPath, "If-Match", ""),
					checkLastBody(f, http.MethodPut, cfgPath, func(b map[string]any) error {
						rs := b["radiusServer"].(map[string]any)
						if rs["address"] != "10.9.9.9" || rs["sharedSecret"] != "s3cret" || rs["authPort"] != float64(1812) {
							return fmt.Errorf("radiusServer = %v", rs)
						}
						if b["reauthenticationInterval"] != float64(60) || b["preAuthLldp"] != "both" || b["onFailure"] != "stop" {
							return fmt.Errorf("body = %v", b)
						}
						return nil
					}),
				),
			},
			{
				// A timer change is an in-place PATCH of that field only, with If-Match of the version.
				Config: dot1xConfigHCL(f, "reauthentication_interval = 0"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "reauthentication_interval", "0"),
					tfresource.TestCheckResourceAttr(addr, "version", "2"),
					tfresource.TestCheckResourceAttr(addr, "warnings.#", "0"),
					checkHeader(f, http.MethodPatch, cfgPath, "If-Match", `"1"`),
					checkLastBody(f, http.MethodPatch, cfgPath, func(b map[string]any) error {
						if _, ok := b["radiusServer"]; ok {
							return fmt.Errorf("PATCH should not resend the RADIUS server: %v", b)
						}
						if b["reauthenticationInterval"] != float64(0) || len(b) != 2 {
							return fmt.Errorf("PATCH body = %v, want reauthenticationInterval and onFailure only", b)
						}
						return nil
					}),
					checkCalls(f, http.MethodPut, cfgPath, 1),
				),
			},
			{
				// A new address carries the secret even though the secret itself did not change.
				Config: strings.Replace(dot1xConfigHCL(f, "reauthentication_interval = 0"), "10.9.9.9", "10.9.9.10", 1),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "radius_server.address", "10.9.9.10"),
					tfresource.TestCheckResourceAttr(addr, "version", "3"),
					checkLastBody(f, http.MethodPatch, cfgPath, func(b map[string]any) error {
						rs, _ := b["radiusServer"].(map[string]any)
						if rs["address"] != "10.9.9.10" || rs["sharedSecret"] != "s3cret" || len(rs) != 2 {
							return fmt.Errorf("radiusServer = %v", rs)
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "fab1",
				ImportStateVerify: true,
				// Never returned by FM, or not stored by it.
				ImportStateVerifyIgnore: []string{"radius_server.shared_secret", "acknowledge_disruption", "on_failure", "warnings"},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if f.dot1xState().configs["fab1"] != nil {
				return fmt.Errorf("802.1X configuration still present after destroy")
			}
			if got := f.lastCall(http.MethodDelete, cfgPath).Header.Get("If-Match"); got != `"3"` {
				return fmt.Errorf("DELETE If-Match = %q, want \"3\"", got)
			}
			return nil
		},
	})
}

func TestDot1xConfigResource_RefusesExisting(t *testing.T) {
	f := newFakeFM(t)
	f.dot1xState().configs["fab1"] = &fakeDot1xConfig{Address: "1.1.1.1", Secret: "x", Version: 4}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config:      dot1xConfigHCL(f, ""),
			ExpectError: regexp.MustCompile(`already has an 802.1X configuration[\s\S]*terraform import`),
		}},
	})
	if n := len(f.calls(http.MethodPut, "/fabrics/fab1/dot1x/config")); n != 0 {
		t.Fatalf("PUT sent %d times on an existing configuration", n)
	}
}

func TestDot1xConfigResource_DeletedOutOfBandIsRecreated(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{Config: dot1xConfigHCL(f, "")},
			{
				PreConfig: func() {
					f.mu.Lock()
					delete(f.dot1xState().configs, "fab1")
					f.mu.Unlock()
				},
				Config: dot1xConfigHCL(f, ""),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fabricapi_dot1x_config.c", plancheck.ResourceActionCreate)},
				},
				Check: checkCalls(f, http.MethodPut, "/fabrics/fab1/dot1x/config", 2),
			},
		},
	})
}

// dynamicTenantHCL is a dot1x config plus one tenant that depends on it.
func dynamicTenantHCL(f *fakeFM, configExtra, tenantExtra string) string {
	return dot1xConfigHCL(f, configExtra) + fmt.Sprintf(`
resource "fabricapi_tenant" "t" {
  tenant_name      = "red"
  description      = "red tenant"
  max_gpus_allowed = 8
%s
  %s
  depends_on = [fabricapi_dot1x_config.c]
}
`, tenantSyncAttrs, tenantExtra)
}

// tenantSyncAttrs are the attributes every real fabricapi_tenant configuration sets (see
// examples/decoupled/01-tenant). Leaving them unset hits an existing inconsistency in the
// tenant resource's Create that is unrelated to 802.1X.
const tenantSyncAttrs = `  prefer           = "respond-sync"
  webhooks_enabled = false
  webhook_url      = "http://localhost:8787/test/webhook-receiver"
  webhook_events   = []`

func TestDot1xConfigResource_DisruptionNeedsAcknowledgement(t *testing.T) {
	f := newFakeFM(t)
	cfgPath := "/fabrics/fab1/dot1x/config"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config: dynamicTenantHCL(f, "", `allocation_mode = "dynamic"`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_tenant.t", "allocation_mode", "dynamic"),
					checkLastBody(f, http.MethodPost, "/fabrics/fab1/tenants", func(b map[string]any) error {
						if b["allocationMode"] != "dynamic" {
							return fmt.Errorf("tenant create allocationMode = %v", b["allocationMode"])
						}
						return nil
					}),
				),
			},
			{
				// With a dynamic tenant, a timer change re-authenticates hosts: FM refuses it unacknowledged.
				Config:      dynamicTenantHCL(f, "reauthentication_interval = 120", `allocation_mode = "dynamic"`),
				ExpectError: regexp.MustCompile(`DISRUPTION_NOT_ACKNOWLEDGED`),
			},
			{
				Config: dynamicTenantHCL(f, "reauthentication_interval = 120\n  acknowledge_disruption = true", `allocation_mode = "dynamic"`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_config.c", "reauthentication_interval", "120"),
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_config.c", "dynamic_tenant_count", "1"),
					func(*terraform.State) error {
						if q := f.lastCall(http.MethodPatch, cfgPath).Query; q != "acknowledgeDisruption=true" {
							return fmt.Errorf("PATCH query = %q", q)
						}
						return nil
					},
				),
			},
		},
		// Destroy removes the tenant first (depends_on), so the DELETE is allowed.
		CheckDestroy: func(*terraform.State) error {
			if f.dot1xState().configs["fab1"] != nil || len(f.dot1xState().tenants) != 0 {
				return fmt.Errorf("left behind: configs=%v tenants=%v", f.dot1xState().configs, f.dot1xState().tenants)
			}
			return nil
		},
	})
}

func TestDot1xConfigResource_DeleteRefusedWithDynamicTenants(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{Config: dot1xConfigHCL(f, "")},
			{
				// A dynamic tenant created outside this configuration blocks the DELETE.
				PreConfig: func() {
					f.mu.Lock()
					f.dot1xState().tenants["fab1/blue"] = &fakeTenant{Name: "blue", Mode: "dynamic"}
					f.mu.Unlock()
				},
				Config:      f.providerConfig(),
				ExpectError: regexp.MustCompile(`DYNAMIC_TENANTS_EXIST`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					delete(f.dot1xState().tenants, "fab1/blue")
					f.mu.Unlock()
				},
				Config: f.providerConfig(),
			},
		},
	})
}

func TestTenantResource_AllocationMode(t *testing.T) {
	f := newFakeFM(t)
	addr := "fabricapi_tenant.t"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				// Unset: the create body is what it was before allocation_mode existed.
				Config: dynamicTenantHCL(f, "", ""),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "allocation_mode", "static"),
					checkLastBody(f, http.MethodPost, "/fabrics/fab1/tenants", func(b map[string]any) error {
						if _, ok := b["allocationMode"]; ok {
							return fmt.Errorf("allocationMode sent although unset: %v", b)
						}
						nested, _ := b["tenant"].(map[string]any)
						if _, ok := nested["allocationMode"]; ok {
							return fmt.Errorf("allocationMode sent in nested tenant: %v", nested)
						}
						return nil
					}),
				),
			},
			{
				// Switching the mode is an in-place PATCH, not a replacement.
				Config: dynamicTenantHCL(f, "", `allocation_mode = "dynamic"`),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "allocation_mode", "dynamic"),
					checkCalls(f, http.MethodPost, "/fabrics/fab1/tenants", 1),
					checkCalls(f, http.MethodDelete, "/fabrics/fab1/tenants/red", 0),
					checkLastBody(f, http.MethodPatch, "/fabrics/fab1/tenants/red/allocation-mode", func(b map[string]any) error {
						if b["allocationMode"] != "dynamic" || len(b) != 1 {
							return fmt.Errorf("allocation-mode body = %v", b)
						}
						return nil
					}),
				),
			},
			{
				// Removing it from the configuration keeps the current mode (no change planned).
				Config:   dynamicTenantHCL(f, "", ""),
				PlanOnly: true,
			},
			{
				// FM refuses the switch while the tenant has servers.
				PreConfig: func() {
					f.mu.Lock()
					f.dot1xState().tenants["fab1/red"].Servers = []string{"gpu-1"}
					f.mu.Unlock()
				},
				Config:      dynamicTenantHCL(f, "", `allocation_mode = "static"`),
				ExpectError: regexp.MustCompile(`TENANT_HAS_ALLOCATED_SERVERS`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					f.dot1xState().tenants["fab1/red"].Servers = nil
					f.mu.Unlock()
				},
				Config: dynamicTenantHCL(f, "", `allocation_mode = "static"`),
				Check:  tfresource.TestCheckResourceAttr(addr, "allocation_mode", "static"),
			},
			// No import step: fabricapi_tenant's ImportState fails on its untyped list attributes
			// (webhook_events, nmxc_partitions) independently of allocation_mode.
		},
	})
}

func TestTenantResource_OtherChangesStillRefused(t *testing.T) {
	// Only allocation_mode can change in place; a prefer change alongside it is refused as before.
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{Config: dynamicTenantHCL(f, "", "")},
			{
				Config:      strings.Replace(dynamicTenantHCL(f, "", `allocation_mode = "dynamic"`), `"respond-sync"`, `"respond_sync"`, 1),
				ExpectError: regexp.MustCompile(`Tenant update not supported`),
			},
		},
	})
	if n := len(f.calls(http.MethodPatch, "/fabrics/fab1/tenants/red/allocation-mode")); n != 0 {
		t.Fatalf("allocation-mode PATCH sent %d times", n)
	}
}

func TestTenantResource_DynamicNeedsDot1x(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config: f.providerConfig() + `
resource "fabricapi_tenant" "t" {
  tenant_name      = "red"
  description      = "red tenant"
  max_gpus_allowed = 8
  allocation_mode  = "dynamic"
` + tenantSyncAttrs + `
}
`,
			ExpectError: regexp.MustCompile(`DOT1X_NOT_CONFIGURED`),
		}},
	})
}

func TestDot1xSyncAndReauthenticateResources(t *testing.T) {
	f := newFakeFM(t)
	f.dot1xState().sessions["fab1"] = []Dot1xSession{
		{Hostname: "leaf1", Interface: "swp1", TenantName: "red", MacAddress: "aa:bb", State: "bound"},
		{Hostname: "leaf2", Interface: "swp2", TenantName: "red", State: "bound"},
	}
	hcl := func(trigger string) string {
		return dynamicTenantHCL(f, "", `allocation_mode = "dynamic"`) + fmt.Sprintf(`
resource "fabricapi_dot1x_sync" "s" {
  on_failure = "continue"
  triggers   = { at = %q }
  depends_on = [fabricapi_dot1x_config.c]
}

resource "fabricapi_dot1x_reauthenticate" "r" {
  tenant_name = fabricapi_tenant.t.tenant_name
  ports       = [{ hostname = "leaf1", interface = "swp1" }]
  triggers    = { at = %q }
}
`, trigger, trigger)
	}
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config: hcl("1"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_sync.s", "job_state", "succeeded"),
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_sync.s", "leaves_succeeded", "2"),
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_sync.s", "config_version", "1"),
					checkLastBody(f, http.MethodPost, "/fabrics/fab1/dot1x/config/sync", func(b map[string]any) error {
						if b["onFailure"] != "continue" {
							return fmt.Errorf("sync body = %v", b)
						}
						return nil
					}),
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_reauthenticate.r", "deauthenticated", "1"),
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_reauthenticate.r", "results.0.result", "deauthenticated"),
					tfresource.TestCheckResourceAttr("fabricapi_dot1x_reauthenticate.r", "id", "dot1xreauth:fab1/red"),
					checkLastBody(f, http.MethodPost, "/fabrics/fab1/tenants/red/dot1x/reauthenticate", func(b map[string]any) error {
						ports, _ := b["ports"].([]any)
						if len(ports) != 1 || ports[0].(map[string]any)["interface"] != "swp1" {
							return fmt.Errorf("reauthenticate body = %v", b)
						}
						return nil
					}),
				),
			},
			{Config: hcl("1"), PlanOnly: true},
			{
				Config: hcl("2"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					checkCalls(f, http.MethodPost, "/fabrics/fab1/dot1x/config/sync", 2),
					checkCalls(f, http.MethodPost, "/fabrics/fab1/tenants/red/dot1x/reauthenticate", 2),
				),
			},
		},
	})
}

func TestDot1xReauthenticate_StaticTenantFails(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config: dynamicTenantHCL(f, "", "") + `
resource "fabricapi_dot1x_reauthenticate" "r" {
  tenant_name = fabricapi_tenant.t.tenant_name
}
`,
			ExpectError: regexp.MustCompile(`ALLOCATION_MODE_NOT_ALLOWED`),
		}},
	})
}

func TestDot1xDataSources(t *testing.T) {
	f := newFakeFM(t)
	st := f.dot1xState()
	st.configs["fab1"] = &fakeDot1xConfig{Address: "1.1.1.1", Secret: "x", Version: 1}
	st.drift["fab1"] = []Dot1xLeafDrift{
		{Hostname: "leaf1", State: "in_sync"},
		{Hostname: "leaf2", State: "drifted", Differences: []string{"reauth-interval 60 != 30"}},
	}
	// 600 red sessions span two pages of 500; one unallocated port is listed only on request.
	for i := 0; i < 600; i++ {
		st.sessions["fab1"] = append(st.sessions["fab1"], Dot1xSession{
			Hostname: "leaf1", Interface: fmt.Sprintf("swp%d", i), TenantName: "red", ServerName: "gpu-1",
			ExpectedVrf: "red-vrf", State: "bound",
		})
	}
	st.sessions["fab1"] = append(st.sessions["fab1"], Dot1xSession{Hostname: "leaf2", Interface: "swp9", State: "unallocated"})
	st.tenants["fab1/red"] = &fakeTenant{Name: "red", Mode: "dynamic"}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config: f.providerConfig() + `
data "fabricapi_dot1x_drift" "d" {}

data "fabricapi_dot1x_sessions" "all" {}

data "fabricapi_dot1x_sessions" "with_unallocated" {
  include_unallocated = true
  state               = "unallocated"
}

data "fabricapi_dot1x_sessions" "red" {
  tenant_name = "red"
  hostname    = "leaf1"
}

data "fabricapi_dot1x_radius_export" "json" {}

data "fabricapi_dot1x_radius_export" "fr" {
  format = "freeradius"
}
`,
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_drift.d", "in_sync", "false"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_drift.d", "drifted_count", "1"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_drift.d", "leaves.1.differences.0", "reauth-interval 60 != 30"),

				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.all", "sessions.#", "600"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.all", "total", "600"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.with_unallocated", "sessions.#", "1"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.with_unallocated", "sessions.0.interface", "swp9"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.red", "sessions.#", "600"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.red", "id", "fab1/red"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_sessions.red", "sessions.0.expected_vrf", "red-vrf"),

				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_radius_export.json", "vendor_attribute", "Nvidia-VRF-Name"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_radius_export.json", "clients.#", "2"),
				tfresource.TestCheckResourceAttr("data.fabricapi_dot1x_radius_export.json", "port_mappings.#", "600"),
				tfresource.TestCheckNoResourceAttr("data.fabricapi_dot1x_radius_export.json", "freeradius_config"),
				tfresource.TestMatchResourceAttr("data.fabricapi_dot1x_radius_export.fr", "freeradius_config", regexp.MustCompile(`client leaf1`)),

				func(*terraform.State) error {
					// Two pages for each 600-session query.
					pages := 0
					for _, c := range f.calls(http.MethodGet, "/fabrics/fab1/tenants/red/dot1x/sessions") {
						if strings.Contains(c.Query, "hostname=leaf1") && strings.Contains(c.Query, "limit=500") {
							pages++
						}
					}
					if pages < 2 {
						return fmt.Errorf("tenant sessions read in %d pages, want 2", pages)
					}
					return nil
				},
			),
		}},
	})
}

func TestDot1xSessionsDataSource_IncludeUnallocatedWithTenantRefused(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config: f.providerConfig() + `
data "fabricapi_dot1x_sessions" "s" {
  tenant_name         = "red"
  include_unallocated = true
}
`,
			ExpectError: regexp.MustCompile(`Not used with tenant_name`),
		}},
	})
}

// Client-level checks of FM's error handling.

func TestDot1xClient_Errors(t *testing.T) {
	f := newFakeFM(t)
	c := &APIClient{Endpoint: f.srv.URL, Token: "test-token", Fabric: "fab1"}
	ctx := context.Background()

	// No configuration yet: GET is (nil, nil), not an error.
	cfg, err := c.GetDot1xConfig(ctx, "fab1")
	if err != nil || cfg != nil {
		t.Fatalf("GetDot1xConfig on unconfigured fabric = %v, %v", cfg, err)
	}
	// An unknown fabric is a 404 error.
	if _, err := c.GetDot1xConfig(ctx, "nope"); !isFMNotFound(err) {
		t.Fatalf("unknown fabric: err = %v, want 404", err)
	}
	// Field errors from data.details are in the message.
	if _, _, err := c.doDot1x(ctx, http.MethodPut, "fabrics/fab1/dot1x/config", nil, map[string]any{}, nil); err == nil ||
		!strings.Contains(err.Error(), "VALIDATION_FAILED") || !strings.Contains(err.Error(), "radiusServer.sharedSecret is required") {
		t.Fatalf("validation error = %v", err)
	}

	// Create, then a stale version is refused.
	body := Dot1xConfigRequest{RadiusServer: Dot1xRadiusServerRequest{Address: "1.1.1.1", SharedSecret: "x", AuthPort: 1812, AcctPort: 1813, Vrf: "mgmt"},
		ReauthenticationInterval: 60, TxIdentityRequest: Dot1xTxIdentity{Enabled: true, Delay: 1, Interval: 1}, PreAuthLldp: "both"}
	res, err := c.PutDot1xConfig(ctx, "fab1", body, 0, false)
	if err != nil || res.Config == nil || res.Config.Version != 1 || res.Job == nil || res.Job.State != "succeeded" {
		t.Fatalf("create = %+v, %v", res, err)
	}
	if _, err := c.PatchDot1xConfig(ctx, "fab1", map[string]any{"preAuthLldp": "none"}, 7, false); err == nil ||
		!strings.Contains(err.Error(), "PRECONDITION_FAILED") {
		t.Fatalf("stale PATCH err = %v", err)
	}
	// A PUT on an existing configuration without a version is refused.
	if _, err := c.PutDot1xConfig(ctx, "fab1", body, 0, false); err == nil || !strings.Contains(err.Error(), "PRECONDITION_REQUIRED") {
		t.Fatalf("PUT without If-Match err = %v", err)
	}
	// Deleting twice: the second is not an error.
	if err := c.DeleteDot1xConfig(ctx, "fab1", 1, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteDot1xConfig(ctx, "fab1", 1, ""); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDot1xErrorReasons(t *testing.T) {
	raw := []byte(`{"status":"error","error":{"code":"NVUE_APPLY_FAILED","detail":"1 of 2 leaf(s) failed."},
	  "data":{"job":{"leaves":[{"hostname":"leaf1","state":"applied"},{"hostname":"leaf2","state":"failed","errorCode":"SWITCH_UNREACHABLE","message":"timeout"}]},
	          "ports":[{"hostname":"leaf1","interface":"swp1","result":"failed","errorCode":"NVUE_ACTION_FAILED","message":"busy"}],
	          "details":[{"hostname":"leaf3","field":"nosVersion","value":"5.9","reason":"needs Cumulus Linux 5.18 or later"}]}}`)
	got := dot1xErrorReasons(raw)
	for _, want := range []string{
		"leaf3: nosVersion=5.9 needs Cumulus Linux 5.18 or later",
		"leaf2: SWITCH_UNREACHABLE timeout",
		"leaf1 swp1: NVUE_ACTION_FAILED busy",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("reasons %q lack %q", got, want)
		}
	}
	if strings.Contains(got, "leaf1: ") {
		t.Errorf("applied leaf listed as a failure: %q", got)
	}
	if dot1xErrorReasons([]byte(`plain text`)) != "" {
		t.Error("plain text body should give no reasons")
	}
}

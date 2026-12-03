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
	"gopkg.in/yaml.v3"
)

const deployTestYAML = `Fabric:
  Hosts: 1
Connectivity:
  Spine:
    - switchName: "spine-s00"
      ipAddress: ""
      Credentials:
        user: "cumulus"
        password: "x"
  DPU:
    - hostName: "hgx-su00-h00-dpu-00"
      ipAddress: ""
  Host:
    - hostName: "hgx-su00-h00"
      ipAddress: ""
    - hostName: "dhcp-server-00"
      ipAddress: ""
%s`

const deployTestGatewayYAML = `  Gateway:
    - switchId: 1
      switchName: "gateway-00"
      ipAddress: ""
      Credentials:
        apiToken: "REPLACE_WITH_GATEWAY_API_TOKEN"
      managementPort: 8090
      tlsVerify: false
      mode: "EVPN"
`

// fakeDeploy is the ONES config service for fabricapi_fabric_deploy, with the
// NICo/NVCM routes served by fakeNicoNvcm (fabric "f1").
type fakeDeploy struct {
	t    *testing.T
	srv  *httptest.Server
	nn   *fakeNicoNvcm
	mu   sync.Mutex
	yaml string
	// fabric flags as GET /api/config/fabrics reports them
	nicoEnabled     bool
	ewConfigManager string
	calls           []string
	bodies          map[string][]byte
}

func newFakeDeploy(t *testing.T, gateway bool) *fakeDeploy {
	gw := ""
	if gateway {
		gw = deployTestGatewayYAML
	}
	f := &fakeDeploy{t: t, nn: newFakeNicoNvcm(t), yaml: fmt.Sprintf(deployTestYAML, gw), ewConfigManager: "ONES", bodies: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDeploy) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/config/fabrics/f1/") {
		f.nn.serve(w, r)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, key)
	f.bodies[key] = raw
	w.Header().Set("Content-Type", "application/json")
	switch key {
	case "GET /api/config/fabrics":
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "other", "nicoEnabled": true},
			{"name": "f1", "status": "Draft", "nicoEnabled": f.nicoEnabled, "ewConfigManager": f.ewConfigManager},
		})
	case "GET /fabrics/f1":
		_, _ = io.WriteString(w, f.yaml)
	case "POST /api/config/validateswitch", "POST /api/config/validateserver":
		var entries []map[string]any
		_ = json.Unmarshal(raw, &entries)
		out := []map[string]any{}
		for _, e := range entries {
			out = append(out, map[string]any{"hostname": e["hostname"], "ip": e["ip"], "build": "5.11", "os": "Ubuntu"})
		}
		_ = json.NewEncoder(w).Encode(out)
	case "POST /api/config/uploadip", "POST /api/config/updateinventory", "POST /api/config", "POST /api/config/updatefabricstatus":
		_, _ = io.WriteString(w, `{"success":true}`)
	default:
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"message":"not found"}`)
	}
}

func (f *fakeDeploy) called(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == key {
			return true
		}
	}
	return false
}

func (f *fakeDeploy) body(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.bodies[key])
}

func deployConfig(f *fakeDeploy, devices, extra string) string {
	return fmt.Sprintf(`
provider "fabricapi" {
  endpoint        = %[1]q
  config_endpoint = %[1]q
  fabric          = "f1"
  access_token    = "test-token"
}

resource "fabricapi_fabric_deploy" "d" {
  fabric_name = "f1"
  devices = [
    { hostname = "spine-s00", ip = "10.0.0.1", username = "cumulus", password = "p", device_role = "spine" },
    { hostname = "hgx-su00-h00", ip = "10.0.0.2", username = "ubuntu", password = "p", device_role = "host" },
    { hostname = "hgx-su00-h00-dpu-00", ip = "10.0.0.3", username = "ubuntu", password = "p", device_type = "dpu" },
    %[2]s
  ]
  %[3]s
}
`, f.srv.URL, devices, extra)
}

const gatewayDevice = `{ hostname = "gateway-00", ip = "10.0.0.9", username = "n/a", password = "n/a", device_type = "switch" },`

func noUpload(f *fakeDeploy) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.called("POST /api/config/uploadip") {
			return fmt.Errorf("devices were uploaded although the pre-checks failed")
		}
		return nil
	}
}

func TestFabricDeploy_PlainFabricUnchanged(t *testing.T) {
	f := newFakeDeploy(t, false)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{{
			Config: deployConfig(f, "", ""),
			Check: func(*terraform.State) error {
				for _, k := range []string{"POST /api/config/uploadip", "POST /api/config", "POST /api/config/updatefabricstatus"} {
					if !f.called(k) {
						return fmt.Errorf("%s not called", k)
					}
				}
				if f.nn.count("GET nico/config") != 0 || f.nn.count("GET nvcm/connection") != 0 {
					return fmt.Errorf("NICo/NVCM checked on a fabric that uses neither")
				}
				return nil
			},
		}},
	})
}

func TestFabricDeploy_NicoNotSetUp(t *testing.T) {
	f := newFakeDeploy(t, false)
	f.nicoEnabled = true
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{
			{
				Config:      deployConfig(f, "", ""),
				ExpectError: regexp.MustCompile(`(?s)Fabric\s+not\s+ready\s+to\s+deploy.*NICo\s+is\s+not\s+set\s+up.*no\s+NICo\s+settings\s+are\s+saved`),
				Check:       noUpload(f),
			},
			{
				// Settings saved, server not mapped: the GPU server is named (not the DPU or the DHCP host).
				PreConfig:   f.nn.set(func() { f.nn.nico = &NicoConnection{Enabled: true, APIURL: "http://nico"} }),
				Config:      deployConfig(f, "", ""),
				ExpectError: regexp.MustCompile(`(?s)every\s+GPU\s+server\s+must\s+be\s+mapped.*Not\s+mapped:\s+hgx-su00-h00\.`),
			},
			{
				PreConfig: f.nn.set(func() { f.nn.mapping["hgx-su00-h00"] = "m-1" }),
				Config:    deployConfig(f, "", ""),
			},
		},
	})
}

func TestFabricDeploy_NvcmNotSetUp(t *testing.T) {
	f := newFakeDeploy(t, false)
	f.ewConfigManager = "NVCM"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{
			{
				Config:      deployConfig(f, "", ""),
				ExpectError: regexp.MustCompile(`(?s)no\s+NVCM\s+connection\s+is\s+saved.*no\s+Nautobot\s+location\s+is\s+saved`),
				Check:       noUpload(f),
			},
			{
				PreConfig: f.nn.set(func() {
					f.nn.nvcm = &NvcmConnection{NautobotURL: "http://n", AuthMode: "NONE"}
					f.nn.location = "dc1"
				}),
				Config: deployConfig(f, "", ""),
			},
		},
	})
}

func TestFabricDeploy_Gateway(t *testing.T) {
	f := newFakeDeploy(t, true)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{
			{
				// Gateway not in devices: reported, nothing uploaded.
				Config:      deployConfig(f, "", ""),
				ExpectError: regexp.MustCompile(`(?s)Gateway\s+gateway-00\s+is\s+not\s+in\s+.devices`),
				Check:       noUpload(f),
			},
			{
				Config: deployConfig(f, gatewayDevice, `gateway = { api_token = "gw-secret", management_port = 9443, tls_verify = true }`),
				Check: func(*terraform.State) error {
					var push struct {
						Data struct {
							Connectivity struct {
								Gateway []map[string]any `json:"Gateway"`
							} `json:"Connectivity"`
						} `json:"data"`
					}
					if err := json.Unmarshal([]byte(f.body("POST /api/config")), &push); err != nil {
						return err
					}
					g := push.Data.Connectivity.Gateway[0]
					creds, _ := g["Credentials"].(map[string]any)
					if creds["apiToken"] != "gw-secret" || g["managementPort"] != float64(9443) || g["tlsVerify"] != true || g["ipAddress"] != "10.0.0.9" || g["mode"] != "EVPN" {
						return fmt.Errorf("pushed gateway = %v", g)
					}
					// device_type "switch" must not send the gateway to the switch SSH check.
					for _, k := range []string{"POST /api/config/validateswitch", "POST /api/config/validateserver"} {
						if strings.Contains(f.body(k), "gateway-00") {
							return fmt.Errorf("gateway sent to %s", k)
						}
					}
					return nil
				},
			},
		},
	})
}

func TestFabricDeploy_GatewayUserPassword(t *testing.T) {
	// No gateway block: ONES logs in with the gateway's username/password from devices,
	// written in place of the placeholder token.
	f := newFakeDeploy(t, true)
	dev := `{ hostname = "gateway-00", ip = "10.0.0.9", username = "aviz-gw", password = "gw-pass" },`
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{{
			Config: deployConfig(f, dev, ""),
			Check: func(*terraform.State) error {
				var push struct {
					Data struct {
						Connectivity struct {
							Gateway []map[string]any `json:"Gateway"`
						} `json:"Connectivity"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(f.body("POST /api/config")), &push); err != nil {
					return err
				}
				g := push.Data.Connectivity.Gateway[0]
				creds, _ := g["Credentials"].(map[string]any)
				if creds["user"] != "aviz-gw" || creds["password"] != "gw-pass" || creds["apiToken"] != nil || g["ipAddress"] != "10.0.0.9" || g["managementPort"] != float64(8090) {
					return fmt.Errorf("pushed gateway = %v", g)
				}
				return nil
			},
		}},
	})
}

func TestFabricDeploy_GatewayTokenInCustomYAML(t *testing.T) {
	// A custom_yaml whose token was already edited needs no gateway block.
	f := newFakeDeploy(t, true)
	edited := strings.Replace(f.yaml, gatewayTokenPlaceholder, "already-set", 1)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{{
			Config: deployConfig(f, gatewayDevice, fmt.Sprintf("custom_yaml = %q", edited)),
			Check: func(*terraform.State) error {
				if !strings.Contains(f.body("POST /api/config"), `"apiToken":"already-set"`) {
					return fmt.Errorf("custom token not pushed")
				}
				return nil
			},
		}},
	})
}

func TestFabricDeploy_GatewaySetOnFabricWithoutGateway(t *testing.T) {
	f := newFakeDeploy(t, false)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: newFakeFM(t).factories(),
		Steps: []tfresource.TestStep{{
			Config: deployConfig(f, "", `gateway = { api_token = "x" }`),
			Check: func(*terraform.State) error {
				if strings.Contains(f.body("POST /api/config"), "apiToken") {
					return fmt.Errorf("gateway added to a fabric without one")
				}
				return nil
			},
		}},
	})
}

func TestGpuServersInYAML(t *testing.T) {
	var doc = mustYAMLNode(t, fmt.Sprintf(deployTestYAML, ""))
	if got := gpuServersInYAML(doc); len(got) != 1 || got[0] != "hgx-su00-h00" {
		t.Fatalf("gpuServersInYAML = %v", got)
	}
}

func mustYAMLNode(t *testing.T, s string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(s), &n); err != nil {
		t.Fatal(err)
	}
	return &n
}

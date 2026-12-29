package provider

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"testing"

	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// raFabricConfig is a fabricapi_fabric against fakeFM with the given type and
// raw su_config / network_config bodies.
func raFabricConfig(f *fakeFM, fabricType, suConfig, networkConfig string) string {
	return fmt.Sprintf(`
provider "fabricapi" {
  endpoint        = %[1]q
  config_endpoint = %[1]q
  fabric          = "fab1"
  access_token    = "test-token"
}

resource "fabricapi_fabric" "f" {
  name = "tf-test-fabric"
  type = %[2]q
  su_config = {
    tenant_ctrl = "ones"
    %[3]s
  }
  network_config = {
    %[4]s
  }
}
`, f.srv.URL, fabricType, suConfig, networkConfig)
}

// wantBody checks that each key in want has that value in the request body
// (JSON numbers decode as float64), and that each key in absent is missing.
func wantBody(want map[string]any, absent ...string) func(map[string]any) error {
	return func(b map[string]any) error {
		for k, v := range want {
			if !reflect.DeepEqual(b[k], v) {
				return fmt.Errorf("%s = %#v, want %#v", k, b[k], v)
			}
		}
		for _, k := range absent {
			if v, ok := b[k]; ok {
				return fmt.Errorf("%s should not be sent, got %#v", k, v)
			}
		}
		return nil
	}
}

func raFabricStep(f *fakeFM, fabricType, suConfig, networkConfig string, want map[string]any, absent ...string) tfresource.TestStep {
	return tfresource.TestStep{
		Config: raFabricConfig(f, fabricType, suConfig, networkConfig),
		Check:  checkLastBody(f, http.MethodPost, fabricAddPath, wantBody(want, absent...)),
	}
}

func newRaFakeFM(t *testing.T) *fakeFM {
	f := newFakeFM(t)
	f.override(http.MethodPost, fabricAddPath, http.StatusOK, "")
	f.override(http.MethodDelete, fabricDeletePath, http.StatusOK, "")
	return f
}

// New fields this work added; a config that uses none of them must send none.
var newRaFields = []string{"isDPUFabric", "nicoEnabled", "ewConfigManager", "gateway", "isGatewayFabric", "borderLeafGatewayMode", "gatewayWriterMode"}

func TestFabricResource_H100(t *testing.T) {
	f := newRaFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			raFabricStep(f, fabricTypeSpX, `
    node_type         = "hgx_64"
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{0:64}"`, `
    enable_east_west_networking = true`,
				map[string]any{"type": fabricTypeSpX, "nodeType": "hgx_64", "suSize": float64(64),
					"startingSubnetGpu": "172", "gpuScaleMode": "SCALE_OUT_ETH", "enableEW": true},
				newRaFields...),
			raFabricStep(f, fabricTypeAviz, `
    node_type         = "hgx_32"
    number_of_sus     = 2
    max_number_of_sus = 2
    hosts_per_su      = "{0:32,1:4}"`, `
    enable_east_west_networking = true
    starting_subnet_gpu         = "10"`,
				map[string]any{"type": fabricTypeAviz, "nodeType": "hgx_32", "suSize": float64(32),
					"hostMap": map[string]any{"0": "32", "1": "4"}}),
		},
	})
}

func TestFabricResource_GB200AndVeraRubin(t *testing.T) {
	f := newRaFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			// SpX RA GB200: Ethernet by default, NVLink scale-up.
			raFabricStep(f, fabricTypeSpX, `
    node_type         = "gb200"
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{\"0\":{\"rack1\":\"18\",\"rack2\":\"18\"}}"
    rack_host_map     = { "0" = { rack1 = "18", rack2 = "18" } }`, `
    enable_east_west_networking = true`,
				map[string]any{"nodeType": "gb200", "networkType": "ethernet", "enableEW": true,
					"gpuScaleMode": "SCALE_OUT_SCALE_UP_ETH", "scaleUpNvLink": true,
					"hostMap": map[string]any{"0": map[string]any{"rack1": "18", "rack2": "18"}}},
				"suSize"),
			// Aviz RA GB200 with Ethernet, now allowed.
			raFabricStep(f, fabricTypeAviz, `
    node_type         = "gb200"
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{\"0\":{\"rack1\":\"1\",\"rack2\":\"1\"}}"
    rack_host_map     = { "0" = { rack1 = "1", rack2 = "1" } }`, `
    enable_east_west_networking = true
    network_type                = "ethernet"
    starting_subnet_gpu         = "192"`,
				map[string]any{"networkType": "ethernet", "enableEW": true, "gpuScaleMode": "SCALE_OUT_SCALE_UP_ETH"}),
			// Vera Rubin: 14 racks.
			raFabricStep(f, fabricTypeAviz, `
    node_type         = "vr_nvl72"
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{}"
    rack_host_map     = { "0" = { rack1 = "1", rack2 = "1", rack3 = "1", rack4 = "1", rack5 = "1", rack6 = "1", rack7 = "1", rack8 = "1", rack9 = "1", rack10 = "1", rack11 = "1", rack12 = "1", rack13 = "1", rack14 = "1" } }`, `
    enable_east_west_networking = true
    starting_subnet_gpu         = "172"`,
				map[string]any{"type": fabricTypeAviz, "nodeType": "vr_nvl72", "gpuScaleMode": "SCALE_OUT_SCALE_UP_ETH", "scaleUpNvLink": true}),
		},
	})
}

func TestFabricResource_NicoNvcmGateway(t *testing.T) {
	f := newRaFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				// NVCM with N-S: NICo, DPU HBN, VXLAN and unnumbered follow.
				Config: raFabricConfig(f, fabricTypeSpX, `
    node_type         = "hgx_32"
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{0:2}"`, `
    enable_east_west_networking   = true
    enable_north_south_networking = true
    starting_subnet_cpu           = "10.2"
    ew_config_manager             = "NVCM"
    gateway                       = true`),
				Check: tfresource.ComposeTestCheckFunc(
					checkLastBody(f, http.MethodPost, fabricAddPath, wantBody(map[string]any{
						"ewConfigManager": "NVCM", "nicoEnabled": true, "dpuHbn": true, "isDPUFabric": true,
						"isVxlanFabric": true, "nsBgpMode": "unnumbered",
						"gateway": true, "isGatewayFabric": true, "borderLeafGatewayMode": true, "gatewayWriterMode": "ONES",
					})),
					tfresource.TestCheckResourceAttr("fabricapi_fabric.f", "network_config.dpu_hbn", "true"),
				),
			},
			{
				// NICo on Aviz RA is rejected.
				Config: raFabricConfig(f, fabricTypeAviz, `
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{0:2}"`, `
    enable_north_south_networking = true
    starting_subnet_cpu           = "10.2"
    nico_enabled                  = true`),
				ExpectError: regexp.MustCompile(`NICo is only available for NVIDIA SpX RA`),
			},
		},
	})
}

// An existing configuration (no new attributes) sends no new fields, and its
// plan stays empty, so upgrading the provider replaces nothing.
func TestFabricResource_ExistingConfigUnchanged(t *testing.T) {
	f := newRaFakeFM(t)
	cfg := raFabricConfig(f, fabricTypeSpX21, `
    node_type         = "b300_32"
    number_of_sus     = 1
    max_number_of_sus = 1
    hosts_per_su      = "{0:2}"`, `
    enable_east_west_networking   = true
    enable_north_south_networking = true
    starting_subnet_cpu           = "10.2"`)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config: cfg,
				Check: checkLastBody(f, http.MethodPost, fabricAddPath, wantBody(map[string]any{
					"type": fabricTypeSpX21, "suSize": float64(32), "startingSubnetGpu": "172",
				}, append(newRaFields, "nsBgpMode")...)),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

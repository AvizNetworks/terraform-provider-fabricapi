package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Like the other resource tests these drive the Terraform CLI against fakeFM, so they
// need a `terraform` binary (TF_ACC_TERRAFORM_PATH or PATH) but no Fabric Manager.

const testSwitchIP = "10.1.1.1"

func vlanConfig(f *fakeFM, vlan int) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "fabricapi_vlan" "v" {
  device_ip = %q
  vlan_id   = %d
}
`, testSwitchIP, vlan)
}

func vlanMemberConfig(f *fakeFM, mode string, exclusive bool, ports ...string) string {
	quoted := make([]string, len(ports))
	for i, p := range ports {
		quoted[i] = fmt.Sprintf("%q", p)
	}
	return vlanConfig(f, 100) + fmt.Sprintf(`
resource "fabricapi_vlan_member" "m" {
  device_ip    = fabricapi_vlan.v.device_ip
  vlan_id      = fabricapi_vlan.v.vlan_id
  tagging_mode = %q
  exclusive    = %t
  ports        = [%s]
}
`, mode, exclusive, strings.Join(quoted, ", "))
}

func (f *fakeFM) switchState() *fakeSwitch {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.netops[testSwitchIP]
}

func TestVlanResource_Lifecycle(t *testing.T) {
	f := newFakeFM(t)
	addr := "fabricapi_vlan.v"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config: vlanConfig(f, 100),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", testSwitchIP+"/100"),
					checkLastBody(f, http.MethodPost, "/netops/"+testSwitchIP, func(b map[string]any) error {
						p := b["params"].(map[string]any)
						if b["action"] != "vlan" || p["operation"] != "create" || p["vlanId"] != float64(100) {
							return fmt.Errorf("create body = %v", b)
						}
						return nil
					}),
				),
			},
			{
				// A repeat apply with the same configuration plans nothing.
				Config:   vlanConfig(f, 100),
				PlanOnly: true,
			},
			{
				// Renumbering replaces the VLAN.
				Config: vlanConfig(f, 101),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(*terraform.State) error {
					if sw := f.switchState(); sw.vlans[100] || !sw.vlans[101] {
						return fmt.Errorf("vlans = %v", sw.vlans)
					}
					return nil
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     testSwitchIP + "/101",
				ImportStateVerify: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if len(f.switchState().vlans) != 0 {
				return fmt.Errorf("VLANs left after destroy: %v", f.switchState().vlans)
			}
			return nil
		},
	})
}

func TestVlanResource_DeletedOutOfBandIsRecreated(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{Config: vlanConfig(f, 100)},
			{
				PreConfig: func() { delete(f.switchState().vlans, 100) },
				Config:    vlanConfig(f, 100),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("fabricapi_vlan.v", plancheck.ResourceActionCreate)},
				},
				Check: func(*terraform.State) error {
					if !f.switchState().vlans[100] {
						return fmt.Errorf("VLAN 100 was not recreated")
					}
					return nil
				},
			},
		},
	})
}

func TestVlanResource_UnknownDeviceIsReported(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config:      strings.ReplaceAll(vlanConfig(f, 100), testSwitchIP, "10.9.9.9"),
			ExpectError: regexp.MustCompile(`No such device: 10\.9\.9\.9`),
		}},
	})
}

func TestVlanResource_ValidatesVlanId(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config:      vlanConfig(f, 4095),
			ExpectError: regexp.MustCompile(`(?s)vlan_id.*between 1 and 4094`),
		}},
	})
}

func TestVlanMemberResource_UpdateChangesOnlyTheDifference(t *testing.T) {
	f := newFakeFM(t)
	addr := "fabricapi_vlan_member.m"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config: vlanMemberConfig(f, "trunk", false, "Ethernet1", "Ethernet2"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(addr, "id", testSwitchIP+"/100/trunk"),
					tfresource.TestCheckResourceAttr(addr, "ports.#", "2"),
					func(*terraform.State) error {
						if got := strings.Join(f.switchState().members(100, true), ","); got != "Ethernet1,Ethernet2" {
							return fmt.Errorf("members = %s", got)
						}
						return nil
					},
				),
			},
			{
				Config:   vlanMemberConfig(f, "trunk", false, "Ethernet1", "Ethernet2"),
				PlanOnly: true,
			},
			{
				// Ethernet1 leaves, Ethernet3 joins, Ethernet2 is not touched.
				Config: vlanMemberConfig(f, "trunk", false, "Ethernet2", "Ethernet3"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if got := strings.Join(f.switchState().members(100, true), ","); got != "Ethernet2,Ethernet3" {
						return fmt.Errorf("members = %s", got)
					}
					return nil
				},
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           testSwitchIP + "/100/trunk",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"exclusive"},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if got := f.switchState().members(100, true); len(got) != 0 {
				return fmt.Errorf("members left after destroy: %v", got)
			}
			return nil
		},
	})
}

func TestVlanMemberResource_AccessPortsAndBareNumbers(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config: vlanMemberConfig(f, "access", false, "1", "2"),
				Check: func(*terraform.State) error {
					if got := strings.Join(f.switchState().members(100, false), ","); got != "Ethernet1,Ethernet2" {
						return fmt.Errorf("members = %s", got)
					}
					return nil
				},
			},
			{
				// The user's spelling is kept, so a bare number is not drift.
				Config:   vlanMemberConfig(f, "access", false, "1", "2"),
				PlanOnly: true,
			},
		},
	})
}

func TestVlanMemberResource_DriftNonExclusiveVersusExclusive(t *testing.T) {
	f := newFakeFM(t)
	addr := "fabricapi_vlan_member.m"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{Config: vlanMemberConfig(f, "trunk", false, "Ethernet1")},
			{
				// Another port joining the VLAN outside Terraform is not this resource's business.
				PreConfig: func() { f.switchState().setMember("Ethernet4", 100, true, true) },
				Config:    vlanMemberConfig(f, "trunk", false, "Ethernet1"),
				PlanOnly:  true,
			},
			{
				// A listed port leaving the VLAN is drift: it is added back.
				PreConfig: func() { f.switchState().setMember("Ethernet1", 100, true, false) },
				Config:    vlanMemberConfig(f, "trunk", false, "Ethernet1"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if !f.switchState().ports["Ethernet1"].trunk[100] {
						return fmt.Errorf("Ethernet1 was not added back")
					}
					return nil
				},
			},
			{
				// With exclusive the extra member (Ethernet4, added above) is drift and is removed.
				Config: vlanMemberConfig(f, "trunk", true, "Ethernet1"),
				Check: func(*terraform.State) error {
					if got := strings.Join(f.switchState().members(100, true), ","); got != "Ethernet1" {
						return fmt.Errorf("members = %s", got)
					}
					return nil
				},
			},
		},
	})
}

func TestVlanMemberResource_RefusalsAreReported(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{
			{
				Config:      vlanMemberConfig(f, "trunk", false, "Ethernet1", "Ethernet99"),
				ExpectError: regexp.MustCompile(`No such port\s+on\s+the\s+switch`),
			},
		},
	})
}

func TestVlanMemberResource_EmptyPortsNeedExclusive(t *testing.T) {
	f := newFakeFM(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config:      vlanMemberConfig(f, "trunk", false),
			ExpectError: regexp.MustCompile(`ports may be empty only with exclusive = true`),
		}},
	})
}

func TestVlansDataSource(t *testing.T) {
	f := newFakeFM(t)
	sw := f.switchState()
	sw.vlans[100], sw.vlans[200] = true, true
	sw.setMember("Ethernet1", 100, false, true)
	sw.setMember("Ethernet2", 200, true, true)
	sw.ports["Ethernet3"].down = true
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []tfresource.TestStep{{
			Config: f.providerConfig() + fmt.Sprintf(`
data "fabricapi_vlans" "s" {
  device_ip = %q
}
`, testSwitchIP),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "nos", "sonic"),
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "vlans.#", "2"),
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "ports.#", "4"),
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "ports.0.name", "Ethernet1"),
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "ports.0.access_vlan", "100"),
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "ports.1.trunk_vlans.0", "200"),
				tfresource.TestCheckResourceAttr("data.fabricapi_vlans.s", "ports.2.admin_state", "down"),
			),
		}},
	})
}

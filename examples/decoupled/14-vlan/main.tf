terraform {
  required_providers {
    fabricapi = {
      source  = "local/fabricapi"
      version = "1.0.0"
    }
  }
}

provider "fabricapi" {
  # Prefer environment variables:
  #   FABRIC_API_ENDPOINT  (Fabric Manager, e.g. https://<ones-host>:8443)
  #   FABRIC_API_AUTH_ENDPOINT, FABRIC_NAME
}

# One VLAN on one switch (Cumulus Linux, Arista EOS or SONiC). Re-applying changes nothing.
resource "fabricapi_vlan" "this" {
  device_ip = var.device_ip
  vlan_id   = var.vlan_id
}

# Tagged ports. Changing the list adds and removes only the difference. Ports that join
# the VLAN outside Terraform are left alone unless exclusive = true.
resource "fabricapi_vlan_member" "trunk" {
  count        = length(var.trunk_ports) > 0 ? 1 : 0
  device_ip    = fabricapi_vlan.this.device_ip
  vlan_id      = fabricapi_vlan.this.vlan_id
  tagging_mode = "trunk"
  ports        = var.trunk_ports
  exclusive    = var.exclusive
}

# Untagged ports.
resource "fabricapi_vlan_member" "access" {
  count        = length(var.access_ports) > 0 ? 1 : 0
  device_ip    = fabricapi_vlan.this.device_ip
  vlan_id      = fabricapi_vlan.this.vlan_id
  tagging_mode = "access"
  ports        = var.access_ports
  exclusive    = var.exclusive
}

# What the switch itself reports, after the changes above.
data "fabricapi_vlans" "switch" {
  device_ip  = var.device_ip
  depends_on = [fabricapi_vlan_member.trunk, fabricapi_vlan_member.access]
}

output "switch_nos" {
  value = data.fabricapi_vlans.switch.nos
}

output "switch_vlans" {
  value = data.fabricapi_vlans.switch.vlans
}

output "vlan_ports" {
  description = "Ports that carry the VLAN, tagged or untagged."
  value = [
    for p in data.fabricapi_vlans.switch.ports : p.name
    if p.access_vlan == var.vlan_id || contains(p.trunk_vlans, var.vlan_id)
  ]
}

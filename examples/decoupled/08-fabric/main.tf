terraform {
  required_providers {
    fabricapi = {
      source  = "local/fabricapi"
      version = "1.0.0"
    }
    local = {
      source  = "hashicorp/local"
      version = "~> 2.5"
    }
  }
}

provider "fabricapi" {
  # Prefer environment variables:
  #   FABRIC_API_ENDPOINT, FABRIC_NAME
  #   FABRIC_API_CONFIG_ENDPOINT (separate ONES UI config service host)
}

resource "fabricapi_fabric" "this" {
  name        = var.name
  type        = var.type
  description = var.description

  su_config      = var.su_config
  network_config = var.network_config
}

# devices can come from a JSON file (var.devices_file) instead of inline HCL — handy when
# the credential list already exists as a file (e.g. exported from a lab topology tool).
# The file takes precedence over var.devices when set.
locals {
  devices_effective = var.devices_file != "" ? jsondecode(file(var.devices_file)) : var.devices

  # Scenario 3/4 support: a hand-edited or externally-sourced YAML overrides the server's
  # own generated YAML at deploy time. Empty string means "use the server's current YAML".
  custom_yaml_effective = var.custom_yaml_path != "" ? file(var.custom_yaml_path) : ""
}

# Scenario 2 — "design a fabric and view the YAML": always fetched (read-only, no side
# effects), so `terraform apply`/`plan` lets you inspect the generated topology at any time,
# whether or not you ever deploy. Save it locally for review/hand-editing with:
#   terraform output -raw generated_yaml > fabric.review.yaml
data "fabricapi_fabric_yaml" "this" {
  fabric_name = fabricapi_fabric.this.name
}

resource "local_file" "generated_yaml" {
  filename = "${path.module}/fabric.generated.yaml"
  content  = data.fabricapi_fabric_yaml.this.yaml
  # This data source is re-fetched on every apply regardless of var.deploy, so once a prior
  # apply has deployed the fabric (step 1, uploadip, has run), the server's generated YAML
  # carries real device credentials — owner-only permissions, not the provider's 0777 default.
  file_permission      = "0600"
  directory_permission = "0700"
}

# NICo / NVCM settings (NVIDIA SpX RA only) — the ONES UI's NICo and NVCM dialogs. Each is
# created only when its variable is set, after the fabric and before the deploy below.
resource "fabricapi_nico_config" "this" {
  count = nonsensitive(var.nico != null) ? 1 : 0

  fabric_name     = fabricapi_fabric.this.name
  api_url         = var.nico.api_url
  token_url       = var.nico.token_url
  client_id       = var.nico.client_id
  client_secret   = var.nico.client_secret
  provider_org    = var.nico.provider_org
  tenant_org      = var.nico.tenant_org
  site_id         = var.nico.site_id
  server_machines = var.nico.server_machines
}

resource "fabricapi_nvcm_config" "this" {
  count = nonsensitive(var.nvcm != null) ? 1 : 0

  fabric_name       = fabricapi_fabric.this.name
  nautobot_url      = var.nvcm.nautobot_url
  nautobot_token    = var.nvcm.nautobot_token
  workflow_url      = var.nvcm.workflow_url
  render_url        = var.nvcm.render_url
  auth_mode         = var.nvcm.auth_mode
  token_url         = var.nvcm.token_url
  client_id         = var.nvcm.client_id
  client_secret     = var.nvcm.client_secret
  scope             = var.nvcm.scope
  audience          = var.nvcm.audience
  ca_certificates   = var.nvcm.ca_certificates
  nautobot_location = var.nvcm.nautobot_location
}

# Deploy is a separate, explicit step (opt-in via var.deploy) — it pushes the fabric's
# generated (or hand-edited, via var.custom_yaml_path) config onto real switches. Leave
# var.deploy=false to only design/review the fabric (Draft), same as before this resource
# existed.
resource "fabricapi_fabric_deploy" "this" {
  count = var.deploy ? 1 : 0

  fabric_name     = fabricapi_fabric.this.name
  description     = var.description
  deployment_type = var.deployment_type
  devices         = local.devices_effective
  custom_yaml     = local.custom_yaml_effective != "" ? local.custom_yaml_effective : null
  gateway         = var.gateway_deploy

  # NICo / NVCM must be set up before the fabric is deployed.
  depends_on = [fabricapi_nico_config.this, fabricapi_nvcm_config.this]
}

output "fabric_id" {
  value = fabricapi_fabric.this.id
}

output "generated_yaml" {
  description = "The fabric's current generated YAML — download/review with: terraform output -raw generated_yaml > fabric.review.yaml"
  value       = data.fabricapi_fabric_yaml.this.yaml
}

# NICo's sites and machines, once the NICo connection is saved: pick site_id (when NICo has
# several) and the serials for nico.server_machines from here — the UI's NICo dialog lists the same.
output "nico_sites" {
  value = try(fabricapi_nico_config.this[0].sites, null)
}

output "nico_machines" {
  value = try([for m in fabricapi_nico_config.this[0].machines : "${m.serial != "" ? m.serial : m.machine_id} · ${m.status}${m.mapped_server != "" ? " · mapped to ${m.mapped_server}" : ""}"], null)
}

output "nvcm_nautobot_namespace" {
  value = nonsensitive(var.nvcm != null) ? fabricapi_nvcm_config.this[0].nautobot_namespace : null
}

output "fabric_deploy_id" {
  value = var.deploy ? fabricapi_fabric_deploy.this[0].id : null
}

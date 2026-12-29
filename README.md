# Terraform Provider for Fabric API (`fabricapi`)

Terraform provider for managing Fabric API objects via standard Terraform workflows.

## Choose your workflow

- **Docker-based usage (recommended for most users)**: runs Terraform + provider inside a container.  
  See `README.docker.md`.
- **Local install (Make-based)**: builds and installs the provider into your local Terraform plugin dir.  
  See `README.make.md`.

## What this provider supports

### Resources

- **Tenants** (`fabricapi_tenant`): create/read/delete
- **Tenant servers** (`fabricapi_tenant_servers`): allocate/deallocate whole GPU servers (PATCH tenant). `shared=false` dedicates the server's E-W (UFM/NMX-C) GPUs to the tenant (ONES-managed); `shared=true` leaves them free for external assignment via `fabricapi_tenant_gpus`.
- **Per-GPU allocations** (`fabricapi_gpu_allocations`): map/unmap logical GPUs (G0–G7) on servers already attached to a tenant (POST `.../gpuAllocations`)
- **Tenant GPU ports** (`fabricapi_tenant_gpus`): assign/remove GPU ports for a tenant on externally-managed UFM/NMX-C fabrics (POST `.../tenants/{tenant}/gpus`); whole-server (`server_names`) or specific `gpu_ids`, optional UFM `membership`
- **VF assign** (`fabricapi_vf_assign`): bind/unbind HBN VF interfaces to a tenant VLAN (POST/DELETE `.../vf-interfaces/{vfId}/assign`)
- **VPC peering** (`fabricapi_vpcpeering`): create
- **Fabric** (`fabricapi_fabric`): create/delete a fabric via the ONES UI config service (POST `/api/config/addFabricData`, DELETE `/api/config/deletefabricbyname/{name}`) — requires provider `config_endpoint` / `FABRIC_API_CONFIG_ENDPOINT`. Inputs are grouped into two nested attributes mirroring the ONES UI's own fabric-creation steps: `su_config` (`number_of_sus`, `max_number_of_sus`, `hosts_per_su`, `tenant_ctrl`, optional `node_type` — defaults to `"dgx"` — `simulation_id`, and optional `rack_host_map` for `node_type` `"gb200"`/`"gb300"`/`"vr_nvl72"` — a nested SU→{rack→host count} map, required for those node types — a flat `host_map`/`hosts_per_su` is rejected, since ONES would apply it to every rack; optional `tenant_control` — `"ones"` (default) or `"external"`, the ONES UI's "Tenant control" radio, sent as `isOnesControlled`) and `network_config` (east-west via `enable_east_west_networking` + `starting_subnet_gpu`, with optional `network_type` (`"ethernet"`/`"infiniband"` — the provider derives the fabric's `gpuScaleMode` from it and `node_type`, like the UI; InfiniBand takes no GPU subnet) and `ew_tenant_aware`; optional `starting_subnet_tenants` (tenant compute IP pool, External tenant control only); north-south via `enable_north_south_networking` + required `starting_subnet_cpu`, with optional `dedicated_storage`/`starting_subnet_storage`; optional `ns_bgp_mode` — `"numbered"` (default; `"unnumbered"` when `dpu_hbn` is on with N-S, like the UI) or `"unnumbered"`, which makes ONES set `BGP_U: true` in the generated fabric YAML (requires N-S networking; `BGP_U` is fabric-wide in ONES, so it also applies to E-W); optional `dpu_hbn` to enable DPU/HBN offload on the east-west network — GPU hosts connect through a BlueField DPU running HBN instead of directly to the E-W leaf, devices on an HBN fabric are then managed with `fabricapi_vf_interfaces`/`fabricapi_vf_assign`, not the server/GPU allocation resources; optional `is_vxlan_fabric` for fabric-wide tenant segmentation — VXLAN when true, VLAN when false (default, matching the UI; forced to VXLAN with `dpu_hbn` or SONiC on non-Aviz types); optional `storage_tenant_aware` for whether storage NICs participate in tenant isolation, default false; optional `gateway` to add the external Aviz gateway on the border leafs (needs N-S); and, for NVIDIA SpX RA only, optional `nico_enabled` (NVIDIA Infra Controller manages the DPUs; needs N-S, turns on `dpu_hbn` and BGP unnumbered) and `ew_config_manager` — `"ONES"` (default) or `"NVCM"`, NVCM configures the E-W switches). `node_type` covers the ONES UI's GPU Node choices: `"hgx_32"`/`"hgx_64"` (H100/H200/B200), `"b300_32"`/`"b300_64"`, `"gb200"`, `"gb300"`, `"rtxpro_4"`/`"rtxpro_8"`, and `"vr_nvl72"` (Vera Rubin, Aviz RA 1.0 only). `type` is restricted to `"NVIDIA SpX RA"`, `"Aviz RA 1.0"`, `"NVIDIA SpX RA 1.3"`, or the older `"NVIDIA SpX RA 2.1"` (still accepted). Fabrics are created one at a time: ONES corrupts topologies generated concurrently. Inputs are checked against the same limits and messages as the ONES UI (SU/host/rack counts, node types per fabric type, subnet format and overlap) before anything is sent.
- **NICo config** (`fabricapi_nico_config`): connect an NVIDIA SpX RA fabric to NVIDIA Infra Controller and map its GPU servers to NICo machines, like the ONES UI's NICo dialog (POST `/api/config/fabrics/{fabric}/nico/test`, PUT `.../nico/config`, PUT `.../nico/servers/{server}`). `site_id` is picked automatically when NICo has one site. Read-only `sites` and `machines` list NICo's sites and the site's machines (serial, status, mapped server) once the connection is saved, so `site_id` and `server_machines` can be picked from `terraform output`. No delete API, so destroy only removes it from state
- **NVCM config** (`fabricapi_nvcm_config`): connect an NVIDIA SpX RA fabric to NVIDIA NVCM and set its Nautobot location, like the ONES UI's NVCM dialog (POST `.../nvcm/connection/test`, PUT `.../nvcm/connection`, PUT `.../nvcm/config`); destroy deletes the connection
- **Fabric deploy** (`fabricapi_fabric_deploy`): deploy a `fabricapi_fabric` — uploads real device credentials, SSH-validates switches/servers (hard-fails on any failure), pushes credentials to inventory, pushes generated config to real switches, marks the fabric Deployed; matches the ONES UI's "Deploy Fabric" sequence (`uploadip` → `validateswitch`/`validateserver` → `updateinventory` → `/api/config` → `updatefabricstatus`). Before uploading anything it runs the UI's Deploy-page gates: a NICo fabric needs `fabricapi_nico_config` saved with every GPU server mapped, an NVCM fabric needs `fabricapi_nvcm_config` saved, and a gateway fabric needs `gateway-00` in `devices` with its IP and credentials: ONES logs in to the gateway with that username and password (or with `gateway.api_token` if set), written in place of the generated placeholder token into the YAML that is deployed, which ONES also stores as the fabric's YAML. The gateway is not SSH-validated, like in the UI. UFM/NMX/border-leaf-port flows aren't implemented. No known undeploy API, so destroy only removes it from state. Set `custom_yaml` to deploy a hand-edited or externally-sourced YAML instead of the server's own generated one
- **Inventory sync** (`fabricapi_inventory_sync`): force an immediate UFM inventory reconcile (POST `.../fabrics/{fabric}/inventorySync`)
- **Network policy** (`fabricapi_network_policy`): allow traffic from a source (whole tenant or service endpoints) to a destination (POST/PATCH/DELETE `.../fabrics/{fabric}/networkpolicy`); Fabric Manager pushes the config to the devices before answering. Adding endpoints updates the policy in place; removing an endpoint, or changing a side's type/tenant/service, replaces it, since Fabric Manager can only add endpoints. Fabrics with External tenant control only; names are at most 24 characters
- **Webhooks** (`fabricapi_webhook`, `fabricapi_fabric_webhook`, `fabricapi_tenant_webhook`): register where Fabric Manager POSTs event notifications — globally (`/webhooks`, optionally filtered by fabric/tenant names), per fabric (`fabric.deploy`/`fabric.delete`) or per tenant (`tenant.*`). A fabric or tenant holds at most one registration; the provider refuses to silently overwrite one it didn't create
- **IPAM config** (`fabricapi_ipam_config`): turn IPAM on for a fabric in `static` or `dhcp` mode (PATCH `.../fabrics/{fabric}/ipam/config`); destroy turns it off. Fabrics with External tenant control only; changing `mode` replaces the resource
- **VLAN** (`fabricapi_vlan`) and **VLAN members** (`fabricapi_vlan_member`): create a VLAN and manage its tagged (`trunk`) or untagged (`access`) member ports on one Cumulus Linux, Arista EOS or SONiC switch (POST `.../netops/{ip}`). Every operation is idempotent, so a repeat apply changes nothing; changing `ports` adds and removes only the difference. Ports that join the VLAN outside Terraform are ignored unless `exclusive = true`. Fabric Manager refuses a request it cannot apply as asked (missing VLAN or port, a VLAN still in use) and the error names the switch and the reason
- **DHCP reconcile / retry** (`fabricapi_dhcp_reconcile`, `fabricapi_tenant_dhcp_retry`): re-apply the tenant DHCP subnets to the fabric's Kea server (POST `.../dhcp/reconcile`, `.../tenants/{tenant}/dhcp/retry`); action-style, re-run by changing `triggers`
- **NMX-C domain** (`fabricapi_nmxc_domain`): register/deregister an NVIDIA NMX-C (NVLink) domain controller on a fabric (PATCH `.../nmxc/domains`, operation `ADD`/`DELETE`); no update API, so changing `host`/`port`/`use_tls` replaces the resource. Destroy refuses while the domain still has tenant partitions assigned
- **NMX-C domain action** (`fabricapi_nmxc_domain_action`): run `reset` (manual reconnect of a DEGRADED domain) or `factory_reset` (**destructive** — wipes every partition on the controller) against an NMX-C domain controller (`POST /api/nmxc/domains/{id}/reset`\|`/factory-reset`); action-style, re-run by changing `triggers`
- **Topology check** (`fabricapi_topology_check`): run a synchronous, on-demand live topology check — re-collect LLDP and diff it against the deployed intent — in one HTTP response (POST `.../checkTopology`); action-style, mutually exclusive per fabric with the async `fabricapi_topology_audit`
- **Config diff** (`fabricapi_config_diff`): live-diff a device's running config against what Fabric Manager orchestrated for it (POST `/getConfigDiff`) — **not read-only**, briefly pauses/resumes the device's telemetry; action-style
- **Fabric inventory** (`fabricapi_fabric_inventory`): own a fabric's entire pre-deploy device list (PATCH `.../editInventoryData`, which fully replaces the list on every apply — there's no safe per-device patch API; destroy removes every device via `DELETE .../inventory`)
- **Fabric settings** (`fabricapi_fabric_settings`): edit a handful of fabric-level settings in place without `fabricapi_fabric`'s full-replace semantics (PATCH `.../editFabricData`) — `description`, `cnpq` (ECN congestion-notification queue), `num_of_sus`/`max_num_of_sus`
- **Cable profiles** (`fabricapi_cable_profile_global`, `fabricapi_cable_profile_switch`): manage PFC cable-length profiles applied by SU/role scope or to specific ports on one switch (POST/PATCH/DELETE `.../qos/cable-profiles/...`); applies synchronously, optimistic concurrency via the profile's `version`. Refuses on NVCM-managed fabrics (configure those through NVCM instead)

### Data sources

- **Tenants** (`fabricapi_tenants`): list tenant names for a fabric
- **Available servers** (`fabricapi_available_servers`): list free GPU server hostnames (GET `.../available_servers`)
- **VF interfaces** (`fabricapi_vf_interfaces`): list HBN VF interfaces for a GPU server (GET `.../vf-interfaces`)
- **Fabric YAML** (`fabricapi_fabric_yaml`): fetch a fabric's current generated YAML for review (GET `/fabrics/{name}`) — design-only inspection, no deploy side effects
- **Network policies** (`fabricapi_network_policies`): list a fabric's network policies
- **Webhooks** (`fabricapi_webhooks`): list global webhook registrations
- **IPAM config** (`fabricapi_ipam_config`): read a fabric's IPAM mode and settings
- **VLANs** (`fabricapi_vlans`): read a switch's VLANs and per-port VLAN membership (GET `.../netops/{ip}/vlans`)
- **IPAM addresses** (`fabricapi_tenant_ip_addresses`, `fabricapi_server_ip_addresses`, `fabricapi_tenant_compute_ip`): a tenant's pool and allocations (all pages), every address a server holds, or one server's address within a tenant
- **Tenant DHCP** (`fabricapi_tenant_dhcp`): a tenant's DHCP subnet, whether Kea is serving it, and its leases
- **Rail CIDRPools** (`fabricapi_rail_cidr_pools`, `fabricapi_rail_cidr_pool`): the CIDRPool manifests for a SpectrumX fabric's East-West rails
- **UFM credentials validate** (`fabricapi_ufm_creds_validate`): check UFM connection details against the live controller before saving them to a fabric (POST `/ValidateUfmCreds`) — not fabric-scoped, a failed check is still `valid = false`, not an error
- **NMX-C domain probe** (`fabricapi_nmxc_domain_probe`): check reachability/configuration of candidate NMX-C controllers before registering them (POST `.../nmxc/domains/probe`)
- **NMX-C inventory** (`fabricapi_nmxc_inventory`): fabric-wide NMX-C domain/GPU/health snapshot (GET `.../nmxc/inventory`), served from Fabric Manager's own DB
- **Day-1 config status** (`fabricapi_day1_config_status`): per-device orchestration/verification status for an intent (GET `/getDay1ConfigStatus`)
- **Intent validation** (`fabricapi_intent_validation`): whether an intent's last derivation succeeded (GET `/getIntentValidation`)
- **Intent derivation logs** (`fabricapi_intent_derivation_logs`): the raw intent-derivation log for one device (GET `/getIntentDerivationLogs`)
- **Fabric inventory** (`fabricapi_fabric_inventory`): read-only pre-deploy device list (GET `/getInventoryByFabricName/{name}`); device passwords are never returned
- **Fabric inventory ports/hosts** (`fabricapi_fabric_inventory_ports`, `fabricapi_fabric_inventory_hosts`): per-host port allocation from Fabric Manager's DB, or a live host list queried from UFM directly — UFM/InfiniBand fabrics only
- **Switch PFC** (`fabricapi_switch_pfc`): a switch's live PFC/cable-profile state read directly from the device (GET `.../switches/{hostname}/qos/pfc`) — brownfield visibility regardless of who configured it

The network policy, webhook, IPAM, DHCP, rail CIDRPool, NMX-C, cable profile, UFM credential, and intent/config-drift APIs (ONES 4.4+) are served by Fabric Manager itself and are not proxied by the ONES UI gateway (`https://<ones-host>/api/fm/...`), which answers them with the UI's HTML page. Point `endpoint` at Fabric Manager directly, `https://<ones-host>:8443`, and `auth_endpoint` at the ONES login, `https://<ones-host>/api/user`. All of these calls are synchronous.

## Examples (copy/paste friendly)

- **Decoupled roots (recommended)**: `examples/decoupled/`
  - `01-tenant`: tenant lifecycle
  - `02-servers`: whole-server GPU allocation/deallocation
  - `03-vpcpeering`: VPC peering
  - `04-gpu-allocations`: per-GPU allocation/deallocation on shared servers
  - `04-gpus`: external GPU-port assign/remove on UFM/NMX-C fabrics
  - `05-available-servers`: lookup free servers before allocate (read-only)
  - `06-vf-interfaces`: lookup HBN VF interfaces on a server (read-only)
  - `07-vf-assign`: bind/unbind a VF to a tenant VLAN
  - `08-fabric`: create a fabric via the ONES UI config service
  - `09-network-policy`: create/extend/delete a network policy
  - `10-webhooks`: global, fabric and tenant webhook registrations
  - `11-ipam`: turn IPAM on (static or DHCP) and read pools/addresses
  - `12-dhcp`: read a tenant's DHCP subnet and leases; reconcile/retry DHCP
  - `13-rail-cidrpools`: read the rail CIDRPool manifests (read-only)
  - `14-vlan`: create a VLAN and manage its member ports on one switch

- **State files**: each root keeps its own state; use one consistent `tenant_name` across those commands for the same tenant, new state filenames for a different tenant, and follow the guides for VPC peering cleanup. See **How state files relate to tenants** in `README.docker.md` or `README.make.md`.

Start here for exact commands: `examples/decoupled/README.md`.

## Versioning Policy

This repository's version follows [Semantic Versioning (SemVer)](https://semver.org/) (`MAJOR.MINOR.PATCH`) and is maintained **independently** of AVIZ ONES Spectrum-X platform releases — a version bump here does not imply a corresponding change in the ONES platform version, and vice versa.
- MAJOR: Incremented for breaking, backward-incompatible changes (e.g., 2.0.0)
- MINOR: Incremented when adding new, backward-compatible features or functionality (e.g., 2.1.0)
- PATCH: Incremented for backward-compatible bug fixes and small corrections (e.g., 2.1.1)

### Compatibility Matrix

| Terraform-provider-fabricapi | Supported ONES Version |
|------------------------------|------------------------|
| v1.1.0                       | 4.2.1                  |
| v1.3.0                       | 4.4                    |


## Quick links

- **Docker guide**: `README.docker.md`
- **Make/local guide**: `README.make.md`
- **Reusable identity file**: `examples/fabric-identity.md`
- **Contributing / development**: `CONTRIBUTING.md`


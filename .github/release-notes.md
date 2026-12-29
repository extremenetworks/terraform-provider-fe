# terraform-provider-fe v1.0.1

**Registry address:** `registry.terraform.io/extremenetworks/fe`

This is a packaging and compliance release. **There are no functional changes to the provider:** no resource, data source, action or provider setting changed, and the supported Fabric Engine and Terraform versions are the same as in v1.0.0. The complete v1.0.0 release notes follow the changes below, unchanged.

## What's new in v1.0.1

### Security policy (`SECURITY.md`)

- **Vulnerability reporting address.** The v1.0.0 `SECURITY.md` still held a placeholder for the security contact. It now says to report vulnerabilities to Extreme Networks PSIRT at **psirt@extremenetworks.com**. Do not open a public issue for a security problem.
- **`SECURITY.md` is in the release archive.** The archive now ships the security policy, so it is available offline with the binary.

### Licences and notices

- **Third-party licences.** Every release archive now includes `THIRD_PARTY_LICENSES`: the licence and notice files of each third-party module compiled into the provider, unchanged, plus a CSV that lists them.
- **Archive contents.** The archive contains the provider binary, `LICENSE`, `README.md`, `CHANGELOG.md`, `SECURITY.md` and `THIRD_PARTY_LICENSES`.
- **Copyright headers.** Every source file, generated code included, now carries the Extreme Networks copyright header.

### Build and dependencies

- Updated indirect Go module dependencies, including `golang.org/x/crypto`, `golang.org/x/net`, `github.com/cloudflare/circl` and `github.com/ProtonMail/go-crypto`.
- Updated the GitHub Actions used by the build and release pipeline.

### Upgrading from v1.0.0

No configuration or state changes are needed. Keep `version = "~> 1.0"` to receive this release.

---

# Original v1.0.0 release notes

The text below is the v1.0.0 release note, unchanged.

---

# terraform-provider-fe v1.0.0

**Release date:** 2026-12-15
**Registry address:** `registry.terraform.io/extremenetworks/fe`
**Supported devices:** Extreme Networks Fabric Engine 9.3.1 through 9.4.1
**Requires:** Terraform 1.14 or newer (Terraform plugin protocol 6)

This is the first stable release of the Terraform provider for **Extreme Networks Fabric Engine**. It manages Fabric Engine switches through the device's on-box OpenAPI, so you can configure interfaces, link aggregation, VLANs, auto-sense and the Campus Fabric (SPBM and IS-IS) as code, and read device configuration and operational state into your Terraform plans.

---

## Highlights

- **10 resources, 24 data sources and 4 actions.** Every object has documentation and an example.
- **Adopt what already exists.** Resources adopt existing device configuration on first apply and change only the settings that differ. Most can also be imported.
- **Read configuration and state.** Data sources return both configured settings and operational state for ports, LAGs, VLANs, auto-sense, SPBM and IS-IS.
- **Actions** (Terraform 1.14+) run one-off operations: an Ethernet cable test, dual-speed and VIM port speed changes, CLI commands, and raw HTTP requests to the device API.
- **Built for real networks.** Lazy login with one automatic re-login after an HTTP 401, retries of transient failures, a cap on concurrent device requests, TLS 1.2 or newer, and private-CA trust through `ca_cert`.
- **Multiple devices.** One provider block manages one device. Declare the provider once per device with an `alias`.

---

## What's included

### Resources (10)

| Resource | What it manages | Import ID example |
|---|---|---|
| `fe_ethernet_interface` | Settings of an existing Ethernet port | `1:2` |
| `fe_ethernet_port_global` | Global Ethernet port settings (one per device) | `global` |
| `fe_ethernet_link_flap_detection` | Global link-flap detection settings (one per device) | `global` |
| `fe_lag` | A link aggregation group (LAG) | `25` |
| `fe_vlan` | A VLAN, with its optional C-VLAN I-SID binding and port / LAG membership | `100` |
| `fe_autosense` | Global auto-sense settings (one per device) | `global` |
| `fe_autosense_port` | Auto-sense settings of one port | `1:5` |
| `fe_spbm_global_settings` | Global SPBM settings (one per device) | `global` |
| `fe_spbm_instance` | An SPBM instance for the HOME or REMOTE area, including its backbone VLANs | `HOME/7` |
| `fe_isis_global_settings` | IS-IS global settings for the HOME or REMOTE area | `HOME` |

### Data sources (24)

| Area | Data sources |
|---|---|
| Ethernet | `fe_ethernet_interface`, `fe_ethernet_interfaces`, `fe_ethernet_interface_state`, `fe_ethernet_interfaces_state`, `fe_ethernet_port_global`, `fe_ethernet_link_flap_detection`, `fe_ethernet_link_flap_detection_state`, `fe_ethernet_eee_states` |
| LAG | `fe_lag`, `fe_lags`, `fe_lag_state`, `fe_lag_states` |
| VLAN | `fe_vlan`, `fe_vlans`, `fe_vlan_state`, `fe_vlans_state` |
| Auto-sense | `fe_autosense`, `fe_autosense_port`, `fe_autosense_ports`, `fe_autosense_port_states` |
| Campus Fabric | `fe_spbm_global_settings`, `fe_spbm_instance`, `fe_isis_global_settings` |
| Device | `fe_openapi_state` (OpenAPI application and schema versions) |

### Actions (4, require Terraform 1.14 or newer)

| Action | What it does |
|---|---|
| `fe_ethernet_cable_test` | Starts a cable test on an existing port. Copper (baseT) ports only. It briefly disrupts an active connection. |
| `fe_ethernet_interface_speed_set` | Sets the speed of a dual-speed transceiver, a group of VIM ports, or all VIM ports. |
| `fe_cli` | Runs CLI commands in order through the device CLI API. |
| `fe_http_req` | Sends an HTTP request to the device using the provider's connection and authentication. |

---

## Before you begin

1. **A Linux/amd64 machine to run Terraform on.** The provider binary in this release is built only for Linux on amd64 (x86-64). It does not run natively on macOS, Windows or Arm. On those systems, run Terraform in a Linux/amd64 environment such as a container, a virtual machine or a CI runner.
2. **A Fabric Engine switch, version 9.3.1 through 9.4.1, with the OpenAPI service enabled.** Other versions are not supported in this release.
3. **Terraform 1.14 or newer** on the machine that runs the provider.
4. **Network access** from that machine to the switch's HTTPS OpenAPI endpoint. Include the port in `host` if your switch does not use the default HTTPS port, for example `https://10.0.0.1:9443`.
5. **Credentials** for an account that is allowed to change configuration, or a pre-generated API token.
6. **TLS trust.** Fabric Engine versions before 9.4.2 support only self-signed device certificates. For a lab, set `insecure = true`. For anything else, supply the device's certificate through `ca_cert` so credentials go only to the device you expect.

---

## Quick start

### 1. Declare the provider

```hcl
terraform {
  required_providers {
    fe = {
      source  = "extremenetworks/fe"
      version = "~> 1.0"
    }
  }
}

provider "fe" {
  host     = var.fe_host
  username = var.fe_username
  password = var.fe_password
  insecure = true # Lab use only.
}
```

Every setting can instead come from the environment, which keeps secrets out of your configuration:

```bash
export FE_HOST=https://10.0.0.1
export FE_USERNAME=admin
export FE_PASSWORD='...'
export FE_INSECURE=true   # lab only
```

### 2. Check the connection

```hcl
data "fe_openapi_state" "device" {}

output "application_version" {
  value = data.fe_openapi_state.device.application_version
}
```

```bash
terraform init
terraform plan -parallelism=3
```

`terraform validate` and plans that need no device data do not contact the switch, because login happens only when it is needed.

### 3. Manage something

```hcl
# An LACP LAG with two member ports. LACP and VLACP need a non-zero lacp_key.
resource "fe_lag" "uplink" {
  id           = "25"
  name         = "uplink"
  mode         = "LACP"
  lacp_key     = "10"
  member_ports = ["1:3", "1:4"]
}

resource "fe_vlan" "users" {
  id        = 100
  name      = "vlan1"
  stp_name  = "0"
  vlan_type = "PORT_MSTP_RSTP"
  vr_name   = "GlobalRouter"
}
```

Port names use the colon form, for example `1:3`. Use ports and IDs that are free on your switch.

### 4. Bring existing configuration under Terraform

```bash
terraform import fe_lag.uplink 25
terraform import fe_vlan.users 100
terraform import fe_ethernet_interface.access 1:2
```

Import IDs for every resource are in the resource table above and in each resource's documentation page.

### 5. Manage several switches

```hcl
provider "fe" {
  alias    = "core2"
  host     = "https://10.0.0.2"
  username = var.fe_username
  password = var.fe_password
}

data "fe_openapi_state" "core2" {
  provider = fe.core2
}
```

---

## Provider settings

| Setting | Environment variable | Default | Notes |
|---|---|---|---|
| `host` | `FE_HOST` | none | Device base URL, for example `https://10.0.0.1`. Must start with `https://` (or `http://` for a lab device) and must not contain credentials. |
| `username` | `FE_USERNAME` | none | Not used when `token` is set. |
| `password` | `FE_PASSWORD` | none | Sensitive. Not used when `token` is set. |
| `token` | `FE_TOKEN` | none | Pre-generated API token. When set, no login is performed. |
| `token_ttl` | `FE_TOKEN_TTL` | device default (24 hours) | Lifetime of the token the provider generates, 60 to 86400 seconds. Cannot be combined with `token`. |
| `base_path` | `FE_BASE_PATH` | `rest/openapi` | OpenAPI path on the device. |
| `insecure` | `FE_INSECURE` | `false` | Skips TLS certificate checks (lab only). Every plan and apply shows a warning. |
| `ca_cert` | `FE_CA_CERT` | none | PEM text (not a file path) of the CA that signed the device certificate, for example `file("device-ca.pem")`. Cannot be combined with `insecure = true`. |
| `timeout` | `FE_TIMEOUT` | `60` | Per-request timeout in seconds, 1 to 600. |
| `retries` | `FE_RETRIES` | `3` | Retries for transient failures (HTTP 429, 502, 503, 504, and network errors on reads). A resource create (POST) is never retried. |
| `max_concurrent_requests` | `FE_MAX_CONCURRENT_REQUESTS` | `3` | Most API requests in flight to one device, 1 to 16, whatever Terraform's `-parallelism`. Configuration changes are always sent one at a time. |
| `debug` | `FE_DEBUG` | `false` | Asks the device to log debug details for every API request. For troubleshooting only. The logged details include the decoded login token. |
| `debug_lvl` | `FE_DEBUG_LVL` | device default | `1` or `2`. Requires `debug = true`. |

The provider settings are never written to Terraform state.

---

## Things to know

### How resources treat existing configuration

- **Adopt on create.** `fe_lag`, `fe_vlan`, `fe_spbm_instance`, `fe_isis_global_settings` and `fe_autosense` read the device first and adopt what is already there. `fe_lag` and `fe_spbm_instance` adopt an existing object only when it matches every value you configure. If it does not match, import it first and then change it.
- **Omitted settings are kept.** Settings you leave out keep their current value on the device.
- **Only one per object.** Declare at most one `fe_autosense` per switch, one `fe_isis_global_settings` per area, and one `fe_spbm_instance` per instance and area.

### What `terraform destroy` does

| Resource | On destroy |
|---|---|
| `fe_ethernet_interface`, `fe_ethernet_port_global`, `fe_spbm_global_settings`, `fe_isis_global_settings` | Removed from state only. The device is not changed. |
| `fe_ethernet_link_flap_detection`, `fe_autosense`, `fe_autosense_port` | The settings are reset to documented defaults, because they cannot be deleted. Resetting `fe_autosense_port` enables auto-sense on the port. |
| `fe_lag`, `fe_vlan` | The object is deleted. Destroying a LAG does not restore its ports' earlier access-VLAN membership. |
| `fe_spbm_instance` | The HOME instance is deleted. A REMOTE instance is removed from state only. |

### Campus Fabric (SPBM and IS-IS)

- Creating, adopting, updating or deleting an SPBM instance requires SPBM configuration mode (`spbm_config_mode`) to be enabled on the switch. Changing `spbm_config_mode` requires saving the device configuration and rebooting separately.
- Backbone VLANs (B-VLANs) do not have to exist when the instance is created, but they must exist before IS-IS is enabled, or the device reports "SPBM Vlan must exist".
- Reference the HOME instance's `id` from dependent resources so Terraform orders them correctly.
- **IS-IS peer changes are disruptive.** To change the peer, the provider temporarily disables IS-IS for the area, resets the Default peer to IPv4 `0.0.0.0` and VLAN 0, applies your peer settings, and then restores the admin state. If a later step fails, IS-IS can be left disabled or the peer left reset until you re-apply. Apply such changes only in a maintenance window.

### Ports and LAGs

- Port names use the colon form, for example `1:2`.
- **Adding a port to a LAG can remove the port's access-VLAN membership** on Fabric Engine. The provider does not save or restore VLAN configuration.
- **A LAG in `VLACP` mode enables the switch's global VLACP setting**, and on some switches it stays enabled after the LAG is destroyed. The provider does not disable it, because other LAGs may depend on it.
- `fe_ethernet_interface` never creates a port. It adopts an existing one.
- `fe_ethernet_cable_test` works on copper ports only and briefly disrupts an active connection.

### Actions

- `fe_cli` can change configuration that other Terraform resources manage, so a later plan can show drift you caused. Use it for one-off commands.
- `fe_http_req` hides response bodies by default. Set `show_out = true` to display them in the action output.

### Security and state

- **Treat Terraform state as secret.** It holds the device's network layout, and the auto-sense authentication keys of `fe_autosense` in clear text. Marking them `Sensitive` hides them from plan and apply output, not from the state file.
- Use a remote backend that encrypts state at rest and in transit and restricts who can read it. Do not use local state outside a lab and never commit `*.tfstate` files.
- Supply passwords and keys through sensitive variables or a secrets manager, not as literals in your configuration.
- Prefer `ca_cert` over `insecure = true`.

---

## Known limitations

- **Coverage:** this release covers the resources, data sources and actions listed above. Other Fabric Engine configuration areas are not yet available as typed resources. The `fe_cli` and `fe_http_req` actions can send one-off CLI commands and API requests to the device.
- **Supported versions:** Fabric Engine 9.3.1 through 9.4.1 and Terraform 1.14 or newer.
- **Self-signed certificates:** Fabric Engine versions before 9.4.2 support only self-signed device certificates.
- **Testing:** the repository's acceptance tests run against a simulated device.

---

## Support and feedback

- Report bugs and request features on GitHub: https://github.com/extremenetworks/terraform-provider-fe/issues. Include the Fabric Engine version, the provider version, your configuration with secrets removed, and the Terraform error output.
- Report security vulnerabilities as described in `SECURITY.md` in the repository, not in a public issue.
- Contributions are welcome. See `CONTRIBUTING.md`.

---

## Upgrading

This is the first stable release. Pin with `version = "~> 1.0"` to receive compatible updates within 1.x.

---

## Verifying the download

Each release publishes the platform archives, a `SHA256SUMS` file, its GPG signature, the Registry manifest. Terraform verifies the checksums and signature automatically on `terraform init` when you install from the Registry.


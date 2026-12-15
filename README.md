# Terraform Provider for Extreme Networks Fabric Engine

Manage [Extreme Networks Fabric Engine](https://www.extremenetworks.com/) (VOSS) devices with Terraform, through the on-box OpenAPI.

- Registry address: `registry.terraform.io/extremenetworks/fe`
- Resource and data source prefix: `fe_`
- Terraform requirement: Terraform 1.14 or newer
- Protocol: Terraform plugin protocol 6
- Device requirement: Fabric Engine with the OpenAPI available (VOSS 9.3.1 - VOSS 9.4.1)

## Usage

```hcl
terraform {
  required_providers {
    fe = {
      source = "extremenetworks/fe"
    }
  }
}

provider "fe" {
  host     = "https://10.0.0.1"
  username = var.fe_username
  password = var.fe_password
}
```

Every setting can also come from the environment: `FE_HOST`, `FE_BASE_PATH`, `FE_USERNAME`, `FE_PASSWORD`, `FE_TOKEN`, `FE_INSECURE`, `FE_CA_CERT`, `FE_TIMEOUT`, `FE_RETRIES`, `FE_MAX_CONCURRENT_REQUESTS`, `FE_DEBUG`, `FE_DEBUG_LVL`. One provider block manages one device; use `alias` for several (see `examples/provider/provider.tf`). Full reference: [docs/](docs/).

## Supported objects

| Type | Name |
|---|---|
| Resource | `fe_autosense`, `fe_autosense_port`, `fe_ethernet_interface`, `fe_ethernet_link_flap_detection`, `fe_ethernet_port_global`, `fe_isis_global_settings`, `fe_lag`, `fe_slpp_global_settings`, `fe_slpp_port`, `fe_slpp_vlan`, `fe_spbm_global_settings`, `fe_spbm_instance`, `fe_vlan` |
| Data source | `fe_autosense`, `fe_autosense_port`, `fe_autosense_port_states`, `fe_autosense_ports`, `fe_ethernet_eee_states`, `fe_ethernet_interface`, `fe_ethernet_interface_state`, `fe_ethernet_interfaces`, `fe_ethernet_interfaces_state`, `fe_ethernet_link_flap_detection`, `fe_ethernet_link_flap_detection_state`, `fe_ethernet_port_global`, `fe_isis_global_settings`, `fe_lag`, `fe_lag_state`, `fe_lag_states`, `fe_lags`, `fe_vlan_state`, `fe_vlan`, `fe_vlans_state`, `fe_vlans`, `fe_openapi_state`, `fe_slpp`, `fe_slpp_global_settings`, `fe_slpp_port`, `fe_slpp_state`, `fe_slpp_vlan`, `fe_spbm_global_settings`, `fe_spbm_instance` |
| Action | `fe_ethernet_cable_test`, `fe_ethernet_interface_speed_set`, `fe_cli`, `fe_http_req` (Terraform 1.14 or later) |

## Development

Requires Go (version in `go.mod`), `golangci-lint` v2 and Terraform.

```bash
make build      # compile
make fmt        # gofmt -s
make lint       # golangci-lint run
make test       # unit tests
make testacc    # acceptance tests (TF_ACC=1) against the simulated device; needs the terraform CLI
make generate   # copyright headers, terraform fmt on examples, docs
```

The schemas in `internal/provider/*/generated/` come from the Fabric Engine OpenAPI through `tfplugingen-openapi` and
`tfplugingen-framework`. [gen/README.md](gen/README.md) has the commands, the generator configs and the checklist for
regenerating them.

To try a local build, add a dev override to `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "extremenetworks/fe" = "/path/to/go/bin"
  }
  direct {}
}
```

then run `go install .` Before running the usual Terraform CLI commands, run the command `terraform init`.

See the developer guide in [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow, checks and tests, and [SECURITY.md](SECURITY.md) for reporting vulnerabilities.

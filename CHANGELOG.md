## Unreleased

FEATURES:

* **New Resource:** `fe_slpp_global_settings`
* **New Resource:** `fe_slpp_port`
* **New Resource:** `fe_slpp_vlan`
* **New Data Source:** `fe_slpp`
* **New Data Source:** `fe_slpp_global_settings`
* **New Data Source:** `fe_slpp_port`
* **New Data Source:** `fe_slpp_state`
* **New Data Source:** `fe_slpp_vlan`

## 1.0.1

NOTES:

Packaging and compliance release. No functional changes to the provider.

* Vulnerabilities are reported to Extreme Networks PSIRT at psirt@extremenetworks.com (SECURITY.md replaces the v1.0.0 placeholder contact). SECURITY.md is now part of the release archive.
* Every release archive includes `THIRD_PARTY_LICENSES`: the licence and notice files of each third-party module compiled
  into the provider, unchanged, and a CSV listing them.
* Every source file carries the Extreme Networks copyright header, generated code included.
* Updated indirect Go module dependencies and the GitHub Actions used by the build and release pipeline.

## 1.0.0

FEATURES:

* **New Resource:** `fe_isis_global_settings`
* **New Resource:** `fe_spbm_instance`
* **New Data Source:** `fe_isis_global_settings`
* **New Data Source:** `fe_spbm_instance`
* **New Resource:** `fe_spbm_global_settings`
* **New Data Source:** `fe_spbm_global_settings`
* **New Data Source:** `fe_ethernet_eee_states`
* **New Data Source:** `fe_ethernet_interface`
* **New Data Source:** `fe_ethernet_interface_state`
* **New Data Source:** `fe_ethernet_interfaces`
* **New Data Source:** `fe_ethernet_interfaces_state`
* **New Data Source:** `fe_ethernet_link_flap_detection`
* **New Data Source:** `fe_ethernet_link_flap_detection_state`
* **New Data Source:** `fe_ethernet_port_global`
* **New Action:** `fe_ethernet_cable_test`
* **New Action:** `fe_ethernet_interface_speed_set`
* **New Resource:** `fe_ethernet_interface`
* **New Resource:** `fe_ethernet_link_flap_detection`
* **New Resource:** `fe_ethernet_port_global`
* **New Resource:** `fe_autosense`
* **New Resource:** `fe_autosense_port`
* **New Data Source:** `fe_autosense`
* **New Data Source:** `fe_autosense_port`
* **New Data Source:** `fe_autosense_ports`
* **New Data Source:** `fe_autosense_port_states`
* **New Resource:** `fe_lag`
* **New Data Source:** `fe_lag`
* **New Data Source:** `fe_lags`
* **New Data Source:** `fe_lag_state`
* **New Data Source:** `fe_lag_states`
* **New Data Source:** `fe_openapi_state`
* **New Resource:** `fe_vlan`
* **New Data Source:** `fe_vlan`
* **New Data Source:** `fe_vlans`
* **New Data Source:** `fe_vlan_state`
* **New Data Source:** `fe_vlans_state`

NOTES:

Provider
* Settings `host`, `base_path`, `username`, `password`, `token`, `token_ttl`, `insecure`, `ca_cert`, `timeout`, `retries`, `max_concurrent_requests`, `debug` and `debug_lvl`, each also settable through the matching `FE_*` environment variable. The provider block is validated at plan time.
* Login is lazy, so `terraform validate` and plans that need no device data do not contact the switch. After an HTTP 401 the provider logs in again once.
* `ca_cert` trusts a device certificate signed by a private CA. `insecure = true` turns off certificate checks and shows a warning on every plan and apply.
* `max_concurrent_requests` (default 3) caps the API requests in flight to one device, whatever Terraform's `-parallelism`. Configuration changes are sent one at a time.
* `token_ttl` (60-86400 seconds) sets the lifetime of the token generated at login. When unset, the device default applies.
* `debug = true` asks the device to log debug details for every API request (`debug=true&debugLvl=<n>`), `debug_lvl` (1-2) sets the log verbosity.

Client
* Retries transient failures (HTTP 429/502/503/504, and network errors on reads), never a resource POST. Sends a `User-Agent`, honours proxy variables, requires TLS 1.2+, caps the response size.
* Errors show the device's error message. The password is sent only at login: if the device's answer to the login contains it, that answer is not shown, and a login that fails while reading the answer (a malformed header, a redirect loop) shows no details (only refused connections and TLS failures do; a timeout says so). A login is never redirected (that would send the password again), and once the device has the password, TLS certificate errors show no details. API paths and device messages are shown unchanged, even when part of them matches the password (they were masked before, which corrupted them and showed which characters the password holds).

Docs and release
* Every resource, data source and action has a description and an example; the provider page explains which sensitive data the state holds and how to protect it.

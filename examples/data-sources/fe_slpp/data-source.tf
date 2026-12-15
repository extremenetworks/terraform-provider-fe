data "fe_slpp" "this" {}

# VLANs that SLPP packets are sent into.
output "slpp_vlans" {
  value = [for vlan in data.fe_slpp.this.vlans : vlan.vlan_id if vlan.enabled]
}

# Ports protected by SLPP Guard.
output "slpp_guard_ports" {
  value = [for port in data.fe_slpp.this.ports : port.port_name if port.port_settings.enable_guard]
}

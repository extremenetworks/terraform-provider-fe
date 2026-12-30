data "fe_slpp_state" "this" {}

# Ports that SLPP Guard disabled.
output "slpp_blocked_ports" {
  value = [for port in data.fe_slpp_state.this.ports : port.port_name if port.safe_guard.status == "BLOCKING"]
}

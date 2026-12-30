resource "fe_vlan" "users" {
  id        = 10
  name      = "users"
  vlan_type = "PORT_MSTP_RSTP"
  stp_name  = "0"
}

# Send SLPP packets into the VLAN. The reference to fe_vlan makes sure this
# setting is removed before the VLAN is.
resource "fe_slpp_vlan" "users" {
  vlan_id = fe_vlan.users.id
  enabled = true
}

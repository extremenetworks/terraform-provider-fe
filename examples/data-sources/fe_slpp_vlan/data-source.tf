data "fe_slpp_vlan" "users" {
  vlan_id = 10
}

output "users_slpp_enabled" {
  value = data.fe_slpp_vlan.users.enabled
}

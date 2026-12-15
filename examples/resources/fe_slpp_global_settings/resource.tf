# Enable SLPP on the switch. Destroy disables it.
resource "fe_slpp_global_settings" "this" {
  enabled = true
}

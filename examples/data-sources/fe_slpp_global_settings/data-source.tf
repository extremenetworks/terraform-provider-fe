data "fe_slpp_global_settings" "this" {}

output "slpp_enabled" {
  value = data.fe_slpp_global_settings.this.enabled
}

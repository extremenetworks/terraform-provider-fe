data "fe_slpp_port" "access" {
  port = "1:5"
}

output "access_slpp_guard" {
  value = data.fe_slpp_port.access.enable_guard
}

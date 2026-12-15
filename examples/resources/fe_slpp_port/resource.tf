# Link to another switch: disable the port after 5 received SLPP packets.
resource "fe_slpp_port" "uplink" {
  port                = "1:1"
  enable_packet_rx    = true
  packet_rx_threshold = 5
}

# Access port: SLPP Guard disables the port for 2 minutes.
resource "fe_slpp_port" "access" {
  port          = "1:5"
  enable_guard  = true
  guard_timeout = 120
}

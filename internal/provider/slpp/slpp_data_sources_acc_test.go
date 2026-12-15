// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

func names(ports ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, len(ports))
	for index, port := range ports {
		checks[index] = knownvalue.StringExact(port)
	}
	return knownvalue.TupleExact(checks)
}

func TestAccSlppDataSources(t *testing.T) {
	device := fakedevice.New(t)
	for _, id := range []int{4051, 20, 10, 100, 1} {
		device.SetVLAN(fmt.Sprint(id), map[string]any{"id": id, "name": fmt.Sprintf("vlan%d", id), "vlanType": "PORT_MSTP_RSTP"})
	}
	device.SetSlppEnabled(true)
	device.SetSlppVLAN("10", true)
	device.PatchSlppPort("1:5", map[string]any{"enableGuard": true, "guardTimeout": int64(120)})
	device.PatchSlppPort("1:6", map[string]any{"enableGuard": true})
	device.PatchSlppPort("1:7", map[string]any{"enableGuard": true}) // stays without link
	device.SetSlppGuardState("1:5", "BLOCKING", 9)
	device.SetSlppGuardState("1:6", "MONITORING", 0)
	config := acctest.ProviderConfig(device)
	for _, name := range []string{"slpp", "slpp_global_settings", "slpp_port", "slpp_state", "slpp_vlan"} {
		config += acctest.Example(t, "data-sources/fe_"+name+"/data-source.tf")
	}
	checks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr("data.fe_slpp_global_settings.this", "enabled", "true"),
		resource.TestCheckResourceAttr("data.fe_slpp_vlan.users", "vlan_id", "10"),
		resource.TestCheckResourceAttr("data.fe_slpp_vlan.users", "enabled", "true"),
		resource.TestCheckResourceAttr("data.fe_slpp_port.access", "port", "1:5"),
		resource.TestCheckResourceAttr("data.fe_slpp_port.access", "enable_guard", "true"),
		resource.TestCheckResourceAttr("data.fe_slpp_port.access", "enable_packet_rx", "false"),
		resource.TestCheckResourceAttr("data.fe_slpp_port.access", "guard_timeout", "120"),
		resource.TestCheckResourceAttr("data.fe_slpp_port.access", "packet_rx_threshold", "1"),
		resource.TestCheckResourceAttr("data.fe_slpp.this", "enabled", "true"),
		resource.TestCheckResourceAttr("data.fe_slpp.this", "ports.#", "48"),
		resource.TestCheckResourceAttr("data.fe_slpp.this", "ports.4.port_name", "1:5"),
		resource.TestCheckResourceAttr("data.fe_slpp.this", "ports.4.port_settings.guard_timeout", "120"),
		resource.TestCheckResourceAttr("data.fe_slpp.this", "vlans.#", "5"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.#", "48"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.4.port_name", "1:5"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.4.safe_guard.status", "BLOCKING"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.4.safe_guard.timer_count", "9"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.4.safe_guard.origin", "CONFIG"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.5.safe_guard.status", "MONITORING"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.5.safe_guard.timer_count", "0"),
		resource.TestCheckResourceAttr("data.fe_slpp_state.this", "ports.6.safe_guard.status", "NONE"),
		resource.TestCheckOutput("slpp_enabled", "true"),
	}
	for index, id := range []string{"1", "10", "20", "100", "4051"} { // sorted
		checks = append(checks, resource.TestCheckResourceAttr("data.fe_slpp.this", fmt.Sprintf("vlans.%d.vlan_id", index), id))
	}
	testCase(t, func() error { return nil },
		resource.TestStep{
			Config: config,
			Check:  resource.ComposeAggregateTestCheckFunc(checks...),
			ConfigStateChecks: []statecheck.StateCheck{ // the outputs of the documented examples
				statecheck.ExpectKnownOutputValue("slpp_blocked_ports", names("1:5")),
				statecheck.ExpectKnownOutputValue("slpp_guard_ports", names("1:5", "1:6", "1:7")),
			},
		},
		resource.TestStep{
			Config:      acctest.ProviderConfig(device) + "data \"fe_slpp_vlan\" \"missing\" {\n  vlan_id = 999\n}\n",
			ExpectError: regexp.MustCompile(`VLAN with ID 999\s+does\s+not\s+exist`),
		},
	)
}

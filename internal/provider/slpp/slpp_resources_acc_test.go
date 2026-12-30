// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp_test

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	acctest "terraform-provider-fe/internal/acceptance_tests"
	fakedevice "terraform-provider-fe/internal/acceptance_tests/fake_device"
)

func testCase(t *testing.T, destroyed func() error, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return destroyed() },
		Steps:                    steps,
	})
}

func want[T any](what string, got func() T, expected T) func() error {
	return func() error {
		if value := got(); !reflect.DeepEqual(value, expected) {
			return fmt.Errorf("%s is %v on the device, want %v", what, value, expected)
		}
		return nil
	}
}

func expectAction(address string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, action)}}
}

func TestAccSlppGlobalSettingsLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_slpp_global_settings.this"
	enabled := func(value bool) func() error { return want("SLPP", device.SlppEnabled, value) }
	config := func(value bool) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_slpp_global_settings\" \"this\" {\n  enabled = %t\n}\n", value)
	}
	testCase(t, enabled(false),
		resource.TestStep{
			Config: acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_slpp_global_settings/resource.tf"),
			Check:  acctest.CheckDevice(enabled(true)),
		},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "global", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "enabled"},
		resource.TestStep{
			PreConfig:        func() { device.SetSlppEnabled(false) }, // drift
			Config:           config(true),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(enabled(true)),
		},
		resource.TestStep{Config: config(false), Check: acctest.CheckDevice(enabled(false))},
		resource.TestStep{Config: config(true), Check: acctest.CheckDevice(enabled(true))},
	)
}

func TestAccSlppVlanLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const address = "fe_slpp_vlan.users"
	enabled := func(value bool) func() error {
		return want("SLPP of VLAN 10", func() bool { return device.SlppVLAN("10") }, value)
	}
	config := acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_slpp_vlan/resource.tf")
	// The device keeps the setting of a deleted VLAN: destroy must have
	// reset it before the VLAN was deleted.
	testCase(t, enabled(false),
		resource.TestStep{Config: config, Check: acctest.CheckDevice(enabled(true))},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "10", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "vlan_id"},
		resource.TestStep{
			PreConfig:        func() { device.SetSlppVLAN("10", false) }, // drift
			Config:           config,
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(enabled(true)),
		},
		resource.TestStep{
			PreConfig:        func() { device.DeleteVLAN("10") },
			Config:           config,
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionCreate),
			Check:            acctest.CheckDevice(enabled(true)),
		},
	)
}

func TestAccSlppVlanErrors(t *testing.T) {
	device := fakedevice.New(t)
	device.SetVLAN("4051", map[string]any{"id": 4051, "name": "bvlan", "vlanType": "SPBM_BVLAN"})
	config := func(id int) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_slpp_vlan\" \"this\" {\n  vlan_id = %d\n  enabled = true\n}\n", id)
	}
	testCase(t, func() error { return nil },
		resource.TestStep{Config: config(999), ExpectError: regexp.MustCompile(`VLAN with ID 999\s+does\s+not\s+exist`)},
		resource.TestStep{Config: config(4051), ExpectError: regexp.MustCompile(`SPBM\s+Bvlan\s+should\s+not\s+be`)},
		resource.TestStep{Config: config(4095), ExpectError: regexp.MustCompile(`between 1 and 4094`)},
	)
}

func TestAccSlppPortLifecycle(t *testing.T) {
	device := fakedevice.New(t)
	const (
		address  = "fe_slpp_port.uplink"
		endpoint = "/v0/configuration/slpp/ports/1:1"
	)
	port := func(name string, guard, packetRx bool, timeout, threshold int64) func() error {
		return want("SLPP of port "+name, func() map[string]any { return device.SlppPort(name) },
			map[string]any{"enableGuard": guard, "enablePacketRx": packetRx, "guardTimeout": timeout, "packetRxThreshold": threshold})
	}
	config := func(settings string) string {
		return acctest.ProviderConfig(device) + "resource \"fe_slpp_port\" \"uplink\" {\n  port = \"1:1\"\n" + settings + "\n}\n"
	}
	testCase(t, func() error {
		for _, name := range []string{"1:1", "1:2", "1:5"} {
			if err := port(name, false, false, 60, 1)(); err != nil {
				return err
			}
		}
		return nil
	},
		resource.TestStep{
			Config: acctest.ProviderConfig(device) + acctest.Example(t, "resources/fe_slpp_port/resource.tf"),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(port("1:1", false, true, 60, 5)),
				acctest.CheckDevice(port("1:5", true, false, 120, 1)),
				resource.TestCheckResourceAttr(address, "guard_timeout", "60"),
			),
		},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateId: "1:1", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "port"},
		// Changing the mode takes two requests; left out settings are kept.
		resource.TestStep{
			PreConfig: device.ResetRequests,
			Config:    config("  enable_guard = true\n  enable_packet_rx = false"),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(port("1:1", true, false, 60, 5)),
				acctest.CheckRequestCount(device, http.MethodPatch, endpoint, 2),
			),
		},
		resource.TestStep{
			PreConfig:        func() { device.PatchSlppPort("1:1", map[string]any{"enableGuard": false}) }, // drift
			Config:           config("  enable_guard = true\n  enable_packet_rx = false"),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(port("1:1", true, false, 60, 5)),
		},
		// Turning one mode on turns the other one off when it is left out.
		resource.TestStep{
			Config: config("  enable_packet_rx = true"),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectKnownValue(address, tfjsonpath.New("enable_guard"), knownvalue.Bool(false)),
			}},
			Check: acctest.CheckDevice(port("1:1", false, true, 60, 5)),
		},
		resource.TestStep{
			PreConfig: func() { // drift to the other mode
				device.PatchSlppPort("1:1", map[string]any{"enableGuard": true, "enablePacketRx": false})
			},
			Config:           config("  enable_packet_rx = true"),
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionUpdate),
			Check:            acctest.CheckDevice(port("1:1", false, true, 60, 5)),
		},
		// The mode comes from another resource and is unknown at plan time.
		resource.TestStep{
			Config: "resource \"terraform_data\" \"guard\" {\n  input = true\n}\n" + config("  enable_guard = terraform_data.guard.output"),
			Check:  acctest.CheckDevice(port("1:1", true, false, 60, 5)),
		},
		resource.TestStep{
			Config:           acctest.ProviderConfig(device) + "resource \"fe_slpp_port\" \"uplink\" {\n  port = \"1:2\"\n  enable_guard = true\n}\n",
			ConfigPlanChecks: expectAction(address, plancheck.ResourceActionReplace),
			Check: resource.ComposeAggregateTestCheckFunc(
				acctest.CheckDevice(port("1:1", false, false, 60, 1)),
				acctest.CheckDevice(port("1:2", true, false, 60, 1)),
			),
		},
	)
}

func TestAccSlppPortErrors(t *testing.T) {
	device := fakedevice.New(t)
	config := func(port, settings string) string {
		return acctest.ProviderConfig(device) + fmt.Sprintf("resource \"fe_slpp_port\" \"this\" {\n  port = %q\n  %s\n}\n", port, settings)
	}
	testCase(t, func() error { return nil },
		resource.TestStep{PlanOnly: true, Config: config("1:1", "enable_guard = true\n  enable_packet_rx = true"), ExpectError: regexp.MustCompile(`Conflicting SLPP settings`)},
		resource.TestStep{PlanOnly: true, Config: config("1:1", "guard_timeout = 5"), ExpectError: regexp.MustCompile(`guard_timeout`)},
		resource.TestStep{PlanOnly: true, Config: config("1:1", "packet_rx_threshold = 501"), ExpectError: regexp.MustCompile(`between 1 and 500`)},
		resource.TestStep{Config: config("1:99", "enable_guard = true"), ExpectError: regexp.MustCompile(`1:99\s+does\s+not\s+exist`)},
	)
}

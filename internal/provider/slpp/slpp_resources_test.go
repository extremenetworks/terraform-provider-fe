// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func schemaOf(t *testing.T, r resource.Resource) resourceschema.Schema {
	t.Helper()
	var response resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &response)
	if diagnostics := response.Schema.ValidateImplementation(context.Background()); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return response.Schema
}

func TestSlppVlanResourceSchema(t *testing.T) {
	id, ok := schemaOf(t, NewSlppVlanResource()).Attributes["vlan_id"].(resourceschema.Int64Attribute)
	if !ok || !id.Required || len(id.PlanModifiers) != 1 || len(id.Validators) != 1 {
		t.Fatalf("vlan_id must be a required, validated integer that forces a replacement: %+v", id)
	}
}

func TestSlppPortResourceSchema(t *testing.T) {
	ctx := context.Background()
	attributes := schemaOf(t, NewSlppPortResource()).Attributes
	port, ok := attributes["port"].(resourceschema.StringAttribute)
	if !ok || !port.Required || len(port.PlanModifiers) != 1 || len(port.Validators) != 1 {
		t.Fatalf("port must be a required, validated string that forces a replacement: %+v", port)
	}
	for _, name := range []string{"enable_guard", "enable_packet_rx", "guard_timeout", "packet_rx_threshold"} {
		if attribute := attributes[name]; !attribute.IsOptional() || !attribute.IsComputed() || attribute.GetMarkdownDescription() == "" {
			t.Errorf("%s must be optional, computed and described", name)
		}
	}
	timeout, ok := attributes["guard_timeout"].(resourceschema.Int64Attribute)
	if !ok || len(timeout.Validators) != 1 {
		t.Fatal("guard_timeout needs exactly one validator")
	}
	for value, valid := range map[int64]bool{-1: false, 0: true, 1: false, 9: false, 10: true, 65535: true, 65536: false} {
		var response validator.Int64Response
		timeout.Validators[0].ValidateInt64(ctx, validator.Int64Request{Path: path.Root("guard_timeout"), ConfigValue: types.Int64Value(value)}, &response)
		if response.Diagnostics.HasError() == valid {
			t.Errorf("guard_timeout %d: valid = %t, want %t", value, !valid, valid)
		}
	}
}

func TestSlppPortUpdates(t *testing.T) {
	settings := func(body string) (result portSettings) {
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const (
		idle  = `{"enableGuard":false,"enablePacketRx":false,"guardTimeout":60,"packetRxThreshold":1}`
		guard = `{"enableGuard":true,"enablePacketRx":false,"guardTimeout":60,"packetRxThreshold":1}`
		rx    = `{"enableGuard":false,"enablePacketRx":true,"guardTimeout":60,"packetRxThreshold":1}`
	)
	for name, test := range map[string]struct {
		current, want string
		updates       string
		err           error
	}{
		"nothing configured":     {current: guard, want: `{}`, updates: `null`},
		"no change":              {current: guard, want: guard, updates: `null`},
		"only changed settings":  {current: idle, want: `{"enableGuard":true,"guardTimeout":60}`, updates: `[{"enableGuard":true}]`},
		"explicit zero":          {current: idle, want: `{"guardTimeout":0}`, updates: `[{"guardTimeout":0}]`},
		"turn off":               {current: guard, want: idle, updates: `[{"enableGuard":false}]`},
		"guard to packet rx":     {current: guard, want: `{"enableGuard":false,"enablePacketRx":true,"packetRxThreshold":5}`, updates: `[{"enableGuard":false},{"enablePacketRx":true,"packetRxThreshold":5}]`},
		"packet rx to guard":     {current: rx, want: `{"enableGuard":true,"enablePacketRx":false}`, updates: `[{"enablePacketRx":false},{"enableGuard":true}]`},
		"both configured":        {current: idle, want: `{"enableGuard":true,"enablePacketRx":true}`, err: errExclusive},
		"other mode not managed": {current: rx, want: `{"enableGuard":true}`, err: errExclusive},
	} {
		t.Run(name, func(t *testing.T) {
			updates, err := portUpdates(settings(test.current), settings(test.want))
			if !errors.Is(err, test.err) {
				t.Fatalf("error = %v, want %v", err, test.err)
			}
			if err != nil {
				return
			}
			if got, _ := json.Marshal(updates); string(got) != test.updates {
				t.Fatalf("updates = %s, want %s", got, test.updates)
			}
		})
	}
}

func TestSlppImportIDs(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name     string
		resource resource.ResourceWithImportState
		valid    []string
		invalid  []string
	}{
		{"global", &slppGlobalSettingsResource{}, []string{"global"}, []string{"", "Global", "1"}},
		{"vlan", &slppVlanResource{}, []string{"1", "4094"}, []string{"", "0", "4095", "-1", "ten", "10 "}},
		{"port", &slppPortResource{}, []string{"1:5", "1:5:2"}, []string{"", "1/5", "mgmt", "1:5 ", "1:5\n"}},
	} {
		schema := schemaOf(t, test.resource)
		check := func(id string, valid bool) {
			response := resource.ImportStateResponse{State: tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}}
			test.resource.ImportState(ctx, resource.ImportStateRequest{ID: id}, &response)
			if response.Diagnostics.HasError() == valid {
				t.Errorf("%s: import ID %q: valid = %t, want %t", test.name, id, !valid, valid)
			}
		}
		for _, id := range test.valid {
			check(id, true)
		}
		for _, id := range test.invalid {
			check(id, false)
		}
	}
}

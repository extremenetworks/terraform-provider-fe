// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSlppPortModes pins the rules for the two SLPP modes of a port to the
// answers of Fabric Engine 9.4.0.0 to the same requests.
func TestSlppPortModes(t *testing.T) {
	const (
		idle     = "idle"
		guard    = "guard"
		packetRx = "packet rx"
	)
	modes := map[string]map[string]any{
		idle:     {"enableGuard": false, "enablePacketRx": false},
		guard:    {"enableGuard": true, "enablePacketRx": false},
		packetRx: {"enableGuard": false, "enablePacketRx": true},
	}
	for _, test := range []struct {
		from, body string
		status     int
		to         string
	}{
		{idle, `{"enableGuard":true}`, http.StatusNoContent, guard},
		{idle, `{"enablePacketRx":true}`, http.StatusNoContent, packetRx},
		{idle, `{"enableGuard":true,"enablePacketRx":false}`, http.StatusNoContent, guard},
		{idle, `{"enableGuard":true,"enablePacketRx":true}`, http.StatusNotFound, idle},
		{guard, `{}`, http.StatusNoContent, guard},
		{guard, `{"enableGuard":true}`, http.StatusNoContent, guard},
		{guard, `{"enableGuard":false}`, http.StatusNoContent, idle},
		{guard, `{"enablePacketRx":true}`, http.StatusUnprocessableEntity, guard},
		{guard, `{"enableGuard":false,"enablePacketRx":true}`, http.StatusUnprocessableEntity, guard},
		{guard, `{"enableGuard":true,"enablePacketRx":true}`, http.StatusNotFound, guard},
		{packetRx, `{"enablePacketRx":false}`, http.StatusNoContent, idle},
		{packetRx, `{"enableGuard":true}`, http.StatusUnprocessableEntity, packetRx},
		{packetRx, `{"enableGuard":true,"enablePacketRx":false}`, http.StatusUnprocessableEntity, packetRx},
		{packetRx, `{"enableGuard":true,"enablePacketRx":true}`, http.StatusNotFound, packetRx},
	} {
		t.Run(test.from+" "+test.body, func(t *testing.T) {
			device := New(t)
			device.PatchSlppPort("1:1", modes[test.from])
			response := httptest.NewRecorder()
			device.routeSlpp(response, http.MethodPatch, slppPath+"/ports/1:1", []byte(test.body))
			if response.Code != test.status {
				t.Errorf("status = %d, want %d", response.Code, test.status)
			}
			got := device.SlppPort("1:1")
			for name, value := range modes[test.to] {
				if got[name] != value {
					t.Errorf("%s = %v, want %v", name, got[name], value)
				}
			}
		})
	}
}

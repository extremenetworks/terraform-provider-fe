// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"maps"
	"net/http"
	"slices"
	"strings"
)

// The SLPP behaviour was measured on Fabric Engine 9.4.0.0 (GNS3 image, OpenAPI
// 0.1.13.12), where it goes beyond the OpenAPI specification.

const slppPath = "/v0/configuration/slpp"

// SlppPortDefaults returns the factory SLPP settings of a port.
func SlppPortDefaults() map[string]any {
	return map[string]any{"enableGuard": false, "enablePacketRx": false, "guardTimeout": int64(60), "packetRxThreshold": int64(1)}
}

// SlppEnabled reports the global SLPP setting.
func (d *Device) SlppEnabled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.slppEnabled
}

// SetSlppEnabled changes the global SLPP setting.
func (d *Device) SetSlppEnabled(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.slppEnabled = enabled
}

// SlppVLAN reports the SLPP setting stored for a VLAN ID, also when the VLAN
// does not exist.
func (d *Device) SlppVLAN(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.slppVLANs[id]
}

// SetSlppVLAN changes the SLPP setting of a VLAN ID.
func (d *Device) SetSlppVLAN(id string, enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.slppVLANs[id] = enabled
}

// SlppPort returns the SLPP settings of a port.
func (d *Device) SlppPort(port string) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deepCopy(d.slppPorts[port])
}

// PatchSlppPort changes SLPP settings of a port without the device's checks.
func (d *Device) PatchSlppPort(port string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	merge(d.slppPorts[port], settings)
}

type slppGuardState struct {
	status     string
	timerCount int64
}

// SetSlppGuardState sets the SLPP Guard state a port reports: MONITORING on a
// guarded port with link, or BLOCKING with the seconds since it was disabled.
func (d *Device) SetSlppGuardState(port, status string, timerCount int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.slppGuard[port] = slppGuardState{status: status, timerCount: timerCount}
}

// routeSlpp serves the SLPP endpoints and reports whether path is one.
func (d *Device) routeSlpp(w http.ResponseWriter, method, path string, body []byte) bool {
	if path == "/v0/state/slpp" && method == http.MethodGet {
		ports := []any{}
		for _, port := range slices.SortedFunc(maps.Keys(d.slppPorts), comparePortNumbers) {
			// Every simulated port is down, and the device reports NONE for a
			// port without link, with SLPP Guard enabled or not.
			state, ok := d.slppGuard[port]
			if !ok {
				state = slppGuardState{status: "NONE"}
			}
			ports = append(ports, map[string]any{"portName": port, "safeGuard": map[string]any{"origin": "CONFIG", "status": state.status, "timerCount": state.timerCount}})
		}
		writeJSON(w, map[string]any{"ports": ports})
		return true
	}
	if path != slppPath && !strings.HasPrefix(path, slppPath+"/") {
		return false
	}
	if method != http.MethodGet && method != http.MethodPatch {
		writeError(w, http.StatusMethodNotAllowed, path, "method not allowed")
		return true
	}
	kind, id, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(path, slppPath), "/"), "/")
	switch kind {
	case "":
		d.slppGlobal(w, method, path, body)
	case "vlan":
		d.slppVLAN(w, method, path, id, body)
	case "ports":
		d.slppPort(w, method, path, id, body)
	default:
		writeError(w, http.StatusNotFound, path, "no such endpoint")
	}
	return true
}

func (d *Device) slppGlobal(w http.ResponseWriter, method, path string, body []byte) {
	if method == http.MethodGet {
		ports, vlans := []any{}, []any{}
		for _, port := range slices.SortedFunc(maps.Keys(d.slppPorts), comparePortNumbers) {
			ports = append(ports, map[string]any{"portName": port, "portSettings": d.slppPorts[port]})
		}
		for id, settings := range d.vlans { // in no particular order, as on the device
			vlans = append(vlans, map[string]any{"vlanId": settings["id"], "enabled": d.slppVLANs[id]})
		}
		writeJSON(w, map[string]any{"enabled": d.slppEnabled, "ports": ports, "vlans": vlans})
		return
	}
	patch, err := decodeSettings(body, map[string]any{"enabled": "bool"})
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if enabled, ok := patch["enabled"].(bool); ok {
		d.slppEnabled = enabled
	}
	w.WriteHeader(http.StatusNoContent)
}

// slppVLAN keeps the setting by VLAN ID: the device still has it after the
// VLAN was deleted through the API and created again (until a reboot).
func (d *Device) slppVLAN(w http.ResponseWriter, method, path, id string, body []byte) {
	vlan, exists := d.vlans[id]
	if !exists {
		writeError(w, http.StatusNotFound, path, "VLAN with ID "+id+" does not exist")
		return
	}
	if method == http.MethodGet {
		writeJSON(w, map[string]any{"enabled": d.slppVLANs[id]})
		return
	}
	patch, err := decodeSettings(body, map[string]any{"enabled": "bool"})
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	enabled, ok := patch["enabled"].(bool)
	if enabled && vlan["vlanType"] == "SPBM_BVLAN" {
		writeError(w, http.StatusUnprocessableEntity, path, "SPBM Bvlan should not be allowed to run SLPP on it")
		return
	}
	if ok {
		d.slppVLANs[id] = enabled
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) slppPort(w http.ResponseWriter, method, path, port string, body []byte) {
	settings, exists := d.slppPorts[port]
	if !exists {
		writeError(w, http.StatusNotFound, path, "Port with name "+port+" does not exist")
		return
	}
	if method == http.MethodGet {
		writeJSON(w, settings)
		return
	}
	patch, err := decodeSettings(body, map[string]any{
		"enableGuard": "bool", "enablePacketRx": "bool", "guardTimeout": "int", "packetRxThreshold": "int",
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if timeout, ok := patch["guardTimeout"].(int64); ok && timeout != 0 && (timeout < 10 || timeout > 65535) {
		writeError(w, http.StatusBadRequest, path, "not valid under any of the given schemas - 'guardTimeout'")
		return
	}
	if threshold, ok := patch["packetRxThreshold"].(int64); ok && (threshold < 1 || threshold > 500) {
		writeError(w, http.StatusBadRequest, path, "out of range - 'packetRxThreshold'")
		return
	}
	if patch["enableGuard"] == true && patch["enablePacketRx"] == true {
		writeError(w, http.StatusNotFound, path, "Cannot enable slpp and slpp-guard at the same time.") // 404, as on the device
		return
	}
	// One mode cannot be turned on while the other one is on, not even in
	// the request that turns the other one off.
	if (patch["enableGuard"] == true && settings["enablePacketRx"] == true) ||
		(patch["enablePacketRx"] == true && settings["enableGuard"] == true) {
		writeError(w, http.StatusUnprocessableEntity, path, "Operation not allowed")
		return
	}
	merge(settings, patch)
	w.WriteHeader(http.StatusNoContent)
}

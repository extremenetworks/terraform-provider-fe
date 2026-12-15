// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package fakedevice is an in-memory Fabric Engine (VOSS) OpenAPI used by the
// acceptance tests. It keeps device state between requests, so a sequence of
// terraform commands sees one consistent device.
//
// The modelled behaviour comes from the OpenAPI 9.4.1 specification, the
// Ansible collection (extreme_fe_lag), device behaviour the provider code
// already documents, and checks on a real switch recorded in
// Implementation/Device_check_results.md ("device check" below: VOSS 9.4.2,
// 7520-48XT-6C); each rule names its source. Behaviour none of them documents
// is left out rather than guessed. The fake is deliberately stricter than the
// specification in one way: request fields it does not know are rejected with
// HTTP 400, so a wrong field name in the provider fails a test.
package fakedevice

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// BasePath is the OpenAPI base path, the provider's default base_path.
	BasePath = "/rest/openapi"

	// Username and Password are the credentials the device accepts.
	Username = "acc-user"
	Password = "acc-password"

	tokenPath = "/v0/operation/auth-token/:generate"

	// ApplicationVersion and SchemaVersion are what GET /v0/state/openapi
	// reports: the values of the VOSS 9.4.2 switch in the device check (run 2).
	// The provider compares the application version to enable attributes.
	ApplicationVersion = "0.1.15.9"
	SchemaVersion      = "0.2.0"
)

// Request is one request the device received, recorded for test assertions.
type Request struct {
	Method string
	Path   string // without BasePath and query
	Body   []byte
}

// LAG is the configuration of one LAG (MLT).
type LAG struct {
	ID              string
	Name            string
	MemberPorts     []string
	LACPKey         string
	LoadBalanceAlgo string
	Mode            string
	FlexUni         bool
}

// Device is a running fake device. Create it with New.
type Device struct {
	server *httptest.Server

	mu        sync.Mutex
	tokens    map[string]bool
	nextToken int
	lags      map[string]*LAG
	vlans     map[string]map[string]any
	autosense map[string]any
	isids     map[int64]bool // the I-SIDs that exist on the device
	ports     map[string]map[string]any
	requests  []Request

	ethernetPorts map[string]map[string]any
	portVLANs     map[string][]int64
	portGlobal    map[string]any
	linkFlap      map[string]any
	slppEnabled   bool
	slppVLANs     map[string]bool
	slppPorts     map[string]map[string]any
	slppGuard     map[string]slppGuardState
	faults        []fault
	version       string
}

type fault struct {
	method, path string
	status       int
	remaining    int
}

// New starts a device on a local HTTPS listener with a self-signed
// certificate (trust it with the provider's ca_cert = CACertPEM()). It has ports
// 1:1 to 1:48, no LAGs, and auto-sense, port and link-flap detection settings
// at their documented defaults.
// The server stops when the test ends.
func New(t testing.TB) *Device {
	t.Helper()
	d := &Device{
		tokens:    map[string]bool{},
		lags:      map[string]*LAG{},
		vlans:     map[string]map[string]any{},
		autosense: AutosenseDefaults(),
		isids:     map[int64]bool{autosenseDefaultOnboardingISID: true},
		ports:     map[string]map[string]any{},
		version:   ApplicationVersion,

		ethernetPorts: map[string]map[string]any{},
		portVLANs:     map[string][]int64{},
		portGlobal:    PortGlobalDefaults(),
		linkFlap:      LinkFlapDefaults(),
		slppVLANs:     map[string]bool{},
		slppPorts:     map[string]map[string]any{},
		slppGuard:     map[string]slppGuardState{},
	}
	for port := 1; port <= 48; port++ {
		d.ports["1:"+strconv.Itoa(port)] = AutosensePortDefaults()
		d.ethernetPorts["1:"+strconv.Itoa(port)] = EthernetPortDefaults()
		d.slppPorts["1:"+strconv.Itoa(port)] = SlppPortDefaults()
	}
	// httptest's default certificate is shared by every test server, so each
	// device gets its own: a CA trusted for one device must not fit another.
	d.server = httptest.NewUnstartedServer(d)
	d.server.TLS = &tls.Config{Certificates: []tls.Certificate{selfSignedCert(t)}, MinVersion: tls.VersionTLS12}
	d.server.StartTLS()
	t.Cleanup(d.server.Close)
	return d
}

// selfSignedCert returns a new certificate for 127.0.0.1, ::1 and localhost
// that is its own CA.
func selfSignedCert(t testing.TB) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "fakedevice"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// URL is the device address for the provider host setting.
func (d *Device) URL() string {
	return d.server.URL
}

// CACertPEM returns the device's self-signed certificate in PEM form, for the
// provider's ca_cert setting.
func (d *Device) CACertPEM() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d.server.Certificate().Raw}))
}

// AutosenseDefaults returns the global auto-sense settings of a switch with a
// clean configuration, as the device check read them on VOSS 9.4.2
// (7520-48XT-6C; Implementation/Device_check_results.md, run 2 attempt 3). The
// device returns every field. autoMltEnabled is true there, although the
// OpenAPI default is false. The IS-IS hello key is returned even when none is
// set, as an empty key with type NONE (9.3.2 F-15; 9.4.2 F-11). The Fabric
// Attach key is left out: no device check has read it with no key set.
func AutosenseDefaults() map[string]any {
	return map[string]any{
		"accessDiffservEnabled": true,
		"autoMltEnabled":        true,
		"dataIsid":              int64(0),
		"dhcpDetectionEnabled":  true,
		"dot1pOverrideEnabled":  true,
		"dot1xMultihost":        map[string]any{"eapMacMax": int64(4), "macMax": int64(4), "nonEapMacMax": int64(4)},
		"fabricAttach": map[string]any{
			"camera":         map[string]any{"dot1xStatus": "AUTO", "isid": int64(0)},
			"msgAuthEnabled": true,
			"ovs":            map[string]any{"status": "AUTO", "isid": int64(0)},
			"proxy": map[string]any{
				"authForceEnabled": false,
				"mgmtCvid":         int64(0),
				"mgmtIsid":         int64(0),
				"noAuthIsid":       int64(0),
				"ringMgmtCvid":     int64(0),
				"ringMgmtIsid":     int64(0),
			},
			"wapType1": map[string]any{"status": "AUTO", "isid": int64(0)},
		},
		"isis": map[string]any{
			"helloAuth":           map[string]any{"key": map[string]any{"isEncrypted": false, "value": ""}, "keyId": int64(0), "type": "NONE"},
			"l1Metric":            int64(10),
			"l1MetricAutoEnabled": true,
		},
		"onboardingIsid": int64(autosenseDefaultOnboardingISID),
		"voice":          map[string]any{"cvid": int64(0), "dot1xLldpAuthEnabled": false, "isid": int64(0)},
		"waitInterval":   int64(35),
	}
}

// AutosensePortDefaults returns the per-port settings of an unconfigured port:
// the OpenAPI defaults, and nsi 0 ("The value is set to 0 when no I-SID is
// configured").
func AutosensePortDefaults() map[string]any {
	return map[string]any{"enable": true, "nsi": int64(0), "waitInterval": int64(35)}
}

// Requests returns the requests received since the last ResetRequests.
func (d *Device) Requests() []Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.requests)
}

// CountRequests returns how many recorded requests match method and path.
func (d *Device) CountRequests(method, path string) int {
	count := 0
	for _, request := range d.Requests() {
		if request.Method == method && request.Path == path {
			count++
		}
	}
	return count
}

// ResetRequests clears the request log.
func (d *Device) ResetRequests() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = nil
}

// FailNext makes the next times requests matching method and path fail with
// status before they reach the device logic.
func (d *Device) FailNext(method, path string, status, times int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.faults = append(d.faults, fault{method: method, path: path, status: status, remaining: times})
}

// LAG returns a copy of one LAG, as an out-of-band reader would see it.
func (d *Device) LAG(id string) (LAG, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	lag, ok := d.lags[id]
	if !ok {
		return LAG{}, false
	}
	result := *lag
	result.MemberPorts = slices.Clone(lag.MemberPorts)
	return result, true
}

// SetLAG creates or replaces a LAG out of band, for example to simulate drift
// or an object that exists before Terraform manages it. Empty fields get the
// device defaults.
func (d *Device) SetLAG(lag LAG) {
	d.mu.Lock()
	defer d.mu.Unlock()
	lag.MemberPorts = slices.Clone(lag.MemberPorts)
	applyLAGDefaults(&lag)
	d.lags[lag.ID] = &lag
}

// DeleteLAG removes a LAG out of band.
func (d *Device) DeleteLAG(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.lags, id)
}

// Autosense returns a copy of the global auto-sense settings.
func (d *Device) Autosense() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deepCopy(d.autosense)
}

// PatchAutosense changes global auto-sense settings out of band.
func (d *Device) PatchAutosense(settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	merge(d.autosense, deepCopy(settings))
}

// AutosensePort returns a copy of one port's auto-sense settings.
func (d *Device) AutosensePort(port string) (map[string]any, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	settings, ok := d.ports[port]
	return deepCopy(settings), ok
}

// SetApplicationVersion changes the OpenAPI application version the device
// reports, e.g. "0.1.11.10" for Fabric Engine 9.3.1. The
// provider reads it once, so set it before the first apply.
func (d *Device) SetApplicationVersion(version string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.version = version
}

// PatchAutosensePort changes one port's auto-sense settings out of band.
func (d *Device) PatchAutosensePort(port string, settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, ok := d.ports[port]; ok {
		merge(existing, deepCopy(settings))
	}
}

// ServeHTTP records the request, applies injected faults and authentication,
// and dispatches to the endpoint. The device handles one request at a time.
func (d *Device) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, r.URL.Path, "cannot read request body")
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, BasePath)
	if !ok {
		writeError(w, http.StatusNotFound, r.URL.Path, "not found")
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, Request{Method: r.Method, Path: path, Body: body})

	if status := d.takeFault(r.Method, path); status != 0 {
		writeError(w, status, path, "injected failure")
		return
	}
	if r.Method == http.MethodPost && path == tokenPath {
		d.login(w, body)
		return
	}
	if !d.authorized(r) {
		writeError(w, http.StatusUnauthorized, path, "authentication required")
		return
	}
	if d.routeVLAN(w, r, path, body) {
		return
	}
	d.route(w, r.Method, path, body)
}

func (d *Device) takeFault(method, path string) int {
	for i := range d.faults {
		f := &d.faults[i]
		if f.remaining > 0 && f.method == method && f.path == path {
			f.remaining--
			return f.status
		}
	}
	return 0
}

// login implements the token exchange: {"username", "password", "ttl"} in,
// {"token", "ttl"} out (OpenAPI auth-token/:generate). ttl is optional; the
// device default is not known here, so a login without one gets no ttl back.
func (d *Device) login(w http.ResponseWriter, body []byte) {
	var request struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TTL      *int64 `json:"ttl"`
	}
	if err := decodeStrict(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, tokenPath, err.Error())
		return
	}
	// The OpenAPI range, enforced by the device's request validation with an
	// RFC 7807 answer (Device_check_results.md run 3, F-14, FE 9.3.2).
	if request.TTL != nil && (*request.TTL < 60 || *request.TTL > 86400) {
		limit := "less than the minimum of 60"
		if *request.TTL > 86400 {
			limit = "greater than the maximum of 86400"
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"detail": fmt.Sprintf("%d is %s - 'ttl'", *request.TTL, limit),
			"status": http.StatusBadRequest, "title": "Bad Request", "type": "about:blank",
		})
		return
	}
	if request.Username != Username || request.Password != Password {
		writeError(w, http.StatusUnauthorized, tokenPath, "invalid credentials")
		return
	}
	d.nextToken++
	token := fmt.Sprintf("fake-token-%d", d.nextToken)
	d.tokens[token] = true
	response := map[string]any{"token": token}
	if request.TTL != nil {
		response["ttl"] = *request.TTL
	}
	writeJSON(w, response)
}

// authorized accepts the token as the x-auth-token cookie (OpenAPI security
// scheme) or the X-Auth-Token header.
func (d *Device) authorized(r *http.Request) bool {
	if d.tokens[r.Header.Get("X-Auth-Token")] {
		return true
	}
	cookie, err := r.Cookie("x-auth-token")
	return err == nil && d.tokens[cookie.Value]
}

func (d *Device) route(w http.ResponseWriter, method, path string, body []byte) {
	const (
		lagPath           = "/v0/configuration/lag"
		lagStatePath      = "/v0/state/lag"
		autosensePath     = "/v0/configuration/autosense"
		autosensePortPath = "/v0/configuration/autosense/port/"
	)
	switch {
	case path == "/v0/state/openapi" && method == http.MethodGet:
		writeJSON(w, map[string]any{"version": map[string]any{"application": d.version, "schema": SchemaVersion}})
	case path == "/v0/state/system" && method == http.MethodGet:
		writeJSON(w, map[string]any{"sysName": "7520-48YE-8CE-FabricEngine"})
	case path == "/v0/configuration/spbm" && method == http.MethodGet:
		writeJSON(w, map[string]any{"spbmConfigMode": true})
	case path == lagPath && method == http.MethodGet:
		d.listLAGs(w)
	case path == lagPath && method == http.MethodPost:
		d.createLAG(w, body)
	case strings.HasPrefix(path, lagPath+"/"):
		d.lagByID(w, method, strings.TrimPrefix(path, lagPath+"/"), body)
	case path == lagStatePath && method == http.MethodGet:
		d.listLAGStates(w)
	case strings.HasPrefix(path, lagStatePath+"/") && method == http.MethodGet:
		d.lagState(w, strings.TrimPrefix(path, lagStatePath+"/"))
	case path == autosensePath && method == http.MethodGet:
		writeJSON(w, d.autosense)
	case path == autosensePath && method == http.MethodPatch:
		d.patchAutosense(w, body)
	case path == autosensePath+"/ports" && method == http.MethodGet:
		d.listAutosensePorts(w)
	case strings.HasPrefix(path, autosensePortPath):
		d.autosensePort(w, method, strings.TrimPrefix(path, autosensePortPath), body)
	case path == "/v0/state/autosense/ports" && method == http.MethodGet:
		d.listAutosensePortStates(w)
	case d.routeEthernet(w, method, path, body): // served there
	case d.routeSlpp(w, method, path, body): // served there
	default:
		writeError(w, http.StatusNotFound, path, "no such endpoint")
	}
}

// applyLAGDefaults fills the values of a bare MLT, as documented by the
// Ansible collection (extreme_fe_lag): name MLT-<id>, key "0", mode STATIC,
// CUSTOM load balancing and flex-uni off.
func applyLAGDefaults(lag *LAG) {
	if lag.Name == "" {
		lag.Name = "MLT-" + lag.ID
	}
	if lag.LACPKey == "" {
		lag.LACPKey = "0"
	}
	if lag.Mode == "" {
		lag.Mode = "STATIC"
	}
	if lag.MemberPorts == nil {
		lag.MemberPorts = []string{}
	}
	// "Fabric Engine (VOSS) will always return/set CUSTOM." (OpenAPI)
	lag.LoadBalanceAlgo = "CUSTOM"
}

// lagJSON renders a LAG GET response. Members are returned in port order,
// not request order: the provider documents that VOSS may reorder them.
func lagJSON(lag *LAG) map[string]any {
	return map[string]any{
		"lagId":           lag.ID,
		"name":            lag.Name,
		"memberPorts":     sortedPorts(lag.MemberPorts),
		"lacpKey":         lag.LACPKey,
		"loadBalanceAlgo": lag.LoadBalanceAlgo,
		"mode":            lag.Mode,
		"dynamic":         false,
		"origin":          "CONFIG",
		"flexUni":         lag.FlexUni,
	}
}

func (d *Device) sortedLAGs() []*LAG {
	lags := slices.Collect(maps.Values(d.lags))
	slices.SortFunc(lags, func(a, b *LAG) int { return comparePortNumbers(a.ID, b.ID) })
	return lags
}

func (d *Device) listLAGs(w http.ResponseWriter) {
	result := []map[string]any{}
	for _, lag := range d.sortedLAGs() {
		result = append(result, lagJSON(lag))
	}
	writeJSON(w, result)
}

func (d *Device) listLAGStates(w http.ResponseWriter) {
	result := []map[string]any{}
	for _, lag := range d.sortedLAGs() {
		result = append(result, map[string]any{"lagId": lag.ID, "name": lag.Name, "memberPorts": sortedPorts(lag.MemberPorts)})
	}
	writeJSON(w, result)
}

func (d *Device) lagState(w http.ResponseWriter, id string) {
	lag, ok := d.lags[id]
	if !ok {
		writeError(w, http.StatusNotFound, "/v0/state/lag/"+id, "LAG not found")
		return
	}
	writeJSON(w, map[string]any{"name": lag.Name, "memberPorts": sortedPorts(lag.MemberPorts)})
}

func (d *Device) createLAG(w http.ResponseWriter, body []byte) {
	const path = "/v0/configuration/lag"
	var request struct {
		LagID           string    `json:"lagId"`
		Name            *string   `json:"name"`
		MemberPorts     *[]string `json:"memberPorts"`
		LACPKey         *string   `json:"lacpKey"`
		LoadBalanceAlgo *string   `json:"loadBalanceAlgo"`
		Mode            *string   `json:"mode"`
	}
	if err := decodeStrict(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	// "On Fabric Engine (VOSS), the ID can be between 1 and 512." (OpenAPI)
	if id, err := strconv.Atoi(request.LagID); err != nil || id < 1 || id > 512 {
		writeError(w, http.StatusBadRequest, path, "lagId must be between 1 and 512")
		return
	}
	if _, exists := d.lags[request.LagID]; exists {
		writeError(w, http.StatusBadRequest, path, "LAG already exists")
		return
	}
	lag := LAG{ID: request.LagID}
	if request.Name != nil {
		lag.Name = *request.Name
	}
	if request.Mode != nil {
		// HEALTH_CHECK is Switch Engine (EXOS) only (OpenAPI).
		if !slices.Contains([]string{"STATIC", "LACP", "VLACP"}, *request.Mode) {
			writeError(w, http.StatusBadRequest, path, "unsupported mode")
			return
		}
		lag.Mode = *request.Mode
	}
	// LACP and VLACP need a key on create (device check F-7).
	if request.LACPKey == nil && (lag.Mode == "LACP" || lag.Mode == "VLACP") {
		writeError(w, http.StatusUnprocessableEntity, path, "LACP/VLACP cannot be created without lacp key in the payload")
		return
	}
	if request.LACPKey != nil {
		if !isDigits(*request.LACPKey) {
			writeError(w, http.StatusBadRequest, path, "invalid lacpKey")
			return
		}
		lag.LACPKey = *request.LACPKey
	}
	if request.MemberPorts != nil {
		if status, msg := d.checkMembers(*request.MemberPorts); msg != "" {
			writeError(w, status, path, msg)
			return
		}
		lag.MemberPorts = slices.Clone(*request.MemberPorts)
	}
	applyLAGDefaults(&lag)
	d.lags[lag.ID] = &lag
	w.WriteHeader(http.StatusNoContent)
}

// checkMembers rejects unknown ports and ports that already belong to a LAG,
// returning the status and message to answer with.
func (d *Device) checkMembers(ports []string) (int, string) {
	for _, port := range ports {
		if _, ok := d.ports[port]; !ok {
			return http.StatusBadRequest, "unknown port " + port
		}
		for _, lag := range d.lags {
			if slices.Contains(lag.MemberPorts, port) {
				// Device check F-8.
				return http.StatusUnprocessableEntity, "MLT port already in another MLT"
			}
		}
	}
	return 0, ""
}

func (d *Device) lagByID(w http.ResponseWriter, method, id string, body []byte) {
	path := "/v0/configuration/lag/" + id
	lag, ok := d.lags[id]
	if !ok {
		writeError(w, http.StatusNotFound, path, "LAG not found")
		return
	}
	switch method {
	case http.MethodGet:
		writeJSON(w, lagJSON(lag))
	case http.MethodPatch:
		// The PATCH schema has no mode or memberPorts: "Fabric Engine cannot
		// patch the aggregation mode" (Ansible extreme_fe_lag).
		var request struct {
			Name            *string `json:"name"`
			LACPKey         *string `json:"lacpKey"`
			LoadBalanceAlgo *string `json:"loadBalanceAlgo"`
			FlexUni         *bool   `json:"flexUni"`
		}
		if err := decodeStrict(body, &request); err != nil {
			writeError(w, http.StatusBadRequest, path, err.Error())
			return
		}
		updated := *lag
		if request.Name != nil {
			updated.Name = *request.Name
		}
		if request.LACPKey != nil {
			if !isDigits(*request.LACPKey) {
				writeError(w, http.StatusBadRequest, path, "invalid lacpKey")
				return
			}
			updated.LACPKey = *request.LACPKey
		}
		// VOSS resets flex-uni to false when a PATCH omits it (provider:
		// lagFlexUniForPatch).
		updated.FlexUni = request.FlexUni != nil && *request.FlexUni
		// VOSS cannot modify flex-uni while the current or the new LACP key is
		// zero (provider: validateLagTransition).
		if updated.FlexUni != lag.FlexUni && (lag.LACPKey == "0" || updated.LACPKey == "0") {
			writeError(w, http.StatusBadRequest, path, "flex-uni cannot be changed when the LACP key is 0")
			return
		}
		*lag = updated
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		// VOSS cannot delete a flex-uni-enabled LAG (provider: delete).
		if lag.FlexUni {
			writeError(w, http.StatusBadRequest, path, "disable flex-uni before deleting the LAG")
			return
		}
		delete(d.lags, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, path, "method not allowed")
	}
}

// autosenseFields describes the fields the OpenAPI specification allows in
// the global auto-sense settings: a nested map is an object, a string the
// JSON kind of a leaf.
var autosenseFields = map[string]any{
	"accessDiffservEnabled": "bool",
	"autoMltEnabled":        "bool",
	"dataIsid":              "int",
	"dhcpDetectionEnabled":  "bool",
	"dot1pOverrideEnabled":  "bool",
	"dot1xMultihost":        map[string]any{"eapMacMax": "int", "macMax": "int", "nonEapMacMax": "int"},
	"fabricAttach": map[string]any{
		"authKey":        map[string]any{"isEncrypted": "bool", "value": "string"},
		"camera":         map[string]any{"dot1xStatus": "string", "isid": "int"},
		"msgAuthEnabled": "bool",
		"ovs":            map[string]any{"isid": "int", "status": "string"},
		"proxy": map[string]any{
			"authForceEnabled": "bool", "mgmtCvid": "int", "mgmtIsid": "int",
			"noAuthIsid": "int", "ringMgmtCvid": "int", "ringMgmtIsid": "int",
		},
		"wapType1": map[string]any{"isid": "int", "status": "string"},
	},
	"isis": map[string]any{
		"helloAuth": map[string]any{
			"key":   map[string]any{"isEncrypted": "bool", "value": "string"},
			"keyId": "int",
			"type":  "string",
		},
		"l1Metric":            "int",
		"l1MetricAutoEnabled": "bool",
	},
	"onboardingIsid": "int",
	"voice":          map[string]any{"cvid": "int", "dot1xLldpAuthEnabled": "bool", "isid": "int"},
	"waitInterval":   "int",
}

// AutosenseFields returns the fields the OpenAPI specification allows in the
// global auto-sense settings: a nested map is an object, a string the JSON
// kind of a leaf.
func AutosenseFields() map[string]any {
	return deepCopy(autosenseFields)
}

var autosensePortFields = map[string]any{"enable": "bool", "nsi": "int", "waitInterval": "int"}

func (d *Device) patchAutosense(w http.ResponseWriter, body []byte) {
	const path = "/v0/configuration/autosense"
	settings, err := decodeSettings(body, autosenseFields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if message := autosenseMetricError(settings, d.autosense); message != "" {
		writeError(w, http.StatusUnprocessableEntity, path, message)
		return
	}
	if message := autosenseISIDError(settings, d.autosense, d.isids); message != "" {
		writeError(w, http.StatusUnprocessableEntity, path, message)
		return
	}
	if fabricAttach, ok := settings["fabricAttach"].(map[string]any); ok {
		hashKey(fabricAttach, "authKey")
	}
	if isis, ok := settings["isis"].(map[string]any); ok {
		if helloAuth, ok := isis["helloAuth"].(map[string]any); ok {
			hashKey(helloAuth, "key")
		}
	}
	merge(d.autosense, settings)
	if isis, ok := settings["isis"].(map[string]any); ok && isis["l1MetricAutoEnabled"] == true {
		// Turning auto on sets the metric (Device_check_results.md F-19: 100
		// read back as 10 at once).
		if current, ok := d.autosense["isis"].(map[string]any); ok {
			current["l1Metric"] = autosenseAutoL1Metric
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// autosenseDefaultOnboardingISID is the factory onboarding I-SID; it exists
// on every switch (Device_check_results.md #21).
const autosenseDefaultOnboardingISID = 15999999

// AddISIDs makes isids exist on the device, as a VLAN I-SID created on the
// CLI does (`vlan i-sid <vlan> <isid>`): the auto-sense I-SID fields accept
// only an I-SID that exists (Device_check_results.md F-18).
func (d *Device) AddISIDs(isids ...int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, isid := range isids {
		d.isids[isid] = true
	}
}

// autosenseExistingISIDFields are the auto-sense I-SID fields that accept only
// an I-SID that exists (0 means "not set" and is always accepted). Checked on
// Fabric Engine 9.3.2 (Device_check_results.md #21 and F-18 run 2).
var autosenseExistingISIDFields = [][]string{
	{"onboardingIsid"}, {"dataIsid"},
	{"fabricAttach", "camera", "isid"}, {"fabricAttach", "ovs", "isid"}, {"fabricAttach", "wapType1", "isid"},
	{"fabricAttach", "proxy", "noAuthIsid"},
}

// autosenseISIDWithCVID are the I-SID fields that need their C-VID instead:
// any I-SID is accepted, but not with C-VID 0, and the message names the VLAN
// (Device_check_results.md F-18 run 2; the full voice message from the last
// run, 2026-11-16).
var autosenseISIDWithCVID = []struct {
	object     []string
	isid, cvid string
	message    string
}{
	{[]string{"voice"}, "isid", "cvid", "The specified vlan id is out of range (1-4094). Please select another vlan id value"},
	{[]string{"fabricAttach", "proxy"}, "mgmtIsid", "mgmtCvid", "Invalid VLAN ID"},
	{[]string{"fabricAttach", "proxy"}, "ringMgmtIsid", "ringMgmtCvid", "Invalid VLAN ID"},
}

// autosenseISIDError is the device's answer to a PATCH that sets an I-SID that
// does not exist, or an I-SID with C-VID 0 where it needs one: the device
// refuses the whole PATCH. It is "" for any other PATCH.
func autosenseISIDError(patch, current map[string]any, isids map[int64]bool) string {
	for _, names := range autosenseExistingISIDFields {
		if isid, ok := lookupField(patch, names).(int64); ok && isid != 0 && !isids[isid] {
			return "Invalid i-sid,this i-sid does not exist"
		}
	}
	merged := deepCopy(current)
	merge(merged, deepCopy(patch))
	for _, rule := range autosenseISIDWithCVID {
		changed, _ := lookupField(patch, rule.object).(map[string]any)
		if changed == nil || (changed[rule.isid] == nil && changed[rule.cvid] == nil) {
			continue
		}
		object, _ := lookupField(merged, rule.object).(map[string]any)
		isid, _ := object[rule.isid].(int64)
		cvid, _ := object[rule.cvid].(int64)
		if isid != 0 && cvid == 0 {
			return rule.message
		}
	}
	return ""
}

// lookupField returns the value at the path given by names, or nil.
func lookupField(settings map[string]any, names []string) any {
	var value any = settings
	for _, name := range names {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[name]
	}
	return value
}

// autosenseAutoL1Metric is the IS-IS L1 metric the device reports once the
// metric is on auto (Device_check_results.md F-19).
const autosenseAutoL1Metric = int64(10)

// autosenseMetricError is the device's answer to a PATCH that sets l1Metric
// while the metric is, or is being turned, on auto: the device refuses the
// whole PATCH (Device_check_results.md F-19). It is "" for any other PATCH.
func autosenseMetricError(patch, current map[string]any) string {
	isis, ok := patch["isis"].(map[string]any)
	if !ok {
		return ""
	}
	if _, ok := isis["l1Metric"]; !ok {
		return ""
	}
	auto, ok := isis["l1MetricAutoEnabled"]
	if !ok {
		if currentIsis, ok := current["isis"].(map[string]any); ok {
			auto = currentIsis["l1MetricAutoEnabled"]
		}
	}
	if auto == true {
		return "cannot modify l1-metric if l1-metric auto is enabled"
	}
	return ""
}

// hashKey replaces a clear-text key with a hash, as the device returns keys:
// the OpenAPI says they are "always hashed on retrieval", and the device check
// (Device_check_results.md F-3) read them back with isEncrypted true. The hash
// format here is the fake's own.
func hashKey(object map[string]any, name string) {
	key, ok := object[name].(map[string]any)
	if !ok || key["isEncrypted"] == true {
		return
	}
	value, _ := key["value"].(string)
	sum := sha256.Sum256([]byte(value))
	object[name] = map[string]any{"isEncrypted": true, "value": hex.EncodeToString(sum[:])}
}

func (d *Device) listAutosensePorts(w http.ResponseWriter) {
	result := []map[string]any{}
	for _, port := range sortedPorts(slices.Collect(maps.Keys(d.ports))) {
		result = append(result, map[string]any{"portName": port, "portSettings": d.ports[port]})
	}
	writeJSON(w, result)
}

// listAutosensePortStates reports every port DOWN: the fake has no links.
func (d *Device) listAutosensePortStates(w http.ResponseWriter) {
	result := []map[string]any{}
	for _, port := range sortedPorts(slices.Collect(maps.Keys(d.ports))) {
		result = append(result, map[string]any{"portName": port, "state": "DOWN"})
	}
	writeJSON(w, result)
}

func (d *Device) autosensePort(w http.ResponseWriter, method, port string, body []byte) {
	path := "/v0/configuration/autosense/port/" + port
	settings, ok := d.ports[port]
	if !ok {
		writeError(w, http.StatusNotFound, path, "Not Found") // device check #19
		return
	}
	switch method {
	case http.MethodGet:
		writeJSON(w, settings)
	case http.MethodPatch:
		patch, err := decodeSettings(body, autosensePortFields)
		if err != nil {
			writeError(w, http.StatusBadRequest, path, err.Error())
			return
		}
		// waitInterval has a minimum of 2 (OpenAPI).
		if wait, ok := patch["waitInterval"].(int64); ok && wait < 2 {
			writeError(w, http.StatusBadRequest, path, "waitInterval must be at least 2")
			return
		}
		merge(settings, patch)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, path, "method not allowed")
	}
}

// decodeStrict decodes a JSON object into out and rejects unknown fields.
// Field names must match the struct's json tags exactly: encoding/json
// matches them case-insensitively, which would accept "lagid" for "lagId".
func decodeStrict(body []byte, out any) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	known := jsonFieldNames(out)
	for name := range fields {
		if !known[name] {
			return fmt.Errorf("invalid request body: unknown field %q", name)
		}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	return nil
}

// jsonFieldNames returns the json tag names of the struct out points to.
func jsonFieldNames(out any) map[string]bool {
	names := map[string]bool{}
	structType := reflect.TypeOf(out).Elem()
	for i := range structType.NumField() {
		name, _, _ := strings.Cut(structType.Field(i).Tag.Get("json"), ",")
		names[name] = true
	}
	return names
}

// decodeSettings decodes a settings PATCH body and checks every field against
// fields, converting integers to int64.
func decodeSettings(body []byte, fields map[string]any) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var settings map[string]any
	if err := decoder.Decode(&settings); err != nil {
		return nil, fmt.Errorf("invalid request body: %w", err)
	}
	if err := checkFields(settings, fields, ""); err != nil {
		return nil, err
	}
	return settings, nil
}

func checkFields(settings, fields map[string]any, prefix string) error {
	for name, value := range settings {
		kind, ok := fields[name]
		if !ok {
			return fmt.Errorf("unknown field %s%s", prefix, name)
		}
		switch kind := kind.(type) {
		case map[string]any:
			object, ok := value.(map[string]any)
			if !ok {
				return fmt.Errorf("field %s%s must be an object", prefix, name)
			}
			if err := checkFields(object, kind, prefix+name+"."); err != nil {
				return err
			}
		case string:
			converted, ok := convertLeaf(value, kind)
			if !ok {
				return fmt.Errorf("field %s%s must be a %s", prefix, name, kind)
			}
			settings[name] = converted
		}
	}
	return nil
}

func convertLeaf(value any, kind string) (any, bool) {
	switch kind {
	case "bool":
		v, ok := value.(bool)
		return v, ok
	case "string":
		v, ok := value.(string)
		return v, ok
	case "int":
		number, ok := value.(json.Number)
		if !ok {
			return nil, false
		}
		v, err := number.Int64()
		return v, err == nil
	}
	return nil, false
}

// merge applies patch to settings, merging nested objects field by field.
func merge(settings, patch map[string]any) {
	for name, value := range patch {
		object, isObject := value.(map[string]any)
		existing, existingIsObject := settings[name].(map[string]any)
		if isObject && existingIsObject {
			merge(existing, object)
			continue
		}
		settings[name] = value
	}
}

func deepCopy(settings map[string]any) map[string]any {
	if settings == nil {
		return nil
	}
	result := make(map[string]any, len(settings))
	for name, value := range settings {
		if object, ok := value.(map[string]any); ok {
			value = deepCopy(object)
		}
		result[name] = value
	}
	return result
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

// sortedPorts returns port names ordered by slot, then port.
func sortedPorts(ports []string) []string {
	result := slices.Clone(ports)
	slices.SortFunc(result, comparePortNumbers)
	return result
}

// comparePortNumbers orders "slot:port" names (and plain numbers) numerically.
func comparePortNumbers(a, b string) int {
	left, right := strings.Split(a, ":"), strings.Split(b, ":")
	for i := 0; i < len(left) && i < len(right); i++ {
		l, lerr := strconv.Atoi(left[i])
		r, rerr := strconv.Atoi(right[i])
		if lerr != nil || rerr != nil {
			if c := strings.Compare(left[i], right[i]); c != 0 {
				return c
			}
			continue
		}
		if l != r {
			return l - r
		}
	}
	return len(left) - len(right)
}

// writeError writes an error the way the device does (device check F-9): one
// top-level object, not the OpenAPI ErrorList. The device's debugLog carries
// internal details, so a placeholder is sent to check they are never shown.
func writeError(w http.ResponseWriter, status int, resource, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"debugLog":     "[fakedevice] internal debug detail",
		"errorCode":    status,
		"errorMessage": message,
		"resource":     BasePath + resource,
	})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

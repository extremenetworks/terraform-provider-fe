// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"terraform-provider-fe/internal/provider/client"
)

func TestProviderRegistration(t *testing.T) {
	provider, ok := New("test")().(*fabricEngineProvider)
	if !ok {
		t.Fatal("New did not return a *fabricEngineProvider")
	}
	ctx := context.Background()

	var resourceNames []string
	for _, factory := range provider.Resources(ctx) {
		var response resource.MetadataResponse
		factory().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "fe"}, &response)
		resourceNames = append(resourceNames, response.TypeName)
	}
	for _, name := range []string{"fe_autosense", "fe_autosense_port", "fe_lag", "fe_ethernet_interface",
		"fe_ethernet_port_global", "fe_ethernet_link_flap_detection", "fe_vlan",
		"fe_slpp_global_settings", "fe_slpp_port", "fe_slpp_vlan"} {
		if !slices.Contains(resourceNames, name) {
			t.Errorf("%s is not registered: %v", name, resourceNames)
		}
	}

	wantDataSources := []string{
		"fe_autosense",
		"fe_autosense_port",
		"fe_autosense_port_states",
		"fe_autosense_ports",
		"fe_lag",
		"fe_lag_state",
		"fe_lag_states",
		"fe_lags",
		"fe_ethernet_interface",
		"fe_ethernet_interfaces",
		"fe_ethernet_interface_state",
		"fe_ethernet_interfaces_state",
		"fe_ethernet_port_global",
		"fe_ethernet_link_flap_detection",
		"fe_ethernet_link_flap_detection_state",
		"fe_ethernet_eee_states",
		"fe_vlan_state",
		"fe_vlans_state",
		"fe_vlan",
		"fe_vlans",
		"fe_slpp",
		"fe_slpp_global_settings",
		"fe_slpp_port",
		"fe_slpp_state",
		"fe_slpp_vlan",
	}
	var dataSourceNames []string
	for _, factory := range provider.DataSources(ctx) {
		var response datasource.MetadataResponse
		factory().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fe"}, &response)
		dataSourceNames = append(dataSourceNames, response.TypeName)
	}
	for _, name := range wantDataSources {
		if !slices.Contains(dataSourceNames, name) {
			t.Errorf("%s is not registered: %v", name, dataSourceNames)
		}
	}
}

func TestCableTestActionRegistration(t *testing.T) {
	ctx := context.Background()
	instance, ok := New("test")().(provider.ProviderWithActions)
	if !ok {
		t.Fatal("provider does not implement provider.ProviderWithActions")
	}
	factories := instance.Actions(ctx)
	if len(factories) != 4 {
		t.Fatalf("expected four actions, got %d", len(factories))
	}
	for index, name := range []string{"fe_ethernet_cable_test", "fe_ethernet_interface_speed_set", "fe_cli", "fe_http_req"} {
		var response action.MetadataResponse
		factories[index]().Metadata(ctx, action.MetadataRequest{ProviderTypeName: "fe"}, &response)
		if response.TypeName != name {
			t.Fatalf("unexpected action: %s, want %s", response.TypeName, name)
		}
	}
}

func TestEthernetLinkFlapDetectionResourceRegistration(t *testing.T) {
	ctx := context.Background()
	instance := New("test")()
	for _, factory := range instance.Resources(ctx) {
		var response resource.MetadataResponse
		factory().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "fe"}, &response)
		if response.TypeName == "fe_ethernet_link_flap_detection" {
			return
		}
	}
	t.Fatal("fe_ethernet_link_flap_detection is not registered")
}

func noEnv(string) string { return "" }

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func baseModel() providerModel {
	return providerModel{
		Host:     types.StringValue("https://10.0.0.1"),
		BasePath: types.StringNull(),
		Username: types.StringValue("u"),
		Password: types.StringValue("p"),
		Token:    types.StringNull(),
		Insecure: types.BoolNull(),
		CACert:   types.StringNull(),
		Timeout:  types.Int64Null(),
		Retries:  types.Int64Null(),
		Debug:    types.BoolNull(),
		DebugLvl: types.Int64Null(),

		MaxConcurrentRequests: types.Int64Null(),
		TokenTTL:              types.Int64Null(),
	}
}

// TestBuildClientConfigDebug checks how the debug settings resolve from the
// provider block and FE_DEBUG / FE_DEBUG_LVL, and which combinations fail.
func TestBuildClientConfigDebug(t *testing.T) {
	tests := map[string]struct {
		debug     types.Bool
		level     types.Int64
		env       map[string]string
		wantErr   bool
		wantDebug bool
		wantLevel int64
	}{
		"off by default":            {debug: types.BoolNull(), level: types.Int64Null()},
		"on":                        {debug: types.BoolValue(true), level: types.Int64Null(), wantDebug: true},
		"on with level":             {debug: types.BoolValue(true), level: types.Int64Value(2), wantDebug: true, wantLevel: 2},
		"from environment":          {debug: types.BoolNull(), level: types.Int64Null(), env: map[string]string{"FE_DEBUG": "true", "FE_DEBUG_LVL": "1"}, wantDebug: true, wantLevel: 1},
		"config wins over env":      {debug: types.BoolValue(false), level: types.Int64Null(), env: map[string]string{"FE_DEBUG": "true"}},
		"level without debug":       {debug: types.BoolNull(), level: types.Int64Value(2), wantErr: true},
		"env level without debug":   {debug: types.BoolValue(false), level: types.Int64Null(), env: map[string]string{"FE_DEBUG_LVL": "2"}, wantErr: true},
		"level out of range":        {debug: types.BoolValue(true), level: types.Int64Null(), env: map[string]string{"FE_DEBUG_LVL": "4"}, wantErr: true},
		"env level 3 rejected":      {debug: types.BoolValue(true), level: types.Int64Null(), env: map[string]string{"FE_DEBUG_LVL": "3"}, wantErr: true},
		"config level 3 rejected":   {debug: types.BoolValue(true), level: types.Int64Value(3), wantErr: true},
		"level 2 is the maximum":    {debug: types.BoolValue(true), level: types.Int64Value(2), wantDebug: true, wantLevel: 2},
		"level not a number":        {debug: types.BoolValue(true), level: types.Int64Null(), env: map[string]string{"FE_DEBUG_LVL": "high"}, wantErr: true},
		"debug not a boolean":       {debug: types.BoolNull(), level: types.Int64Null(), env: map[string]string{"FE_DEBUG": "yes please"}, wantErr: true},
		"unknown debug is an error": {debug: types.BoolUnknown(), level: types.Int64Null(), wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m := baseModel()
			m.Debug, m.DebugLvl = tc.debug, tc.level
			cfg, diags := buildClientConfig(m, envOf(tc.env))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", diags.HasError(), tc.wantErr, diags)
			}
			if !tc.wantErr && (cfg.Debug != tc.wantDebug || cfg.DebugLevel != tc.wantLevel) {
				t.Fatalf("Debug = %v, DebugLevel = %d; want %v and %d", cfg.Debug, cfg.DebugLevel, tc.wantDebug, tc.wantLevel)
			}
		})
	}
}

func TestBuildClientConfigDefaults(t *testing.T) {
	cfg, diags := buildClientConfig(baseModel(), noEnv)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if cfg.Host != "https://10.0.0.1/rest/openapi" || cfg.Timeout != 60*time.Second || cfg.Retries != 3 || cfg.Insecure ||
		cfg.MaxConcurrentRequests != 3 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestBuildClientConfigEnvFallback(t *testing.T) {
	m := providerModel{
		Host: types.StringNull(), BasePath: types.StringNull(), Username: types.StringNull(),
		Password: types.StringNull(), Token: types.StringNull(), Insecure: types.BoolNull(),
		Timeout: types.Int64Null(), Retries: types.Int64Null(),
	}
	cfg, diags := buildClientConfig(m, envOf(map[string]string{
		"FE_HOST": "https://sw1/", "FE_USERNAME": "eu", "FE_PASSWORD": "ep",
		"FE_INSECURE": "true", "FE_TIMEOUT": "30", "FE_RETRIES": "1", "FE_MAX_CONCURRENT_REQUESTS": "2",
	}))
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if cfg.Username != "eu" || !cfg.Insecure || cfg.Timeout != 30*time.Second || cfg.Retries != 1 ||
		cfg.MaxConcurrentRequests != 2 {
		t.Fatalf("env not applied: %+v", cfg)
	}
}

// TestBuildClientConfigMaxConcurrentRequests checks that the provider block
// wins over FE_MAX_CONCURRENT_REQUESTS and that an unknown value is an error.
func TestBuildClientConfigMaxConcurrentRequests(t *testing.T) {
	m := baseModel()
	m.MaxConcurrentRequests = types.Int64Value(8)
	cfg, diags := buildClientConfig(m, envOf(map[string]string{"FE_MAX_CONCURRENT_REQUESTS": "2"}))
	if diags.HasError() || cfg.MaxConcurrentRequests != 8 {
		t.Fatalf("MaxConcurrentRequests = %d, %v; want 8", cfg.MaxConcurrentRequests, diags)
	}
	m.MaxConcurrentRequests = types.Int64Unknown()
	if _, diags := buildClientConfig(m, noEnv); !diags.HasError() {
		t.Fatal("an unknown max_concurrent_requests must be an error")
	}
}

// TestBuildClientConfigTokenTTL checks how token_ttl resolves from the
// provider block and FE_TOKEN_TTL, and which combinations fail.
func TestBuildClientConfigTokenTTL(t *testing.T) {
	tests := map[string]struct {
		ttl     types.Int64
		token   string
		env     map[string]string
		wantErr bool
		wantTTL int64
	}{
		"device default":           {ttl: types.Int64Null()},
		"set":                      {ttl: types.Int64Value(600), wantTTL: 600},
		"from environment":         {ttl: types.Int64Null(), env: map[string]string{"FE_TOKEN_TTL": "3600"}, wantTTL: 3600},
		"config wins over env":     {ttl: types.Int64Value(600), env: map[string]string{"FE_TOKEN_TTL": "3600"}, wantTTL: 600},
		"below the minimum":        {ttl: types.Int64Value(59), wantErr: true},
		"above the maximum":        {ttl: types.Int64Null(), env: map[string]string{"FE_TOKEN_TTL": "86401"}, wantErr: true},
		"not a number":             {ttl: types.Int64Null(), env: map[string]string{"FE_TOKEN_TTL": "1h"}, wantErr: true},
		"unknown is an error":      {ttl: types.Int64Unknown(), wantErr: true},
		"with a token":             {ttl: types.Int64Value(600), token: "t", wantErr: true},
		"from env with a token":    {ttl: types.Int64Null(), token: "t", env: map[string]string{"FE_TOKEN_TTL": "600"}, wantErr: true},
		"token, no ttl is allowed": {ttl: types.Int64Null(), token: "t"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m := baseModel()
			m.TokenTTL = tc.ttl
			if tc.token != "" {
				m.Username, m.Password, m.Token = types.StringNull(), types.StringNull(), types.StringValue(tc.token)
			}
			cfg, diags := buildClientConfig(m, envOf(tc.env))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", diags.HasError(), tc.wantErr, diags)
			}
			if !tc.wantErr && cfg.TokenTTL != tc.wantTTL {
				t.Fatalf("TokenTTL = %d, want %d", cfg.TokenTTL, tc.wantTTL)
			}
		})
	}
}

func TestBuildClientConfigUnknownValues(t *testing.T) {
	m := baseModel()
	m.Host = types.StringUnknown()
	_, diags := buildClientConfig(m, noEnv)
	if !diags.HasError() || !strings.Contains(diags.Errors()[0].Summary(), "Unknown") {
		t.Fatalf("expected unknown-value error, got %v", diags)
	}
}

func TestBuildClientConfigMissingCredentials(t *testing.T) {
	m := baseModel()
	m.Username, m.Password = types.StringNull(), types.StringNull()
	if _, diags := buildClientConfig(m, noEnv); len(diags.Errors()) != 2 {
		t.Fatalf("want missing username+password errors, got %v", diags)
	}
	m.Token = types.StringValue("tok")
	if _, diags := buildClientConfig(m, noEnv); diags.HasError() {
		t.Fatalf("token should replace credentials: %v", diags)
	}
}

func TestBuildClientConfigBadInput(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"bad insecure": {"FE_INSECURE": "maybe"},
		"bad timeout":  {"FE_TIMEOUT": "abc"},
		"range":        {"FE_RETRIES": "99"},
		"no requests":  {"FE_MAX_CONCURRENT_REQUESTS": "0"},
		"too many":     {"FE_MAX_CONCURRENT_REQUESTS": "17"},
	} {
		if _, diags := buildClientConfig(baseModel(), envOf(env)); !diags.HasError() {
			t.Errorf("%s: expected error", name)
		}
	}
	m := baseModel()
	m.Host = types.StringValue("10.0.0.1")
	if _, diags := buildClientConfig(m, noEnv); !diags.HasError() {
		t.Error("host without scheme should fail")
	}
}

func TestValidateHost(t *testing.T) {
	for host, ok := range map[string]bool{
		"https://10.0.0.1": true, "https://sw.example.com:9443": true, "http://lab": true,
		"10.0.0.1": false, "ftp://x": false, "https://": false,
		"https://user:secret@sw1": false, "https://sw1#debug": false, "https://sw1?x=1": false, "https://sw1?": false, "https://sw1#": false,
	} {
		if err := validateHost(host); (err == nil) != ok {
			t.Errorf("validateHost(%q) err=%v, want ok=%v", host, err, ok)
		}
	}
}

// clearFEEnv blanks every FE_* variable in the environment (all of them, not
// a list, so a new setting cannot be missed), so tests that go through
// Configure do not depend on the developer's shell. t.Setenv restores the
// original values when the test ends; an empty value counts as unset.
func clearFEEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "FE_") {
			t.Setenv(name, "")
		}
	}
}

func TestProviderConfigureDoesNotContactDevice(t *testing.T) {
	clearFEEnv(t)
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	p, cfg := providerConfig(t, map[string]tftypes.Value{
		"host":     str(srv.URL),
		"username": str("u"),
		"password": str("p"),
	})
	var resp provider.ConfigureResponse
	p.Configure(context.Background(), provider.ConfigureRequest{Config: cfg}, &resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure returned errors: %v", resp.Diagnostics)
	}
	if _, ok := resp.ResourceData.(*client.Client); !ok {
		t.Fatalf("ResourceData = %T, want *client.Client", resp.ResourceData)
	}
	if _, ok := resp.DataSourceData.(*client.Client); !ok {
		t.Fatalf("DataSourceData = %T, want *client.Client", resp.DataSourceData)
	}
	if got := atomic.LoadInt32(&requests); got != 0 {
		t.Fatalf("Configure sent %d request(s) to the device, want 0 (login must be lazy)", got)
	}
}

func TestBuildClientConfigValidatesEnvBasePath(t *testing.T) {
	if _, diags := buildClientConfig(baseModel(), envOf(map[string]string{"FE_BASE_PATH": "rest/openapi?x=1"})); !diags.HasError() {
		t.Fatal("FE_BASE_PATH with a query string must be rejected")
	}
	m := baseModel()
	m.BasePath = types.StringValue("rest/openapi#frag")
	if _, diags := buildClientConfig(m, noEnv); !diags.HasError() {
		t.Fatal("base_path with a fragment must be rejected")
	}
}

func TestValidateConfigEmptyHostFallsBackToEnv(t *testing.T) {
	// ValidateConfig must not reject an explicit empty host; Configure resolves FE_HOST.
	m := baseModel()
	m.Host = types.StringValue("")
	cfg, diags := buildClientConfig(m, envOf(map[string]string{"FE_HOST": "https://env-host"}))
	if diags.HasError() || cfg.Host != "https://env-host/rest/openapi" {
		t.Fatalf("empty host should fall back to FE_HOST: %+v %v", cfg, diags)
	}
	if _, diags := buildClientConfig(m, noEnv); !diags.HasError() {
		t.Fatal("empty host with no FE_HOST must be reported as missing")
	}
}

func providerConfig(t *testing.T, values map[string]tftypes.Value) (provider.Provider, tfsdk.Config) {
	t.Helper()
	ctx := context.Background()
	p := New("test")()
	var sresp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sresp)

	objType, ok := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("provider schema is not an object type")
	}
	all := map[string]tftypes.Value{}
	for name, typ := range objType.AttributeTypes {
		all[name] = tftypes.NewValue(typ, nil)
	}
	for name, v := range values {
		all[name] = v
	}
	return p, tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, all)}
}

func validateConfigDiags(t *testing.T, values map[string]tftypes.Value) diag.Diagnostics {
	t.Helper()
	p, cfg := providerConfig(t, values)
	validator, ok := p.(provider.ProviderWithValidateConfig)
	if !ok {
		t.Fatal("provider does not implement ValidateConfig")
	}
	var resp provider.ValidateConfigResponse
	validator.ValidateConfig(context.Background(), provider.ValidateConfigRequest{Config: cfg}, &resp)
	return resp.Diagnostics
}

func str(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }

func TestValidateConfigAuthConflicts(t *testing.T) {
	tests := map[string]struct {
		values  map[string]tftypes.Value
		wantErr bool
	}{
		"token and credentials conflict": {map[string]tftypes.Value{"token": str("t"), "username": str("u")}, true},
		"empty token with credentials":   {map[string]tftypes.Value{"token": str(""), "username": str("u"), "password": str("p")}, false},
		"empty credentials with token":   {map[string]tftypes.Value{"token": str("t"), "username": str(""), "password": str("")}, false},
		"token only":                     {map[string]tftypes.Value{"token": str("t")}, false},
		"empty host falls back to env":   {map[string]tftypes.Value{"host": str("")}, false},
		"host with fragment":             {map[string]tftypes.Value{"host": str("https://sw1#debug")}, true},
		"bad base_path":                  {map[string]tftypes.Value{"base_path": str("rest/openapi?x=1")}, true},
		"debug_lvl with debug false":     {map[string]tftypes.Value{"debug": tftypes.NewValue(tftypes.Bool, false), "debug_lvl": tftypes.NewValue(tftypes.Number, 2)}, true},
		"debug_lvl with debug true":      {map[string]tftypes.Value{"debug": tftypes.NewValue(tftypes.Bool, true), "debug_lvl": tftypes.NewValue(tftypes.Number, 2)}, false},
		"debug_lvl, debug from env":      {map[string]tftypes.Value{"debug_lvl": tftypes.NewValue(tftypes.Number, 2)}, false},
		"token_ttl with token":           {map[string]tftypes.Value{"token": str("t"), "token_ttl": tftypes.NewValue(tftypes.Number, 600)}, true},
		"token_ttl with credentials":     {map[string]tftypes.Value{"username": str("u"), "token_ttl": tftypes.NewValue(tftypes.Number, 600)}, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			diags := validateConfigDiags(t, tc.values)
			if got := diags.HasError(); got != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", got, tc.wantErr, diags)
			}
		})
	}
}

func TestHostValidationErrorsDoNotEchoCredentials(t *testing.T) {
	for _, host := range []string{
		"https://user:secret@switch?x=1",
		"https://user:secret@switch",
		"ftp://user:secret@switch",
		"https://user:secret@",
		"https://user:secret@sw1#frag",
		"://user:secret@switch",
	} {
		err := validateHost(host)
		if err == nil {
			t.Errorf("%q should be rejected", host)
			continue
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "switch") {
			t.Errorf("error for %q echoes the supplied value: %v", host, err)
		}
	}
	diags := validateConfigDiags(t, map[string]tftypes.Value{"host": str("https://user:secret@switch?x=1")})
	for _, d := range diags {
		if strings.Contains(d.Summary()+d.Detail(), "secret") {
			t.Errorf("diagnostic leaks the password: %s %s", d.Summary(), d.Detail())
		}
	}
}

func TestBuildClientConfigRejectsConflictingResolvedAuth(t *testing.T) {
	tests := map[string]struct {
		mutate  func(*providerModel)
		env     map[string]string
		wantErr bool
	}{
		"env token with config credentials": {func(*providerModel) {}, map[string]string{"FE_TOKEN": "tok"}, true},
		"config token with env credentials": {func(m *providerModel) {
			m.Username, m.Password, m.Token = types.StringNull(), types.StringNull(), types.StringValue("tok")
		}, map[string]string{"FE_USERNAME": "u", "FE_PASSWORD": "p"}, true},
		"env token with env password": {func(m *providerModel) {
			m.Username, m.Password = types.StringNull(), types.StringNull()
		}, map[string]string{"FE_TOKEN": "tok", "FE_PASSWORD": "p"}, true},
		"env token alone": {func(m *providerModel) {
			m.Username, m.Password = types.StringNull(), types.StringNull()
		}, map[string]string{"FE_TOKEN": "tok"}, false},
		"empty config credentials with env token": {func(m *providerModel) {
			m.Username, m.Password = types.StringValue(""), types.StringValue("")
		}, map[string]string{"FE_TOKEN": "tok"}, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m := baseModel()
			tc.mutate(&m)
			_, diags := buildClientConfig(m, envOf(tc.env))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", diags.HasError(), tc.wantErr, diags)
			}
			if tc.wantErr && !strings.Contains(diags.Errors()[0].Summary(), "Conflicting authentication settings") {
				t.Fatalf("unexpected summary: %v", diags.Errors()[0].Summary())
			}
		})
	}
}

// registeredNames returns the type names of every resource and data source the
// provider registers.
func registeredNames(t *testing.T) (resources, dataSources []string) {
	t.Helper()
	ctx := context.Background()
	p, ok := New("test")().(*fabricEngineProvider)
	if !ok {
		t.Fatal("New did not return a *fabricEngineProvider")
	}
	for _, factory := range p.Resources(ctx) {
		var resp resource.MetadataResponse
		factory().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "fe"}, &resp)
		resources = append(resources, resp.TypeName)
	}
	for _, factory := range p.DataSources(ctx) {
		var resp datasource.MetadataResponse
		factory().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fe"}, &resp)
		dataSources = append(dataSources, resp.TypeName)
	}
	slices.Sort(resources)
	slices.Sort(dataSources)
	return resources, dataSources
}

// readmeNames returns the names listed in a row of the README's
// supported-objects table, e.g. the row that starts with "| Resource |".
func readmeNames(t *testing.T, readme, rowLabel string) []string {
	t.Helper()
	prefix := "| " + rowLabel + " |"
	for _, line := range strings.Split(readme, "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		var names []string
		for _, cell := range strings.Split(strings.TrimPrefix(line, prefix), ",") {
			if name := strings.Trim(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(cell), "|")), "` "); name != "" {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		return names
	}
	t.Fatalf("README.md has no %q row in its supported-objects table", rowLabel)
	return nil
}

// TestDocumentationListsEveryRegisteredObject fails when a resource or data
// source is registered but missing from the README table, the changelog or the
// generated docs (or documented but no longer registered), so documentation
// cannot silently fall behind the provider.
func TestDocumentationListsEveryRegisteredObject(t *testing.T) {
	resources, dataSources := registeredNames(t)

	readmeBytes, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readme := string(readmeBytes)
	for label, registered := range map[string][]string{"Resource": resources, "Data source": dataSources} {
		if got := readmeNames(t, readme, label); !slices.Equal(got, registered) {
			t.Errorf("README.md %q row lists %v, but the provider registers %v", label, got, registered)
		}
	}

	changelogBytes, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	changelog := string(changelogBytes)
	for kind, names := range map[string][]string{"Resource": resources, "Data Source": dataSources} {
		for _, name := range names {
			if want := "* **New " + kind + ":** `" + name + "`"; !strings.Contains(changelog, want) {
				t.Errorf("CHANGELOG.md has no line %q", want)
			}
		}
	}

	// tfplugindocs writes docs/resources/<name>.md and docs/data-sources/<name>.md
	// with the "fe_" provider prefix removed.
	for dir, names := range map[string][]string{"resources": resources, "data-sources": dataSources} {
		for _, name := range names {
			page := "../../docs/" + dir + "/" + strings.TrimPrefix(name, "fe_") + ".md"
			if _, err := os.Stat(page); err != nil {
				t.Errorf("%s is registered but has no generated docs page (%s): run `make generate`", name, page)
			}
		}
	}
}

// testCertPEM returns the PEM certificate of a test TLS server.
func testCertPEM(t *testing.T) string {
	t.Helper()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
}

func TestBuildClientConfigInsecureWarns(t *testing.T) {
	for name, tc := range map[string]struct {
		insecure types.Bool
		env      map[string]string
		warn     bool
	}{
		"insecure in config": {types.BoolValue(true), nil, true},
		"FE_INSECURE":        {types.BoolNull(), map[string]string{"FE_INSECURE": "true"}, true},
		"verification on":    {types.BoolValue(false), nil, false},
		"default":            {types.BoolNull(), nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := baseModel()
			m.Insecure = tc.insecure
			_, diags := buildClientConfig(m, envOf(tc.env))
			if diags.HasError() {
				t.Fatalf("unexpected errors: %v", diags)
			}
			if got := len(diags.Warnings()) == 1; got != tc.warn {
				t.Fatalf("warning = %v, want %v: %v", got, tc.warn, diags)
			}
		})
	}
}

func TestBuildClientConfigCACert(t *testing.T) {
	certPEM := testCertPEM(t)

	m := baseModel()
	m.CACert = types.StringValue(certPEM)
	if cfg, diags := buildClientConfig(m, noEnv); diags.HasError() || cfg.RootCAs == nil {
		t.Fatalf("ca_cert not applied: %+v %v", cfg, diags)
	}
	if cfg, diags := buildClientConfig(baseModel(), envOf(map[string]string{"FE_CA_CERT": certPEM})); diags.HasError() || cfg.RootCAs == nil {
		t.Fatalf("FE_CA_CERT not applied: %+v %v", cfg, diags)
	}
	if cfg, _ := buildClientConfig(baseModel(), noEnv); cfg.RootCAs != nil {
		t.Fatal("RootCAs set without ca_cert; the system CAs must be used")
	}

	for name, tc := range map[string]struct {
		caCert   types.String
		insecure types.Bool
		env      map[string]string
		summary  string
	}{
		"file path instead of PEM": {types.StringValue("/etc/ssl/device-ca.pem"), types.BoolNull(), nil, "Invalid ca_cert"},
		"FE_CA_CERT not PEM":       {types.StringNull(), types.BoolNull(), map[string]string{"FE_CA_CERT": "ca.pem"}, "Invalid FE_CA_CERT"},
		"with insecure":            {types.StringValue(certPEM), types.BoolValue(true), nil, "Conflicting TLS settings"},
		"FE_CA_CERT and FE_INSECURE": {types.StringNull(), types.BoolNull(),
			map[string]string{"FE_CA_CERT": certPEM, "FE_INSECURE": "true"}, "Conflicting TLS settings"},
	} {
		t.Run(name, func(t *testing.T) {
			m := baseModel()
			m.CACert, m.Insecure = tc.caCert, tc.insecure
			_, diags := buildClientConfig(m, envOf(tc.env))
			if !diags.HasError() || diags.Errors()[0].Summary() != tc.summary {
				t.Fatalf("want error %q, got %v", tc.summary, diags)
			}
		})
	}
}

func TestValidateConfigCACert(t *testing.T) {
	certPEM := testCertPEM(t)
	for name, tc := range map[string]struct {
		values  map[string]tftypes.Value
		wantErr bool
	}{
		"valid ca_cert":         {map[string]tftypes.Value{"ca_cert": str(certPEM)}, false},
		"ca_cert is not PEM":    {map[string]tftypes.Value{"ca_cert": str("device-ca.pem")}, true},
		"ca_cert with insecure": {map[string]tftypes.Value{"ca_cert": str(certPEM), "insecure": tftypes.NewValue(tftypes.Bool, true)}, true},
		"empty ca_cert":         {map[string]tftypes.Value{"ca_cert": str("")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := validateConfigDiags(t, tc.values).HasError(); got != tc.wantErr {
				t.Fatalf("HasError = %v, want %v", got, tc.wantErr)
			}
		})
	}
}

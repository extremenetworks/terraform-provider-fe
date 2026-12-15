// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-fe/internal/provider/autosense"
	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/ethernet"
	"terraform-provider-fe/internal/provider/lag"
	"terraform-provider-fe/internal/provider/misc"
	"terraform-provider-fe/internal/provider/slpp"
	"terraform-provider-fe/internal/provider/spbm"
	"terraform-provider-fe/internal/provider/vlan"
)

const (
	defaultBasePath              = "rest/openapi"
	defaultTimeout               = 60
	defaultRetries               = 3
	defaultMaxConcurrentRequests = 3
)

// Ensure the implementation satisfies the framework interfaces.
var (
	_ provider.Provider                   = &fabricEngineProvider{}
	_ provider.ProviderWithActions        = &fabricEngineProvider{}
	_ provider.ProviderWithValidateConfig = &fabricEngineProvider{}
)

type fabricEngineProvider struct {
	version string
}

// providerModel maps the provider `fe {}` config block.
type providerModel struct {
	Host     types.String `tfsdk:"host"`
	BasePath types.String `tfsdk:"base_path"`
	Username types.String `tfsdk:"username"`
	Password types.String `tfsdk:"password"`
	Token    types.String `tfsdk:"token"`
	Insecure types.Bool   `tfsdk:"insecure"`
	CACert   types.String `tfsdk:"ca_cert"`
	Timeout  types.Int64  `tfsdk:"timeout"`
	Retries  types.Int64  `tfsdk:"retries"`
	Debug    types.Bool   `tfsdk:"debug"`
	DebugLvl types.Int64  `tfsdk:"debug_lvl"`
	// MaxConcurrentRequests caps the requests in flight to the device.
	MaxConcurrentRequests types.Int64 `tfsdk:"max_concurrent_requests"`
	// TokenTTL is the lifetime asked for the token generated at login.
	TokenTTL types.Int64 `tfsdk:"token_ttl"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &fabricEngineProvider{version: version} }
}

func (p *fabricEngineProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "fe"
	resp.Version = p.version
}

func (p *fabricEngineProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage Extreme Networks Fabric Engine (VOSS) devices via the on-box OpenAPI.\n\n" +
			"One provider block manages one device. To manage several devices, declare the provider " +
			"more than once with an `alias` and select it per resource with `provider = fe.<alias>`.",
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				MarkdownDescription: "Device base URL, e.g. `https://10.0.0.1`. May also be set via `FE_HOST`.",
				Optional:            true,
			},
			"base_path": schema.StringAttribute{
				MarkdownDescription: "OpenAPI base path on the device. Defaults to `rest/openapi`. May also be set via `FE_BASE_PATH`.",
				Optional:            true,
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "Username. May also be set via `FE_USERNAME`. Not used when `token` is set.",
				Optional:            true,
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "Password. May also be set via `FE_PASSWORD`. Not used when `token` is set.",
				Optional:            true,
				Sensitive:           true,
			},
			"token": schema.StringAttribute{
				MarkdownDescription: "Pre-generated API token. When set, no login is performed and `username`/`password` are not needed. " +
					"May also be set via `FE_TOKEN`.",
				Optional:  true,
				Sensitive: true,
			},
			"token_ttl": schema.Int64Attribute{
				MarkdownDescription: "Lifetime in seconds (60-86400) of the API token the provider generates when it logs in " +
					"with `username` and `password`. The value applies to that token only. When unset, the device's default lifetime applies: " +
					"86400 seconds (24 hours) unless changed on the device through CLI, which is the only way to change it. " +
					"The provider logs in again " +
					"when the token expires. Cannot be combined with `token`. May also be set via `FE_TOKEN_TTL`.",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(60, 86400)},
			},
			"insecure": schema.BoolAttribute{
				MarkdownDescription: "Skip TLS certificate verification (lab only; every plan and apply shows a warning)." +
					"May also be set via `FE_INSECURE`. For VOSS versions before 9.4.2, only self-signed certificates are supported, " +
					"for this boolean set to true to run, the self-signed certificates need to be installed on the host device on which " +
					"terraform is being run.",
				Optional: true,
			},
			"ca_cert": schema.StringAttribute{
				MarkdownDescription: "PEM-encoded CA certificate(s) that signed the device certificate, for example " +
					"`file(\"device-ca.pem\")`. When set, only these CAs are trusted instead of the system's. " +
					"Cannot be combined with `insecure = true`. May also be set via `FE_CA_CERT` (the PEM text, not a file path).",
				Optional: true,
			},
			"timeout": schema.Int64Attribute{
				MarkdownDescription: "Per-request timeout in seconds (1-600). Defaults to `60`. May also be set via `FE_TIMEOUT`.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 600)},
			},
			"retries": schema.Int64Attribute{
				MarkdownDescription: "Number of retries for transient failures (HTTP 429/502/503/504, and network errors on reads). " +
					"Defaults to `3`. May also be set via `FE_RETRIES`.",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(0, 10)},
			},
			"max_concurrent_requests": schema.Int64Attribute{
				MarkdownDescription: "Most API requests in flight to the device at once (1-16), whatever Terraform's " +
					"`-parallelism`. Configuration changes are always sent one at a time. Defaults to `3`. " +
					"May also be set via `FE_MAX_CONCURRENT_REQUESTS`.",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(1, 16)},
			},
			"debug": schema.BoolAttribute{
				MarkdownDescription: "Ask the device to write debug details for every API request the provider sends; " +
					"the debug details include the decoded login token (user name, client address, validity). " +
					"For troubleshooting only. Defaults to `false`. May also be set via `FE_DEBUG`.",
				Optional: true,
			},
			"debug_lvl": schema.Int64Attribute{
				MarkdownDescription: "Controls the device's log verbosity when `debug` is `true` (the `debugLvl` query parameter): " +
					"`1` controller activity, `2` also API-to-NOS interactions. `1` logs little (a plain read may log " +
					"nothing); `2` shows what the request did on the device. Only `1` and `2` are accepted. " +
					"Requires `debug = true`. When unset, the device default is used. May also be set via `FE_DEBUG_LVL`.",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(1, 2)},
			},
		},
	}
}

// ValidateConfig checks the provider block at validate/plan time. Unknown
// values are skipped; they are checked again in Configure once known.
func (p *fabricEngineProvider) ValidateConfig(ctx context.Context, req provider.ValidateConfigRequest, resp *provider.ValidateConfigResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// An empty host is skipped here: it falls back to FE_HOST in Configure,
	// which reports a missing host if neither source supplies one.
	if known(cfg.Host) && cfg.Host.ValueString() != "" {
		if err := validateHost(cfg.Host.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("host"), "Invalid host", err.Error())
		}
	}
	if known(cfg.BasePath) {
		if err := validateBasePath(cfg.BasePath.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("base_path"), "Invalid base_path", err.Error())
		}
	}
	if knownNonEmpty(cfg.CACert) {
		if _, err := certPool(cfg.CACert.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("ca_cert"), "Invalid ca_cert", err.Error())
		}
		if known(cfg.Insecure) && cfg.Insecure.ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("ca_cert"), "Conflicting TLS settings",
				"Set either ca_cert or insecure = true, not both: insecure skips the certificate check that ca_cert is for.")
		}
	}
	// Empty strings count as unset, consistent with how Configure resolves
	// them (e.g. unused auth variables that default to "").
	if knownNonEmpty(cfg.Token) && (knownNonEmpty(cfg.Username) || knownNonEmpty(cfg.Password)) {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Conflicting authentication settings",
			"Set either token, or username and password, not both.")
	}
	if knownNonEmpty(cfg.Token) && known(cfg.TokenTTL) {
		resp.Diagnostics.AddAttributeError(path.Root("token_ttl"), "token_ttl with token",
			"token_ttl sets the lifetime of the token the provider generates at login; a configured token is used as is. "+
				"Remove token_ttl, or use username and password instead of token.")
	}
	if known(cfg.DebugLvl) && known(cfg.Debug) && !cfg.Debug.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("debug_lvl"), "debug_lvl without debug",
			"debug_lvl only takes effect when debug = true. Set debug = true or remove debug_lvl.")
	}
}

func knownNonEmpty(v types.String) bool {
	return known(v) && v.ValueString() != ""
}

func known(v interface {
	IsNull() bool
	IsUnknown() bool
}) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// validateBasePath rejects values that would turn endpoint suffixes into query
// or fragment text instead of path.
func validateBasePath(base string) error {
	if strings.ContainsAny(base, "?# \t\r\n") {
		return errors.New("base_path must be a plain path such as `rest/openapi`, without query, fragment or spaces")
	}
	return nil
}

// certPool builds the pool of CAs trusted for the device from PEM text.
func certPool(pemText string) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(pemText)) {
		return nil, errors.New("no PEM certificate found; ca_cert must contain the CA certificate text " +
			"(-----BEGIN CERTIFICATE-----), not a file path. Use file(\"ca.pem\") to read a file")
	}
	return pool, nil
}

// validateHost accepts an http(s) URL with a host part, e.g. https://10.0.0.1:443.
//
// Error messages never include the supplied value: it may carry credentials
// (https://user:secret@host) and would end up in a Terraform diagnostic.
func validateHost(host string) error {
	u, err := url.Parse(host)
	if err != nil {
		return errors.New("host is not a valid URL; expected a value such as https://10.0.0.1")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("host must start with https:// (or http:// for a lab device)")
	}
	if u.User != nil || strings.Contains(u.Host, "@") {
		return errors.New("host must not contain credentials; use the username and password settings instead")
	}
	if strings.ContainsAny(host, "?#") {
		return errors.New("host must not contain a query (?) or fragment (#); the base path and endpoint are appended to it")
	}
	if u.Hostname() == "" {
		return errors.New("host has no host name or address")
	}
	return nil
}

func (p *fabricEngineProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clientCfg, diags := buildClientConfig(cfg, os.Getenv)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// No network I/O here: the client logs in lazily on its first request, so
	// `terraform validate` and plans that touch no device never contact it.
	clientCfg.UserAgent = "terraform-provider-fe/" + p.version
	c := client.NewWithConfig(clientCfg)
	resp.ResourceData = c
	resp.DataSourceData = c
	resp.ActionData = c
}

func (p *fabricEngineProvider) Actions(_ context.Context) []func() action.Action {
	return []func() action.Action{
		ethernet.NewEthernetCableTestAction,
		ethernet.NewEthernetInterfaceSpeedSetAction,
		misc.NewCLIAction,
		misc.NewHTTPReqAction,
	}
}

// Resources and DataSources register every resource and data source the provider exposes.
func (p *fabricEngineProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		autosense.NewAutosensePortResource,
		autosense.NewAutosenseResource,
		spbm.NewSpbmGlobalsettingsResource,
		spbm.NewSpbmInstanceResource,
		spbm.NewIsisGlobalSettingsResource,
		lag.NewLagResource,
		slpp.NewSlppGlobalSettingsResource,
		slpp.NewSlppPortResource,
		slpp.NewSlppVlanResource,
		vlan.NewVlanResource,
		ethernet.NewEthernetInterfaceResource,
		ethernet.NewEthernetPortGlobalResource,
		ethernet.NewEthernetLinkFlapDetectionResource,
	}
}

func (p *fabricEngineProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		autosense.NewAutosenseDataSource,
		autosense.NewAutosensePortDataSource,
		autosense.NewAutosensePortsDataSource,
		autosense.NewAutosensePortStatesDataSource,
		spbm.NewSpbmGlobalsettingsDataSource,
		spbm.NewSpbmInstanceDataSource,
		spbm.NewIsisGlobalSettingsDataSource,
		lag.NewLagDataSource,
		lag.NewLagsDataSource,
		lag.NewLagStateDataSource,
		lag.NewLagStatesDataSource,
		slpp.NewSlppGlobalSettingsDataSource,
		slpp.NewSlppPortDataSource,
		slpp.NewSlppVlanDataSource,
		slpp.NewSlppDataSource,
		slpp.NewSlppStateDataSource,
		vlan.NewVlanDataSource,
		vlan.NewVlansDataSource,
		vlan.NewVlanStateDataSource,
		vlan.NewVlansStateDataSource,
		ethernet.NewEthernetInterfaceDataSource,
		ethernet.NewEthernetInterfacesDataSource,
		ethernet.NewEthernetInterfaceStateDataSource,
		ethernet.NewEthernetInterfacesStateDataSource,
		ethernet.NewEthernetPortGlobalDataSource,
		ethernet.NewEthernetLinkFlapDetectionDataSource,
		ethernet.NewEthernetLinkFlapDetectionStateDataSource,
		ethernet.NewEthernetEeeStatesDataSource,
		misc.NewOpenapiStateDataSource,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// buildClientConfig merges the provider block with FE_* environment variables
// (config wins) and validates the result. It is pure so it can be unit tested.
func buildClientConfig(cfg providerModel, getenv func(string) string) (client.Config, diag.Diagnostics) {
	var diags diag.Diagnostics

	for _, f := range []struct {
		name  string
		value interface{ IsUnknown() bool }
	}{
		{"host", cfg.Host}, {"base_path", cfg.BasePath}, {"username", cfg.Username},
		{"password", cfg.Password}, {"token", cfg.Token}, {"insecure", cfg.Insecure}, {"ca_cert", cfg.CACert},
		{"timeout", cfg.Timeout}, {"retries", cfg.Retries}, {"debug", cfg.Debug}, {"debug_lvl", cfg.DebugLvl},
		{"max_concurrent_requests", cfg.MaxConcurrentRequests}, {"token_ttl", cfg.TokenTTL},
	} {
		if f.value.IsUnknown() {
			diags.AddAttributeError(path.Root(f.name), "Unknown fe provider value",
				fmt.Sprintf("The provider cannot be configured because %q is not known yet. "+
					"Set it to a static value, use an environment variable, or make sure it is known at plan time.", f.name))
		}
	}
	if diags.HasError() {
		return client.Config{}, diags
	}

	host := firstNonEmpty(cfg.Host.ValueString(), getenv("FE_HOST"))
	base := firstNonEmpty(cfg.BasePath.ValueString(), getenv("FE_BASE_PATH"), defaultBasePath)
	user := firstNonEmpty(cfg.Username.ValueString(), getenv("FE_USERNAME"))
	pass := firstNonEmpty(cfg.Password.ValueString(), getenv("FE_PASSWORD"))
	token := firstNonEmpty(cfg.Token.ValueString(), getenv("FE_TOKEN"))

	if host == "" {
		diags.AddAttributeError(path.Root("host"), "Missing device host",
			"Set host in the provider block or the FE_HOST environment variable.")
	} else if err := validateHost(host); err != nil {
		diags.AddAttributeError(path.Root("host"), "Invalid host", err.Error())
	}
	if err := validateBasePath(base); err != nil {
		attr := path.Root("base_path")
		if cfg.BasePath.IsNull() {
			diags.AddError("Invalid FE_BASE_PATH", err.Error())
		} else {
			diags.AddAttributeError(attr, "Invalid base_path", err.Error())
		}
	}
	// Re-check exclusivity on the resolved values: FE_TOKEN plus an explicit
	// username/password passes ValidateConfig but would silently ignore the
	// credentials.
	if token != "" && (user != "" || pass != "") {
		diags.AddAttributeError(path.Root("token"), "Conflicting authentication settings",
			"Set either token, or username and password, not both. "+
				"Settings from FE_TOKEN, FE_USERNAME and FE_PASSWORD are included in this check.")
	}
	if token == "" {
		if user == "" {
			diags.AddAttributeError(path.Root("username"), "Missing username",
				"Set username (or FE_USERNAME), or provide a token (token / FE_TOKEN).")
		}
		if pass == "" {
			diags.AddAttributeError(path.Root("password"), "Missing password",
				"Set password (or FE_PASSWORD), or provide a token (token / FE_TOKEN).")
		}
	}

	insecure, d := boolSetting(cfg.Insecure, getenv("FE_INSECURE"), "FE_INSECURE")
	diags.Append(d...)

	if insecure {
		warning := "TLS certificate verification is off, so the device's identity is not checked: anyone on the network " +
			"path could impersonate it and receive the credentials. Use only in a lab. For a device with a private CA, " +
			"set ca_cert instead."
		if cfg.Insecure.IsNull() {
			diags.AddWarning("TLS verification disabled (FE_INSECURE)", warning)
		} else {
			diags.AddAttributeWarning(path.Root("insecure"), "TLS verification disabled", warning)
		}
	}

	var rootCAs *x509.CertPool
	if caCert := firstNonEmpty(cfg.CACert.ValueString(), getenv("FE_CA_CERT")); caCert != "" {
		pool, err := certPool(caCert)
		switch {
		case err != nil && cfg.CACert.IsNull():
			diags.AddError("Invalid FE_CA_CERT", err.Error())
		case err != nil:
			diags.AddAttributeError(path.Root("ca_cert"), "Invalid ca_cert", err.Error())
		case insecure:
			diags.AddAttributeError(path.Root("ca_cert"), "Conflicting TLS settings",
				"Set either ca_cert or insecure, not both (settings from FE_CA_CERT and FE_INSECURE are included).")
		default:
			rootCAs = pool
		}
	}

	timeout, d := intSetting(cfg.Timeout, getenv("FE_TIMEOUT"), "timeout", "FE_TIMEOUT", defaultTimeout, 1, 600)
	diags.Append(d...)
	retries, d := intSetting(cfg.Retries, getenv("FE_RETRIES"), "retries", "FE_RETRIES", defaultRetries, 0, 10)
	diags.Append(d...)
	maxConcurrent, d := intSetting(cfg.MaxConcurrentRequests, getenv("FE_MAX_CONCURRENT_REQUESTS"),
		"max_concurrent_requests", "FE_MAX_CONCURRENT_REQUESTS", defaultMaxConcurrentRequests, 1, 16)
	diags.Append(d...)
	// 0 means "not set": the device default applies.
	var tokenTTL int64
	if !cfg.TokenTTL.IsNull() || getenv("FE_TOKEN_TTL") != "" {
		tokenTTL, d = intSetting(cfg.TokenTTL, getenv("FE_TOKEN_TTL"), "token_ttl", "FE_TOKEN_TTL", 0, 60, 86400)
		diags.Append(d...)
		if token != "" && !d.HasError() {
			diags.AddAttributeError(path.Root("token_ttl"), "token_ttl with token",
				"token_ttl sets the lifetime of the token the provider generates at login; a configured token is used as is. "+
					"Remove token_ttl, or use username and password instead of token "+
					"(settings from FE_TOKEN and FE_TOKEN_TTL are included in this check).")
		}
	}
	debug, d := boolSetting(cfg.Debug, getenv("FE_DEBUG"), "FE_DEBUG")
	diags.Append(d...)
	// 0 means "not set": the device default applies.
	var debugLevel int64
	if !cfg.DebugLvl.IsNull() || getenv("FE_DEBUG_LVL") != "" {
		debugLevel, d = intSetting(cfg.DebugLvl, getenv("FE_DEBUG_LVL"), "debug_lvl", "FE_DEBUG_LVL", 0, 1, 2)
		diags.Append(d...)
		if !debug && !d.HasError() {
			diags.AddAttributeError(path.Root("debug_lvl"), "debug_lvl without debug",
				"debug_lvl only takes effect when debug = true. Set debug = true (or FE_DEBUG=true), or remove debug_lvl "+
					"(settings from FE_DEBUG and FE_DEBUG_LVL are included in this check).")
		}
	}

	if diags.HasError() {
		return client.Config{}, diags
	}

	// The device serves the OpenAPI under a base path (default rest/openapi),
	// e.g. https://<ip>/rest/openapi/v0/... — fold it into the client base URL.
	fullHost := strings.TrimRight(host, "/") + "/" + strings.Trim(base, "/")
	return client.Config{
		Host:                  fullHost,
		Username:              user,
		Password:              pass,
		Token:                 token,
		TokenTTL:              tokenTTL,
		Insecure:              insecure,
		RootCAs:               rootCAs,
		Timeout:               time.Duration(timeout) * time.Second,
		Retries:               retries,
		Debug:                 debug,
		DebugLevel:            debugLevel,
		MaxConcurrentRequests: maxConcurrent,
	}, diags
}

// boolSetting resolves a boolean from config, then the environment; unset is false.
func boolSetting(v types.Bool, env, envName string) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	if !v.IsNull() || env == "" {
		return v.ValueBool(), diags
	}
	parsed, err := strconv.ParseBool(env)
	if err != nil {
		diags.AddError("Invalid "+envName, fmt.Sprintf("%s=%q is not a boolean (use true or false).", envName, env))
	}
	return parsed, diags
}

// intSetting resolves an integer from config, then the environment, then a default.
func intSetting(v types.Int64, env, name, envName string, def, minV, maxV int64) (int64, diag.Diagnostics) {
	var diags diag.Diagnostics
	n := def
	switch {
	case !v.IsNull():
		n = v.ValueInt64()
	case env != "":
		parsed, err := strconv.ParseInt(env, 10, 64)
		if err != nil {
			diags.AddError("Invalid "+envName, fmt.Sprintf("%s=%q is not an integer.", envName, env))
			return def, diags
		}
		n = parsed
	}
	if n < minV || n > maxV {
		diags.AddAttributeError(path.Root(name), "Invalid "+name,
			fmt.Sprintf("%s must be between %d and %d, got %d.", name, minV, maxV, n))
	}
	return n, diags
}

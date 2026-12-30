// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	genSlpp "terraform-provider-fe/internal/provider/slpp/generated/datasource_slpp"
	genGlobal "terraform-provider-fe/internal/provider/slpp/generated/datasource_slpp_global_settings"
	genPort "terraform-provider-fe/internal/provider/slpp/generated/datasource_slpp_port"
	genState "terraform-provider-fe/internal/provider/slpp/generated/datasource_slpp_state"
	genVlan "terraform-provider-fe/internal/provider/slpp/generated/datasource_slpp_vlan"
)

const slppStatePath = "/v0/state/slpp"

var _ datasource.DataSourceWithConfigure = (*slppDataSource)(nil)

// slppDataSource reads one SLPP endpoint into its generated schema.
type slppDataSource struct {
	client      *client.Client
	name        string
	description string
	schema      func(context.Context) schema.Schema
	// key is the attribute that identifies the object, empty without one.
	key string
	// endpoint returns the request path and the value of key.
	endpoint func(context.Context, tfsdk.Config) (string, any, diag.Diagnostics)
}

func fixedEndpoint(endpoint string) func(context.Context, tfsdk.Config) (string, any, diag.Diagnostics) {
	return func(context.Context, tfsdk.Config) (string, any, diag.Diagnostics) { return endpoint, nil, nil }
}

// NewSlppGlobalSettingsDataSource constructs the fe_slpp_global_settings data source.
func NewSlppGlobalSettingsDataSource() datasource.DataSource {
	return &slppDataSource{
		name: "slpp_global_settings", schema: genGlobal.SlppGlobalSettingsDataSourceSchema, endpoint: fixedEndpoint(slppPath),
		description: "Reads the global SLPP setting.",
	}
}

// NewSlppDataSource constructs the fe_slpp data source.
func NewSlppDataSource() datasource.DataSource {
	return &slppDataSource{
		name: "slpp", schema: genSlpp.SlppDataSourceSchema, endpoint: fixedEndpoint(slppPath),
		description: "Reads the whole SLPP configuration: the global setting and the settings of every port and VLAN.",
	}
}

// NewSlppStateDataSource constructs the fe_slpp_state data source.
func NewSlppStateDataSource() datasource.DataSource {
	return &slppDataSource{
		name: "slpp_state", schema: genState.SlppStateDataSourceSchema, endpoint: fixedEndpoint(slppStatePath),
		description: "Reads the SLPP Guard state of every port, for example to find ports that SLPP Guard disabled.",
	}
}

// NewSlppPortDataSource constructs the fe_slpp_port data source.
func NewSlppPortDataSource() datasource.DataSource {
	return &slppDataSource{
		name: "slpp_port", schema: genPort.SlppPortDataSourceSchema, key: "port",
		description: "Reads the SLPP settings of one port.",
		endpoint: func(ctx context.Context, config tfsdk.Config) (string, any, diag.Diagnostics) {
			var port types.String
			diagnostics := config.GetAttribute(ctx, path.Root("port"), &port)
			return portPath(port), port.ValueString(), diagnostics
		},
	}
}

// NewSlppVlanDataSource constructs the fe_slpp_vlan data source.
func NewSlppVlanDataSource() datasource.DataSource {
	return &slppDataSource{
		name: "slpp_vlan", schema: genVlan.SlppVlanDataSourceSchema, key: "vlan_id",
		description: "Reads the SLPP setting of one VLAN.",
		endpoint: func(ctx context.Context, config tfsdk.Config) (string, any, diag.Diagnostics) {
			var id types.Int64
			diagnostics := config.GetAttribute(ctx, path.Root("vlan_id"), &id)
			return vlanPath(id), id.ValueInt64(), diagnostics
		},
	}
}

func (d *slppDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *slppDataSource) Schema(ctx context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = d.schema(ctx)
	resp.Schema.MarkdownDescription = d.description
	describe(d.name, resp.Schema.Attributes)
}

// attributeDescriptions is keyed by the attribute and the one above it, or the
// data source for a top-level attribute: the OpenAPI describes none of them.
var attributeDescriptions = map[string]string{
	"slpp_global_settings.enabled": "Whether SLPP is enabled on the switch.",
	"slpp.enabled":                 "Whether SLPP is enabled on the switch.",
	"slpp.ports":                   "The SLPP settings of every port.",
	"slpp.vlans":                   "The SLPP setting of every VLAN, ordered by VLAN ID.",
	"slpp_state.ports":             "The SLPP Guard state of every port.",
	"slpp_port.port":               "The name of the port, for example `1:5`.",
	"slpp_vlan.vlan_id":            "The VLAN ID, 1 to 4094.",
	"slpp_vlan.enabled":            "Whether SLPP is enabled on the VLAN.",
	"vlans.vlan_id":                "The VLAN ID.",
	"vlans.enabled":                "Whether SLPP is enabled on the VLAN.",
	"ports.port_name":              "The name of the port, for example `1:5`.",
	"ports.port_settings":          "The SLPP settings of the port.",
	"ports.safe_guard":             "The SLPP Guard state of the port.",
	"safe_guard.status":            "`BLOCKING`: SLPP Guard disabled the port. `MONITORING`: SLPP Guard is enabled and the port is up. `NONE`: SLPP Guard is not enabled, or the port has no link.",
	"safe_guard.origin":            "Where the SLPP Guard setting comes from: `CONFIG` or `RADIUS`.",
	"safe_guard.timer_count":       "Seconds since SLPP Guard disabled the port; it is enabled again at `guard_timeout`. `0` while the port is not blocked.",
}

func init() {
	for _, parent := range []string{"slpp_port", "port_settings"} {
		for name, description := range portSettingDescriptions {
			attributeDescriptions[parent+"."+name] = description
		}
	}
}

func describe(parent string, attributes map[string]schema.Attribute) {
	for name, attribute := range attributes {
		description := attributeDescriptions[parent+"."+name]
		switch typed := attribute.(type) {
		case schema.BoolAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.Int64Attribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.StringAttribute:
			typed.MarkdownDescription = description
			attributes[name] = typed
		case schema.SingleNestedAttribute:
			typed.MarkdownDescription = description
			describe(name, typed.Attributes)
			attributes[name] = typed
		case schema.ListNestedAttribute:
			typed.MarkdownDescription = description
			describe(name, typed.NestedObject.Attributes)
			attributes[name] = typed
		}
	}
}

func (d *slppDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (d *slppDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configure.Ready(d.client, &resp.Diagnostics) {
		return
	}
	endpoint, key, diagnostics := d.endpoint(ctx, req.Config)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	var response map[string]any
	if err := d.client.Do(ctx, http.MethodGet, endpoint, nil, &response); err != nil {
		resp.Diagnostics.AddError("Error reading fe_"+d.name, err.Error())
		return
	}
	if d.key != "" {
		if response == nil {
			response = map[string]any{}
		}
		response[d.key] = key
	}
	value, err := terraformValue(ctx, d.schema(ctx).Type(), response)
	if err != nil {
		resp.Diagnostics.AddError("Error converting the fe_"+d.name+" response", err.Error())
		return
	}
	resp.State.Raw = value
}

// terraformValue converts an API object to a value of schemaType. Attributes
// without a value are null; fields the schema does not have are ignored.
func terraformValue(ctx context.Context, schemaType attr.Type, response map[string]any) (tftypes.Value, error) {
	// The device lists the VLANs in no particular order, which would show up
	// as changes in every plan that uses the list.
	if vlans, ok := response["vlans"].([]any); ok {
		slices.SortFunc(vlans, func(a, b any) int { return cmp.Compare(vlanID(a), vlanID(b)) })
	}
	raw, err := json.Marshal(terraformNames(response))
	if err != nil {
		return tftypes.Value{}, fmt.Errorf("encode response: %w", err)
	}
	value, err := tftypes.ValueFromJSONWithOpts(raw, schemaType.TerraformType(ctx), tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true})
	if err != nil {
		return tftypes.Value{}, fmt.Errorf("decode response: %w", err)
	}
	return value, nil
}

func vlanID(entry any) float64 {
	object, _ := entry.(map[string]any)
	switch id := object["vlanId"].(type) {
	case float64:
		return id
	case json.Number:
		number, _ := id.Float64()
		return number
	}
	return 0
}

// terraformNames converts the camelCase keys of an API value to snake_case.
func terraformNames(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			var name strings.Builder
			for _, character := range key {
				if unicode.IsUpper(character) {
					name.WriteByte('_')
				}
				name.WriteRune(unicode.ToLower(character))
			}
			result[name.String()] = terraformNames(item)
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = terraformNames(item)
		}
		return result
	default:
		return value
	}
}

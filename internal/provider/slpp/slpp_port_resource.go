// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/slpp/generated/resource_slpp_port"
)

var (
	_ resource.ResourceWithConfigure      = (*slppPortResource)(nil)
	_ resource.ResourceWithImportState    = (*slppPortResource)(nil)
	_ resource.ResourceWithValidateConfig = (*slppPortResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*slppPortResource)(nil)
)

// errExclusive is returned instead of the device's "Operation not allowed".
var errExclusive = errors.New("enable_guard and enable_packet_rx cannot both be true on a port")

// portSettingDescriptions is shared with the data sources.
var portSettingDescriptions = map[string]string{
	"enable_guard": "Whether SLPP Guard is enabled: the port is disabled when it receives an SLPP packet. " +
		"Cannot be combined with `enable_packet_rx`.",
	"enable_packet_rx": "Whether the port counts received SLPP packets and is disabled when `packet_rx_threshold` " +
		"is reached. Cannot be combined with `enable_guard`.",
	"guard_timeout":       "Seconds a port disabled by SLPP Guard stays disabled: 10 to 65535, or 0 to keep it disabled until it is enabled again by hand.",
	"packet_rx_threshold": "Number of received SLPP packets that disables the port, 1 to 500.",
}

var portName = regexp.MustCompile(`^\d{1,3}:\d{1,3}(:\d{1,2})?$`)

type slppPortResource struct{ client *client.Client }

// NewSlppPortResource constructs the fe_slpp_port resource.
func NewSlppPortResource() resource.Resource { return &slppPortResource{} }

// portSettings is the request and response body of the port endpoint.
type portSettings struct {
	EnableGuard       *bool  `json:"enableGuard,omitempty"`
	EnablePacketRx    *bool  `json:"enablePacketRx,omitempty"`
	GuardTimeout      *int64 `json:"guardTimeout,omitempty"`
	PacketRxThreshold *int64 `json:"packetRxThreshold,omitempty"`
}

// defaultPortSettings is what destroy sets. guardTimeout has no OpenAPI
// default; 60 is the factory value of Fabric Engine 9.4.0.0.
func defaultPortSettings() portSettings {
	off, timeout, threshold := false, int64(60), int64(1)
	return portSettings{EnableGuard: &off, EnablePacketRx: &off, GuardTimeout: &timeout, PacketRxThreshold: &threshold}
}

func portPath(port types.String) string {
	return slppPath + "/ports/" + url.PathEscape(port.ValueString())
}

func (r *slppPortResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_slpp_port"
}

func (r *slppPortResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.SlppPortResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Manages how one port reacts to SLPP packets. A port uses either packet reception " +
		"(`enable_packet_rx`, typically on links between switches) or SLPP Guard (`enable_guard`, typically on access " +
		"ports), not both. Packet reception only has an effect while SLPP is enabled globally " +
		"(`fe_slpp_global_settings`).\n\n" +
		"Settings left out of the configuration keep their value on the switch, with one exception: turning one of the two " +
		"modes on turns the other one off.\n\n" +
		"**Destroy resets the port**: `enable_guard` and `enable_packet_rx` to `false`, `packet_rx_threshold` to `1` " +
		"(OpenAPI defaults) and `guard_timeout` to `60` (factory value)."

	for name, attribute := range resp.Schema.Attributes {
		switch typed := attribute.(type) {
		case resourceschema.BoolAttribute:
			typed.MarkdownDescription = portSettingDescriptions[name]
			typed.PlanModifiers = append(typed.PlanModifiers, boolplanmodifier.UseStateForUnknown())
			resp.Schema.Attributes[name] = typed
		case resourceschema.Int64Attribute:
			typed.MarkdownDescription = portSettingDescriptions[name]
			typed.PlanModifiers = append(typed.PlanModifiers, int64planmodifier.UseStateForUnknown())
			if name == "guard_timeout" { // an anyOf in the OpenAPI, which the generator cannot express
				typed.Validators = []validator.Int64{int64validator.Any(int64validator.OneOf(0), int64validator.Between(10, 65535))}
			}
			resp.Schema.Attributes[name] = typed
		case resourceschema.StringAttribute: // port
			typed.Required, typed.Optional, typed.Computed = true, false, false
			typed.MarkdownDescription = "The name of the port, for example `1:5`. Changing it replaces the resource: " +
				"the old port is reset and the new one configured."
			typed.PlanModifiers = append(typed.PlanModifiers, stringplanmodifier.RequiresReplace())
			resp.Schema.Attributes[name] = typed
		}
	}
}

func (r *slppPortResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *slppPortResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config gen.SlppPortModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if config.EnableGuard.ValueBool() && config.EnablePacketRx.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("enable_guard"), "Conflicting SLPP settings", errExclusive.Error())
	}
}

// ModifyPlan plans the mode left out of the configuration as off when the
// other one is turned on: the device refuses to have both on.
func (r *slppPortResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config gen.SlppPortModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, mode := range []struct {
		configured, other types.Bool
		otherName         string
	}{
		{config.EnableGuard, config.EnablePacketRx, "enable_packet_rx"},
		{config.EnablePacketRx, config.EnableGuard, "enable_guard"},
	} {
		switch {
		case !mode.other.IsNull():
		case mode.configured.IsUnknown(): // Terraform plans again at apply, when it is known
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(mode.otherName), types.BoolUnknown())...)
		case mode.configured.ValueBool():
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(mode.otherName), types.BoolValue(false))...)
		}
	}
}

func (r *slppPortResource) read(ctx context.Context, model *gen.SlppPortModel) (portSettings, error) {
	var current portSettings
	if err := r.client.Do(ctx, http.MethodGet, portPath(model.Port), nil, &current); err != nil {
		return current, err
	}
	model.EnableGuard = types.BoolPointerValue(current.EnableGuard)
	model.EnablePacketRx = types.BoolPointerValue(current.EnablePacketRx)
	model.GuardTimeout = types.Int64PointerValue(current.GuardTimeout)
	model.PacketRxThreshold = types.Int64PointerValue(current.PacketRxThreshold)
	return current, nil
}

// changed returns want when it is known and differs from the current value.
func changed[T comparable](want, current *T) *T {
	if want == nil || (current != nil && *want == *current) {
		return nil
	}
	return want
}

func isTrue(value *bool) bool { return value != nil && *value }

// portUpdates returns the PATCH bodies that change current to want, with only
// the changed settings; nil fields of want are left alone.
func portUpdates(current, want portSettings) ([]portSettings, error) {
	guard, packetRx := want.EnableGuard, want.EnablePacketRx
	if guard == nil {
		guard = current.EnableGuard
	}
	if packetRx == nil {
		packetRx = current.EnablePacketRx
	}
	if isTrue(guard) && isTrue(packetRx) {
		return nil, errExclusive
	}
	update := portSettings{
		EnableGuard:       changed(want.EnableGuard, current.EnableGuard),
		EnablePacketRx:    changed(want.EnablePacketRx, current.EnablePacketRx),
		GuardTimeout:      changed(want.GuardTimeout, current.GuardTimeout),
		PacketRxThreshold: changed(want.PacketRxThreshold, current.PacketRxThreshold),
	}
	if update == (portSettings{}) {
		return nil, nil
	}
	// The device refuses a request that turns one mode off and the other one
	// on (HTTP 422 "Operation not allowed", Fabric Engine 9.4.0.0).
	if update.EnableGuard != nil && update.EnablePacketRx != nil {
		var off portSettings
		if isTrue(update.EnableGuard) {
			off.EnablePacketRx, update.EnablePacketRx = update.EnablePacketRx, nil
		} else {
			off.EnableGuard, update.EnableGuard = update.EnableGuard, nil
		}
		return []portSettings{off, update}, nil
	}
	return []portSettings{update}, nil
}

// write applies want and refreshes model from the device.
func (r *slppPortResource) write(ctx context.Context, model *gen.SlppPortModel, want portSettings) error {
	current, err := r.read(ctx, model)
	if err != nil {
		return fmt.Errorf("read current SLPP port settings: %w", err)
	}
	updates, err := portUpdates(current, want)
	if err != nil {
		return err
	}
	for _, update := range updates {
		if err := r.client.Do(ctx, http.MethodPatch, portPath(model.Port), update, nil); err != nil {
			return err
		}
	}
	if len(updates) != 0 {
		_, err = r.read(ctx, model)
	}
	return err
}

// plannedSettings leaves out null and unknown values.
func plannedSettings(model gen.SlppPortModel) portSettings {
	known := func(value types.Bool) *bool {
		if value.IsUnknown() {
			return nil
		}
		return value.ValueBoolPointer()
	}
	number := func(value types.Int64) *int64 {
		if value.IsUnknown() {
			return nil
		}
		return value.ValueInt64Pointer()
	}
	return portSettings{
		EnableGuard: known(model.EnableGuard), EnablePacketRx: known(model.EnablePacketRx),
		GuardTimeout: number(model.GuardTimeout), PacketRxThreshold: number(model.PacketRxThreshold),
	}
}

func (r *slppPortResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data gen.SlppPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, &data, plannedSettings(data)); err != nil {
		resp.Diagnostics.AddError("Error creating fe_slpp_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppPortResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data gen.SlppPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if _, err := r.read(ctx, &data); err != nil {
		if client.NotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading fe_slpp_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppPortResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data gen.SlppPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, &data, plannedSettings(data)); err != nil {
		resp.Diagnostics.AddError("Error updating fe_slpp_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppPortResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data gen.SlppPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := r.write(ctx, &data, defaultPortSettings()); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error resetting fe_slpp_port", err.Error())
	}
}

func (r *slppPortResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !portName.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid SLPP port import ID",
			"The import ID must be a port name. Example: terraform import fe_slpp_port.uplink 1:5")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("port"), req, resp)
}

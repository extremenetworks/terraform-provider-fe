// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/slpp/generated/resource_slpp_vlan"
)

var (
	_ resource.ResourceWithConfigure   = (*slppVlanResource)(nil)
	_ resource.ResourceWithImportState = (*slppVlanResource)(nil)
)

type slppVlanResource struct{ client *client.Client }

// NewSlppVlanResource constructs the fe_slpp_vlan resource.
func NewSlppVlanResource() resource.Resource { return &slppVlanResource{} }

func vlanPath(id types.Int64) string {
	return slppPath + "/vlan/" + strconv.FormatInt(id.ValueInt64(), 10)
}

func (r *slppVlanResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_slpp_vlan"
}

func (r *slppVlanResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.SlppVlanResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Enables or disables SLPP on one existing VLAN: the switch sends SLPP packets into " +
		"the VLANs it is enabled on. SLPP must also be enabled globally (`fe_slpp_global_settings`). Backbone VLANs " +
		"(`SPBM_BVLAN`) do not support SLPP.\n\n" +
		"Set `vlan_id` from the `fe_vlan` resource, so that this resource is destroyed before the VLAN. The switch " +
		"keeps the SLPP setting of a VLAN that is deleted through the API, and applies it again when a VLAN with the same " +
		"ID is created before the next reboot. It cannot be changed while the VLAN does not exist.\n\n" +
		"**Destroy disables SLPP on the VLAN**, the OpenAPI default."
	resp.Schema.Attributes["enabled"] = resourceschema.BoolAttribute{
		Required:            true,
		MarkdownDescription: "Whether SLPP is enabled on the VLAN.",
	}
	// TestSlppVlanResourceSchema fails if the generated vlan_id is not an integer.
	if id, ok := resp.Schema.Attributes["vlan_id"].(resourceschema.Int64Attribute); ok {
		id.Required, id.Optional, id.Computed = true, false, false
		id.MarkdownDescription = "The VLAN ID, 1 to 4094. Changing it replaces the resource: SLPP is disabled on the old VLAN."
		id.PlanModifiers = append(id.PlanModifiers, int64planmodifier.RequiresReplace())
		resp.Schema.Attributes["vlan_id"] = id
	}
}

func (r *slppVlanResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *slppVlanResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data gen.SlppVlanModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := writeEnabled(ctx, r.client, vlanPath(data.VlanId), data.Enabled)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_slpp_vlan", err.Error())
		return
	}
	data.Enabled = enabled
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppVlanResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data gen.SlppVlanModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := readEnabled(ctx, r.client, vlanPath(data.VlanId))
	if client.NotFound(err) { // the VLAN was deleted
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_slpp_vlan", err.Error())
		return
	}
	data.Enabled = enabled
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppVlanResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data gen.SlppVlanModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := writeEnabled(ctx, r.client, vlanPath(data.VlanId), data.Enabled)
	if err != nil {
		resp.Diagnostics.AddError("Error updating fe_slpp_vlan", err.Error())
		return
	}
	data.Enabled = enabled
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppVlanResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data gen.SlppVlanModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if _, err := writeEnabled(ctx, r.client, vlanPath(data.VlanId), types.BoolValue(false)); err != nil && !client.NotFound(err) {
		resp.Diagnostics.AddError("Error resetting fe_slpp_vlan", err.Error())
	}
}

func (r *slppVlanResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 1 || id > 4094 {
		resp.Diagnostics.AddError("Invalid SLPP VLAN import ID",
			"The import ID must be a VLAN ID from 1 to 4094. Example: terraform import fe_slpp_vlan.users 10")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vlan_id"), id)...)
}

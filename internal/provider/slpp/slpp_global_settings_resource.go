// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
	gen "terraform-provider-fe/internal/provider/slpp/generated/resource_slpp_global_settings"
)

var (
	_ resource.ResourceWithConfigure   = (*slppGlobalSettingsResource)(nil)
	_ resource.ResourceWithImportState = (*slppGlobalSettingsResource)(nil)
)

type slppGlobalSettingsResource struct{ client *client.Client }

// NewSlppGlobalSettingsResource constructs the fe_slpp_global_settings resource.
func NewSlppGlobalSettingsResource() resource.Resource { return &slppGlobalSettingsResource{} }

func (r *slppGlobalSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_slpp_global_settings"
}

func (r *slppGlobalSettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = gen.SlppGlobalSettingsResourceSchema(ctx)
	resp.Schema.MarkdownDescription = "Enables or disables the Simple Loop Prevention Protocol (SLPP) on the switch. " +
		"SLPP also has to be enabled on the VLANs that send SLPP packets (`fe_slpp_vlan`) and on the ports that act on " +
		"received ones (`fe_slpp_port`); those settings are kept while SLPP is disabled globally.\n\n" +
		"**Destroy disables SLPP on the switch**, the OpenAPI default. Declare at most one of these resources per switch."
	resp.Schema.Attributes["enabled"] = resourceschema.BoolAttribute{
		Required:            true,
		MarkdownDescription: "Whether SLPP is enabled on the switch.",
	}
}

func (r *slppGlobalSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *slppGlobalSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data gen.SlppGlobalSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := writeEnabled(ctx, r.client, slppPath, data.Enabled)
	if err != nil {
		resp.Diagnostics.AddError("Error creating fe_slpp_global_settings", err.Error())
		return
	}
	data.Enabled = enabled
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppGlobalSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := readEnabled(ctx, r.client, slppPath)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_slpp_global_settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &gen.SlppGlobalSettingsModel{Enabled: enabled})...)
}

func (r *slppGlobalSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data gen.SlppGlobalSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	enabled, err := writeEnabled(ctx, r.client, slppPath, data.Enabled)
	if err != nil {
		resp.Diagnostics.AddError("Error updating fe_slpp_global_settings", err.Error())
		return
	}
	data.Enabled = enabled
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *slppGlobalSettingsResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if _, err := writeEnabled(ctx, r.client, slppPath, types.BoolValue(false)); err != nil {
		resp.Diagnostics.AddError("Error resetting fe_slpp_global_settings", err.Error())
	}
}

func (r *slppGlobalSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "global" {
		resp.Diagnostics.AddError("Invalid SLPP import ID", "The import ID must be exactly \"global\" because "+
			"fe_slpp_global_settings manages a single settings object per switch. "+
			"Example: terraform import fe_slpp_global_settings.this global")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &gen.SlppGlobalSettingsModel{})...)
}

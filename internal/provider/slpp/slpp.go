// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package slpp manages the Simple Loop Prevention Protocol (SLPP) settings.
package slpp

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
)

// slppPath is the endpoint of the global SLPP settings; the port and VLAN
// settings are below it.
const slppPath = "/v0/configuration/slpp"

// enabledSettings is the body of the global and the per-VLAN endpoint. The
// global GET also returns every port and VLAN, which is ignored here.
type enabledSettings struct {
	Enabled *bool `json:"enabled"`
}

func readEnabled(ctx context.Context, apiClient *client.Client, path string) (types.Bool, error) {
	var settings enabledSettings
	if err := apiClient.Do(ctx, http.MethodGet, path, nil, &settings); err != nil {
		return types.BoolNull(), err
	}
	return types.BoolPointerValue(settings.Enabled), nil
}

// writeEnabled sets the planned value and returns what the device reports.
func writeEnabled(ctx context.Context, apiClient *client.Client, path string, enabled types.Bool) (types.Bool, error) {
	if err := apiClient.Do(ctx, http.MethodPatch, path, enabledSettings{Enabled: enabled.ValueBoolPointer()}, nil); err != nil {
		return types.BoolNull(), err
	}
	return readEnabled(ctx, apiClient, path)
}

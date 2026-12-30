// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package slpp

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
)

// TestSlppDataSourceDescriptions finds attributes missing in attributeDescriptions.
func TestSlppDataSourceDescriptions(t *testing.T) {
	ctx := context.Background()
	for _, factory := range []func() datasource.DataSource{
		NewSlppGlobalSettingsDataSource, NewSlppPortDataSource, NewSlppVlanDataSource, NewSlppDataSource, NewSlppStateDataSource,
	} {
		var response datasource.SchemaResponse
		factory().Schema(ctx, datasource.SchemaRequest{}, &response)
		if diagnostics := response.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
			t.Fatal(diagnostics)
		}
		var check func(parent string, attributes map[string]datasourceschema.Attribute)
		check = func(parent string, attributes map[string]datasourceschema.Attribute) {
			for name, attribute := range attributes {
				if attribute.GetMarkdownDescription() == "" {
					t.Errorf("%s.%s has no description", parent, name)
				}
				switch typed := attribute.(type) {
				case datasourceschema.SingleNestedAttribute:
					check(name, typed.Attributes)
				case datasourceschema.ListNestedAttribute:
					check(name, typed.NestedObject.Attributes)
				}
			}
		}
		check(response.Schema.MarkdownDescription, response.Schema.Attributes)
	}
}

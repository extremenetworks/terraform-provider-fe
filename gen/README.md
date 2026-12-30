# Fabric Engine Provider Code & Documentation Generation

## Prerequisites

Install both HashiCorp code-generation tools:

```bash
go install github.com/hashicorp/terraform-plugin-codegen-openapi/cmd/tfplugingen-openapi@latest
go install github.com/hashicorp/terraform-plugin-codegen-framework/cmd/tfplugingen-framework@latest
```

### Tools:

tfplugingen-openapi module. (last used: v0.3.0)

tfplugingen-framework module. (last used: v0.4.1)

## 1. Establish the API Contract

Since this terraform project needs to work with VOSS versions v9.3.1 and beyond, keep a OpenApi yaml file inside this folder thats newer than v9.3.1.

The OpenAPI file is Extreme Networks' API specification and is not published with the provider: `.gitignore` keeps
`gen/*.yaml` and the `*_provider_spec.json` files made from it (step 3) out of the repository. Never commit them.

Before generating, record the resource/data-source names, paths and HTTP methods, identity/import format, response shapes, and delete semantics. 

## 2. Configure the OpenAPI Generator

Create or update `<use_case>_generator_config.yml`. Each entry selects API operations and defines the Terraform name; schema aliases can map API path parameters to Terraform attributes:

Example: 

```yaml
provider:
	name: fe

resources:
	ethernet_interface:
		create:
			path: /v0/configuration/ports/{port}
			method: PATCH
		read:
			path: /v0/configuration/ports/{port}
			method: GET
		update:
			path: /v0/configuration/ports/{port}
			method: PATCH
		schema:
			attributes:
				aliases:
					port: id

data_sources:
	ethernet_interface:
		read:
			path: /v0/configuration/ports/{port}
			method: GET
		schema:
			attributes:
				aliases:
					port: id
```


## 3. Generate the Provider Code Specification

`tfplugin-openapi` converts the OpenAPI yaml specification file plus the generator config file into an intermediate JSON provider code specification:

```bash
USE_CASE=ethernet

tfplugingen-openapi generate \
	--config "./${USE_CASE}_generator_config.yml" \
	--output "./${USE_CASE}_provider_spec.json" \
	./fabric-engine-openapi_9.4.1.yaml
```

Inspect warnings and verify that every selected resource/data source has a non-empty schema with the expected names, aliases, nested types, attribute modes, and validators.

### Unsupported `allOf` Schemas

If generation fails, skips an object, or emits an empty schema because of unsupported `allOf`, create a versioned modified input, leaving the original untouched:

```bash
cp fabric-engine-openapi_9.4.1.yaml fabric-engine-openapi_9.4.1_modified.yaml
```

In that copy, resolve local references and flatten only the compositions required by the selected operations, including nested array items. Merge properties and required lists while preserving constraints, descriptions, formats, enums, and other metadata. Do not silently resolve conflicting properties or change discriminator/polymorphic semantics. 

Validate the YAML, then rerun `tfplugin-openapi` with the modified file as its final argument. Keep the modified input next to the original, outside the repository like it, so regeneration can be repeated.

### Unsupported `anyOf` Schemas

#### SLPP: guardTimeout

`slpp_generator_config.yml` needs this edit in the modified input. `SlppPortSettings_guardTimeout` is an `anyOf` of two integer ranges (0, or 10-65535); `tfplugingen-openapi` reports `unsupported multi-type` and skips the attribute, which drops the `slpp_port` resource. Replace the component with a single integer:

```yaml
    SlppPortSettings_guardTimeout:
      maximum: 65535
      minimum: 0
      type: integer
      title: SlppPortSettings_guardTimeout
```

The generated validator then accepts 1-9, which the device rejects. Enforce "0 or 10-65535" in the handwritten `slpp_port` resource.

## 4. Generate Framework Schemas and Models

`tfplugin-framework` reads the exact JSON file produced and reviewed above and generates files which contain schemas for the objects defined in the generator config:

```bash
tfplugingen-framework generate all \
	--input "./${USE_CASE}_provider_spec.json" \
	--output ./internal/provider \
	--package provider_fe
```

Inspect the emitted `resource_<name>/` and `datasource_<name>/` packages. Copy only the packages for this use case into `../internal/provider/<use_case>/generated/`, preserving their generated headers. `make generate` then adds the Extreme Networks copyright header above the generator's `Code generated` line. Do not copy generated provider wiring over `../internal/provider/provider.go`. Apply and verify any remaining manual schema corrections after installation.

## 5. Scaffold Handwritten Behavior

Scaffolding creates the starting implementation structure; it is separate from schema/model generation. 

```bash
RESOURCE_NAME = ethernet_interface

tfplugingen-framework scaffold resource \
	--name ${RESOURCE_NAME} \
	--force \
	--output-dir internal/provider

DATASOURCE_NAME = ethernet_data_sources

tfplugingen-framework scaffold data-source \
	--name ${DATASOURCE_NAME} \
	--force \
	--output-dir internal/provider

```

Use `--force` only after verifying that the destination contains disposable output. Never rerun it over an existing permanent implementation. Repeat resource scaffolding for each new resource.

Move only the implementation scaffolds into `../internal/provider/<use_case>/` and adapt the Go package. Delegate `Schema` to the installed generated schema function.

Implement metadata, client configuration, CRUD/read operations, request/response conversion, diagnostics, and import where supported. Use the shared client, escape path identifiers, preserve explicit false/zero values, refresh state after writes, and implement the agreed delete semantics. Register each constructor manually in the permanent provider's `provider.go`.

## 6. Required Manual Changes

Reapply this checklist after every regeneration.


### CHANGES REQUIRED FOR FILES INSIDE "{use_case}/generated/"

#### Schema defaults: Delete the default values of the attributes in the schemas from the generated resource/data-source .go files, including nested attributes. Removing schema defaults prevents Terraform from automatically planning unwanted values.


Record any further required changes here so another developer can repeat them after regeneration. Include the affected file/attribute, exact edit, reason.

## Documentation generation

Update examples and regenerate provider documentation using the repository's documentation target (`make generate`). Review the resulting arguments, computed fields, names, and import instructions. Generation is complete only when schemas, resource and data-source scaffolds and applicable documentation are in place.

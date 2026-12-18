# Developer guide

How to work on this provider: the change workflow, the checks to run before pushing, the three kinds of tests, what a new
resource needs, and how to maintain the simulated device used by the acceptance tests.

## Workflow

1. Create a branch from `main`.
2. Make your change. Keep hand-written code out of `internal/provider/*/generated/`; those files come from
   `tfplugingen-framework` and are overwritten on regeneration (see `gen/README.md`).
3. Run the checks below.
4. Update `CHANGELOG.md` (FEATURES / ENHANCEMENTS / BUG FIXES) for user-visible changes, and run `make generate`: it
   regenerates the docs and the schema snapshot `schema/provider.json`, adds the copyright header to generated code,
   and rebuilds `THIRD_PARTY_LICENSES/` (licence texts of the modules compiled into the provider) after a dependency
   change.
5. Open a pull request. CI runs build, lint, unit tests and the acceptance tests, and fails if the examples are not
   formatted or if `make generate` changes any file (commit the regenerated docs).

Never commit device addresses, credentials, tokens or Terraform state.

## Checks before pushing

```bash
gofmt -s -l .          # must print nothing
golangci-lint run      # must report 0 issues
go vet ./...
go test -race ./...
TF_ACC=1 go test -race -run '^TestAcc' ./internal/...   # needs the terraform CLI
```

## Tests

| Kind | Where | Runs |
|---|---|---|
| Unit tests | `*_test.go` next to the code | `go test ./...`, in CI on every pull request |
| Acceptance tests against the simulated device | `*_acc_test.go` next to each resource, and `internal/acceptance_tests/` | with `TF_ACC=1`, in CI on every pull request and nightly |
| Lab tests against real switches | the separate lab test repository | by hand, against a lab device |

The acceptance tests run the terraform CLI against the provider and the simulated device in
`internal/acceptance_tests/fake_device`, so no switch is needed. Without `TF_ACC=1` they are skipped.

- The tests of one resource sit next to it, for example `internal/provider/lag/lag_resource_acc_test.go`. They are in the
  external test package (`package lag_test`), because they start the whole provider, which imports the resource package.
- `internal/acceptance_tests/` holds what they share (`acctest.ProtoV6ProviderFactories`, `acctest.PreCheck`,
  `acctest.ProviderConfig`, `acctest.CheckRequestCount`, `acctest.Example`) and the tests of the provider itself.

## Adding a resource

A new resource needs: schema, CRUD, import where the object has an ID, unit tests, a description (set
`MarkdownDescription` in its `Schema` method; `TestEverythingHasADescription` fails without one), and a docs page. Its
example goes in `examples/resources/fe_<name>/resource.tf`, with `import.sh` next to it when it supports import; data
sources use `examples/data-sources/fe_<name>/data-source.tf` and actions `examples/actions/fe_<name>/action.tf`. `make
generate` puts them on the docs page.

It also needs acceptance tests in `<name>_resource_acc_test.go` next to it: add its endpoints to the simulated device, taking each
behaviour from the OpenAPI specification or the Ansible collection, and cover create, update, import, drift and destroy.

## Changing or removing an attribute

`schema/provider.json` records every resource, data source, action and attribute: type, and whether it is required,
optional, computed or sensitive. `make generate` updates it, CI fails when it is out of date, and the `Schema` workflow
lists the changes that break existing configurations or state: a type or attribute removed or retyped, an attribute that
becomes required, read-only or sensitive, a new required attribute. The workflow fails on them unless the pull request has
the `breaking-change` label. A change that only forces replacement does not show in the schema; mention it in the pull
request.

Until the first release is published, nobody depends on the schema: change, rename or remove resources and attributes
in place, with no deprecation and no state compatibility, and add the `breaking-change` label.

From the first published release on, users must be able to upgrade one minor release at a time without editing their
configuration or state (proposed for TF-10, to be confirmed by the team):

- Never rename, remove or change the type of a resource, data source or attribute in a patch release.
- Deprecate first: set `DeprecationMessage`, naming the replacement, and list it in `CHANGELOG.md` under
  `DEPRECATIONS:`. Remove it at the earliest in the next minor release (before 1.0) or the next major release (after
  1.0), under `BREAKING CHANGES:`, with a test that state saved with it still loads.
- A change of type or meaning needs a state upgrade (schema `Version` and `UpgradeState`), with a test that loads state
  from the previous version.

## Simulated device

Keep the simulated device in step with real devices. When a lab test or a device shows behaviour that `internal/acceptance_tests/fake_device`
does not model, or models differently, update the simulated device in the same pull request as the provider fix, add a
comment that names the source (lab test, device and FE version, OpenAPI or Ansible reference), and add an acceptance test
that fails without the fix.

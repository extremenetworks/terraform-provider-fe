schema_version = 1

project {
  license        = "MPL-2.0"
  copyright_year = 2026
  copyright_holder = "Extreme Networks, Inc."

  header_ignore = [
    # internal catalog metadata (prose)
    "META.d/**/*.yaml",

    # examples used within documentation (prose)
    "examples/**",

    # GitHub issue template configuration
    ".github/ISSUE_TEMPLATE/*.yml",

    # golangci-lint tooling configuration
    ".golangci.yml",

    # GoReleaser tooling configuration
    ".goreleaser.yml",

    # licence texts of third-party modules, copied unchanged
    "THIRD_PARTY_LICENSES/**",
  ]
}

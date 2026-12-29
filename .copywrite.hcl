schema_version = 1

project {
  license        = "MPL-2.0"
  copyright_year = 2026
  # The leading "(c) " is deliberate. Source files carry the header
  # "Copyright (c) Extreme Networks, Inc." (no year). copywrite v0.25 and later
  # rewrites any header whose holder contains this value into
  # "Copyright <holder> <year>" and drops the "(c)". It parses the existing
  # header's holder without the "(c)", so "(c) Extreme Networks, Inc." never
  # matches and existing headers stay as they are. Headers that copywrite adds to
  # new files read "Copyright (c) Extreme Networks, Inc. <year>".
  copyright_holder = "(c) Extreme Networks, Inc."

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

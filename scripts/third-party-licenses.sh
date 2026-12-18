#!/usr/bin/env bash
# Copyright (c) Extreme Networks, Inc.
# SPDX-License-Identifier: MPL-2.0

# Rebuilds THIRD_PARTY_LICENSES/ from the modules compiled into the provider
# binary (test-only modules are not distributed, so they are not listed):
#   - THIRD_PARTY_LICENSES.csv: package, licence URL and licence type, from
#     go-licenses (pinned).
#   - <module path>/: the module's licence, notice and patent files, copied
#     unchanged from the module cache. No source code is copied: the modules
#     are unmodified, and their source is published at the listed URLs.
# `make generate` runs it, so CI fails when the folder is out of date.
set -euo pipefail

cd "$(dirname "$0")/.."

out=THIRD_PARTY_LICENSES
go_licenses=github.com/google/go-licenses/v2@v2.0.1

rm -rf "$out"
mkdir -p "$out"

main_module="$(go list -m)"

go run "$go_licenses" report --ignore "$main_module" . 2>/dev/null | LC_ALL=C sort >"$out/THIRD_PARTY_LICENSES.csv"
go list -deps -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' . | LC_ALL=C sort -u |
	while read -r path dir; do
		[ "$path" = "$main_module" ] && continue
		copied=0
		for f in "$dir"/*; do
			[ -f "$f" ] || continue
			case "$(basename "$f" | tr '[:lower:]' '[:upper:]')" in
			LICENSE* | LICENCE* | COPYING* | NOTICE* | PATENTS*)
				mkdir -p "$out/$path"
				cp "$f" "$out/$path/"
				chmod 0644 "$out/$path/$(basename "$f")"
				copied=1
				;;
			esac
		done
		if [ "$copied" = 0 ]; then
			echo "no licence file found for $path in $dir" >&2
			exit 1
		fi
		if ! grep -q "^$path[/,]" "$out/THIRD_PARTY_LICENSES.csv"; then
			echo "$path is compiled into the provider but missing from the go-licenses report" >&2
			exit 1
		fi
	done

#!/usr/bin/env bash
# Copyright (c) Extreme Networks, Inc.
# SPDX-License-Identifier: MPL-2.0

# Adds the Extreme Networks copyright header to the files tfplugingen-framework
# generates (internal/provider/*/generated/). copywrite skips files marked
# "Code generated ... DO NOT EDIT.", and regeneration drops the header, so
# `make generate` runs this after each regeneration. Files that already have
# the header are left unchanged.
set -euo pipefail

cd "$(dirname "$0")/.."

header='// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0
'

find internal/provider -path '*/generated/*' -name '*.go' -print0 |
	while IFS= read -r -d '' f; do
		if [ "$(head -n 1 "$f")" != '// Copyright (c) Extreme Networks, Inc.' ]; then
			{ printf '%s\n' "$header"; cat "$f"; } >"$f.tmp"
			mv "$f.tmp" "$f"
		fi
	done

#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Helpers to download files, for the scripts that source this one.

case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "unsupported architecture" >&2; exit 1 ;;
esac

# download <url> <file> [name in the checksum file] [checksum url]: checks it against the published checksum.
download() {
  curl -fsSL --retry 5 -o "$2" "$1"
  local sums
  sums="$(curl -fsSL --retry 5 "${4:-$1.sha256}")"
  # The file has either only the checksum or lines with names.
  awk -v name="${3:-}" -v file="$2" \
    '{n = $2; sub(/^\*/, "", n)} NF == 1 || n == name {print $1 "  " file; exit}' <<<"${sums}" |
    sha256sum --check --strict --quiet -
}

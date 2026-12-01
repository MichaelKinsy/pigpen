#!/bin/sh
# Installs the official SBCL 2.6.9 linux/x86-64 binary, the way release.yml and ci.yml both need it for the Lisp Piglet pig-autolith
# (PiG builds the Lisp image into the Binary and does not bundle SBCL). The archive's SHA-256 is pinned here: it is the one of the file
# downloaded on 2026-11-05 (the release signature is not verified). Nothing floating: no distribution package, no `latest`.
#
#   sh scripts/install-sbcl-linux.sh <install-root>      prints PIG_SBCL and SBCL_HOME lines to append to $GITHUB_ENV
set -eu
root=${1:?usage: install-sbcl-linux.sh <install-root>}
version=2.6.9
sha=39fac28407405841003e4c2abfbe0d96abd93b7701e8b61cdd35e713943b46d6
archive=sbcl-$version-x86-64-linux-binary.tar.bz2
[ "$(uname -s)-$(uname -m)" = Linux-x86_64 ] || { echo "install-sbcl-linux.sh: needs Linux on x86-64" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL --retry 3 -o "$work/$archive" "https://downloads.sourceforge.net/project/sbcl/sbcl/$version/$archive"
echo "$sha  $work/$archive" | sha256sum -c - >&2
tar -C "$work" -xjf "$work/$archive"
(cd "$work/sbcl-$version-x86-64-linux" && INSTALL_ROOT="$root" sh install.sh >&2)
"$root/bin/sbcl" --version >&2
echo "PIG_SBCL=$root/bin/sbcl"
echo "SBCL_HOME=$root/lib/sbcl"

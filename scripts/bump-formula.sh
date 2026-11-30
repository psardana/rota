#!/bin/sh
# After a release is published, point the Homebrew formula at it:
#   scripts/bump-formula.sh v0.2.0
# Then commit Formula/rota.rb.
set -eu
tag="${1:?use: scripts/bump-formula.sh vX.Y.Z}"
case "$tag" in v*) ;; *) tag="v$tag" ;; esac
url="https://github.com/psardana/rota/archive/refs/tags/$tag.tar.gz"
sha=$(curl -fsSL "$url" | shasum -a 256 | cut -d' ' -f1)
f="$(dirname "$0")/../Formula/rota.rb"
# Drop an older url/sha256 pair, then add the new one after the license line.
sed -i.bak -e '/^  url "/d' -e '/^  sha256 "/d' "$f"
sed -i.bak -e "s|^  license \"MIT\"|  url \"$url\"\\
  sha256 \"$sha\"\\
  license \"MIT\"|" "$f"
rm -f "$f.bak"
echo "Formula/rota.rb now installs $tag ($sha)."

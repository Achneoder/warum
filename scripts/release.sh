#!/usr/bin/env bash
# Builds the release archives of warum for one version into a directory.
#
#   scripts/release.sh v0.1.0 dist
#
# The version must be vMAJOR.MINOR.PATCH, have a section in CHANGELOG.md and
# match the VS Code extension's version. Archives are reproducible: the same
# tagged commit and Go version give the same bytes (Go writes the version
# from the tag into the binary, so a rebuild needs the tag in the clone).
set -euo pipefail

version=${1:?usage: scripts/release.sh vX.Y.Z outdir}
out=${2:?usage: scripts/release.sh vX.Y.Z outdir}
cd "$(dirname "$0")/.."

if [[ ! $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "release: $version is not vMAJOR.MINOR.PATCH" >&2
  exit 1
fi
plain=${version#v}
if ! grep -q "^## \[$plain\]" CHANGELOG.md; then
  echo "release: CHANGELOG.md has no section for $plain" >&2
  exit 1
fi
ext=$(sed -n 's/^  "version": "\(.*\)",$/\1/p' editors/vscode/package.json)
if [[ $ext != "$plain" ]]; then
  echo "release: the VS Code extension is version $ext, not $plain" >&2
  exit 1
fi

# Every file gets the commit's time, so archives do not depend on when or
# where they were built.
epoch=$(git log -1 --format=%ct)
export SOURCE_DATE_EPOCH=$epoch
export CGO_ENABLED=0 GOFLAGS=-trimpath TZ=UTC

mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${target%/*} arch=${target#*/}
  name=warum_${plain}_${os}_${arch}
  dir=$work/$name
  mkdir -p "$dir"
  bin=warum
  [[ $os == windows ]] && bin=warum.exe
  GOOS=$os GOARCH=$arch go build -ldflags "-s -w -buildid= -X main.version=$version" -o "$dir/$bin" ./cmd/warum
  cp LICENSE README.md CHANGELOG.md "$dir/"
  # Modes and times are set, so that neither the builder's umask nor the
  # build time reaches the archive.
  chmod 0755 "$dir" "$dir/$bin"
  chmod 0644 "$dir/LICENSE" "$dir/README.md" "$dir/CHANGELOG.md"
  find "$dir" -exec touch -h -d "@$epoch" {} +
  if [[ $os == windows ]]; then
    (cd "$work" && find "$name" -print | LC_ALL=C sort | zip -q -X -D -@ "$name.zip")
    mv "$work/$name.zip" "$out/"
  else
    tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" \
      -C "$work" -cf - "$name" | gzip -n -9 >"$out/$name.tar.gz"
  fi
done

# The release notes are the version's section of the changelog.
awk -v v="$plain" '
  $0 ~ "^## \\[" v "\\]" { on = 1; next }
  on && /^## / { exit }
  on && /^\[[^]]+\]: / { next }
  on { print }
' CHANGELOG.md | sed -e '/./,$!d' >"$out/notes.md"

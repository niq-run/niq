#!/usr/bin/env bash
# Generate and publish the ACP npm packages from a goreleaser dist/ directory.
#
# Usage: ./app/publish/npm-acp/publish-npm-acp.sh <version> <dist-dir> [--dry-run]
#
# Layout produced (separate from the CLI's dist/npm so the two do not clobber
# each other):
#   <dist>/npm-acp/@niq.run/niq-acp-<os>-<arch>/   platform subpackages
#   <dist>/npm-acp/niq-acp/                        main package (@niq.run/niq-acp)
#
# goreleaser archives are named niq-acp_<os>_<arch>.tar.gz.

set -euo pipefail

VERSION="${1:?usage: publish-npm-acp.sh <version> <dist-dir> [--dry-run]}"
DIST="${2:?usage: publish-npm-acp.sh <version> <dist-dir> [--dry-run]}"
DRY_RUN="${3:-}"

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
NPM_DIR="${ROOT}/app/publish/npm-acp"
OUT="${DIST}/npm-acp"

os_map() {
  case "$1" in
    darwin) echo darwin ;;
    linux)  echo linux ;;
    windows) echo win32 ;;
    *) echo "" ;;
  esac
}
arch_map() {
  case "$1" in
    amd64) echo x64 ;;
    arm64) echo arm64 ;;
    *) echo "" ;;
  esac
}

rm -rf "${OUT}"
mkdir -p "${OUT}"

# 1. Platform subpackages from goreleaser archives.
for archive in "${DIST}"/niq-acp_*_*.tar.gz "${DIST}"/niq-acp_*_*.zip; do
  [ -e "$archive" ] || continue
  base="$(basename "$archive")"
  # niq-acp_darwin_arm64.tar.gz -> goos=darwin goarch=arm64
  goos="$(echo "$base" | cut -d_ -f2)"
  goarch="$(echo "$base" | cut -d_ -f3)"
  goarch="${goarch%%.*}"
  nos="$(os_map "$goos")"
  narch="$(arch_map "$goarch")"
  if [ -z "$nos" ] || [ -z "$narch" ]; then
    echo "skip unsupported: $base"
    continue
  fi

  pkgdir="${OUT}/@niq.run/niq-acp-${nos}-${narch}"
  mkdir -p "${pkgdir}/bin"
  if [[ "$base" == *.zip ]]; then
    unzip -j -o "$archive" 'niq-acp.exe' -d "${pkgdir}/bin/" >/dev/null
  else
    tar -xzf "$archive" -C "${pkgdir}/bin/" niq-acp
  fi

  cat > "${pkgdir}/package.json" <<EOF
{
  "name": "@niq.run/niq-acp-${nos}-${narch}",
  "version": "${VERSION}",
  "description": "niq-acp binary for ${nos}-${narch}",
  "license": "MIT",
  "os": ["${nos}"],
  "cpu": ["${narch}"],
  "files": ["bin/"]
}
EOF
done

# 2. Main package: copy npm-acp/ and stamp version + matching optionalDeps.
mkdir -p "${OUT}/niq-acp/bin"
cp "${NPM_DIR}/bin/"* "${OUT}/niq-acp/bin/"
cp "${NPM_DIR}/README.md" "${OUT}/niq-acp/README.md"
cp "${ROOT}/LICENSE" "${OUT}/niq-acp/LICENSE"

node - "${VERSION}" "${OUT}" "${ROOT}" <<'EOF'
const [version, out, root] = process.argv.slice(2);
const fs = require('fs');
const pkg = JSON.parse(fs.readFileSync(`${root}/app/publish/npm-acp/package.json`, 'utf8'));
pkg.version = version;
for (const dep of Object.keys(pkg.optionalDependencies || {})) {
  pkg.optionalDependencies[dep] = version;
}
fs.writeFileSync(`${out}/niq-acp/package.json`, JSON.stringify(pkg, null, 2) + '\n');
EOF

echo "Generated ACP npm packages under ${OUT}:"
find "${OUT}" -name package.json -maxdepth 3

if [ "$DRY_RUN" = "--dry-run" ]; then
  echo "(dry run, not publishing)"
  exit 0
fi

REGISTRY="https://registry.npmjs.org"

published() {
  npm view "$1" version --registry="$REGISTRY" >/dev/null 2>&1
}

for pkgjson in "${OUT}"/@niq.run/*/package.json "${OUT}"/niq-acp/package.json; do
  dir="$(dirname "$pkgjson")"
  name="$(cd "$dir" && node -p "JSON.parse(require('fs').readFileSync('package.json','utf8')).name")"
  ver="$(cd "$dir" && node -p "JSON.parse(require('fs').readFileSync('package.json','utf8')).version")"
  if published "${name}@${ver}"; then
    echo "skip ${name}@${ver} (already published)"
    continue
  fi
  echo "publishing ${name}@${ver}"
  (cd "$dir" && npm publish --access public --registry="$REGISTRY")
done

echo "done."

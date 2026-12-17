#!/usr/bin/env bash
# The upgrade test (design §7, sister contract §7.1): the latest released image
# writes real data (passkey, OAuth grant) into a temp /data, then this tree's
# build must keep all of it working, and must refuse data from a newer format.
# The old release is resolved at run time on purpose (newest v* release, then
# pinned by digest for the run), so it always tests upgrading from what users
# currently run. Needs Docker and gh (GH_TOKEN in CI). UPGRADE_FROM=<tag> pins the old release.
set -euo pipefail
cd "$(dirname "$0")/.."
tag=${UPGRADE_FROM:-$(gh release list --exclude-drafts --limit 20 --json tagName -q '[.[].tagName | select(startswith("v"))][0]')}
# Releases before 2.0 were published under the project's old name (D22).
case "$tag" in v1.*) repo=ghcr.io/corytron/sonarr-remote-mcp ;; *) repo=ghcr.io/corytron/arr-remote-mcp ;; esac
if [ -z "$tag" ]; then echo "== upgrade test: no v* release yet, nothing to upgrade from (skipped)"; exit 0; fi
if [ ! -d test/upgrade ]; then echo "test/upgrade is missing: write the upgrade test before the second release"; exit 1; fi
digest=$(docker buildx imagetools inspect "$repo:$tag" --format '{{json .Manifest.Digest}}' | tr -d '"')
old="$repo@$digest"
echo "== upgrade test: from $tag ($old) to this tree"
docker pull -q "$old" >/dev/null
mkdir -p build; work=$(mktemp -d "$PWD/build/upgrade.XXXXXX"); trap 'rm -rf "$work"' EXIT
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=upgrade-test" -o "$work/new" ./cmd/arr-remote-mcp
UPGRADE_OLD_IMAGE="$old" UPGRADE_OLD_TAG="$tag" UPGRADE_NEW_BINARY="$work/new" \
  go test -count=1 -tags upgrade -timeout 5m -v ./test/upgrade

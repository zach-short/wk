#!/bin/sh
# Release origin's main and install it on this Mac: gates, tag, scripts/release.sh, brew upgrade.
# It stops at the first failure. After a failure that follows the tag, run it again with the same
# version.
#
# usage: scripts/publish.sh <version without v>
set -eu

v=${1:?usage: scripts/publish.sh <version without v>}
tag="v$v"
cd "$(git rev-parse --show-toplevel)"
export GOTOOLCHAIN=local
export HOMEBREW_NO_INSTALL_CLEANUP=1

stop() { echo "publish: $1" >&2; exit 1; }

git fetch --quiet --tags origin
[ "$(git branch --show-current)" = main ] || stop "check out main first"
[ -z "$(git status --porcelain)" ] || stop "the checkout has uncommitted changes"
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || stop "main and origin/main differ"
if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
	[ "$(git rev-parse "$tag^{commit}")" = "$(git rev-parse HEAD)" ] || stop "$tag is on another commit"
fi

unformatted=$(gofmt -l cmd internal)
[ -z "$unformatted" ] || stop "gofmt: $unformatted"
logs=$(mktemp -d)
go vet ./... >"$logs/vet" 2>&1 &
vet=$!
go test -race -count=1 ./... >"$logs/test" 2>&1 &
tests=$!
golangci-lint run ./... >"$logs/lint" 2>&1 &
lint=$!
failed=
wait "$vet" || failed="$failed vet"
wait "$tests" || failed="$failed test"
wait "$lint" || failed="$failed lint"
cat "$logs/vet" "$logs/test" "$logs/lint"
rm -rf "$logs"
[ -z "$failed" ] || stop "failed:$failed"

git rev-parse -q --verify "refs/tags/$tag" >/dev/null || git tag -a "$tag" -m "wk $tag"
git push --quiet origin "$tag"
scripts/release.sh "$v"

brew update --quiet
brew upgrade zach-short/tap/wk
installed=$(/opt/homebrew/opt/wk/bin/wk version)
[ "$installed" = "wk $v" ] || stop "installed version is '$installed', expected 'wk $v'"
echo "publish: $tag is released and installed"

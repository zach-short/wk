#!/bin/sh
# Release a pushed tag from the owner's Mac: build both darwin binaries from the tag, sign them
# with the Developer ID certificate, publish the release and write the formula to
# zach-short/homebrew-tap. It runs here and not in CI so that the private key stays in this
# Mac's keychain. It runs no gate; run the gates in CLAUDE.md before the tag.
#
# usage: scripts/release.sh <version without v>
set -eu

v=${1:?usage: scripts/release.sh <version without v>}
tag="v$v"
identity="Developer ID Application: Zach Short (X9V4L6HR2R)"
root=$(git rev-parse --show-toplevel)

git -C "$root" ls-remote --exit-code --tags origin "refs/tags/$tag" >/dev/null ||
	{ echo "release: $tag is not on origin; tag and push it first" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/src" "$tmp/out"
git -C "$root" archive "$tag" | tar -x -C "$tmp/src"

for a in arm64 amd64; do
	mkdir "$tmp/$a"
	(cd "$tmp/src" && CGO_ENABLED=0 GOOS=darwin GOARCH="$a" GOTOOLCHAIN=local go build -trimpath \
		-ldflags "-s -w -X main.version=$v" -o "$tmp/$a/wk" ./cmd/wk)
	codesign --force --timestamp --identifier com.github.zach-short.wk -s "$identity" "$tmp/$a/wk"
	codesign --verify --strict "$tmp/$a/wk"
	tar -czf "$tmp/out/wk_${v}_darwin_$a.tar.gz" -C "$tmp/$a" wk
done
(cd "$tmp/out" && shasum -a 256 wk_*.tar.gz >checksums.txt)

gh release create "$tag" --repo zach-short/wk --verify-tag --title "wk $tag" --generate-notes \
	"$tmp"/out/wk_*.tar.gz "$tmp/out/checksums.txt"

arm=$(shasum -a 256 "$tmp/out/wk_${v}_darwin_arm64.tar.gz" | cut -d' ' -f1)
amd=$(shasum -a 256 "$tmp/out/wk_${v}_darwin_amd64.tar.gz" | cut -d' ' -f1)
base="https://github.com/zach-short/wk/releases/download/$tag"
gh repo clone zach-short/homebrew-tap "$tmp/tap"
cat >"$tmp/tap/Formula/wk.rb" <<RUBY
class Wk < Formula
  desc "Warm git worktrees for parallel agents, and cleanup of finished ones"
  homepage "https://github.com/zach-short/wk"
  version "$v"

  depends_on :macos

  on_arm do
    url "$base/wk_${v}_darwin_arm64.tar.gz"
    sha256 "$arm"
  end
  on_intel do
    url "$base/wk_${v}_darwin_amd64.tar.gz"
    sha256 "$amd"
  end

  def install
    bin.install "wk"
  end

  test do
    assert_match "wk #{version}", shell_output("#{bin}/wk version")
  end
end
RUBY
git -C "$tmp/tap" commit -am "wk $v"
git -C "$tmp/tap" push

#!/bin/sh
# Release a pushed tag from the owner's Mac: build both darwin binaries from the tag, sign them
# with the Developer ID certificate, publish the release and write the formula to
# zach-short/homebrew-tap. It runs here and not in CI so that the private key stays in this
# Mac's keychain. It runs no gate; run the gates in CLAUDE.md before the tag.
# Run it again with the same version after a failure: a published release is never built or
# uploaded again, and the formula gets the hashes of the published archives.
#
# usage: scripts/release.sh <version without v>
set -eu

v=${1:?usage: scripts/release.sh <version without v>}
tag="v$v"
identity="Developer ID Application: Zach Short (X9V4L6HR2R)"
root=$(git rev-parse --show-toplevel)

arm_archive="wk_${v}_darwin_arm64.tar.gz"
amd_archive="wk_${v}_darwin_amd64.tar.gz"

stop() { echo "release: $1" >&2; exit 1; }

sha256() { shasum -a 256 "$tmp/out/$1" | cut -d' ' -f1; }

build_and_publish() {
	mkdir "$tmp/src"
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
}

download_published() {
	[ "$(head -n 1 "$tmp/release")" = false ] ||
		stop "the release $tag is a draft; nothing was changed"
	for file in "$arm_archive" "$amd_archive" checksums.txt; do
		grep -qxF "$file" "$tmp/release" ||
			stop "the release $tag has no $file; nothing was changed"
	done
	gh release download "$tag" --repo zach-short/wk --dir "$tmp/out" \
		--pattern "$arm_archive" --pattern "$amd_archive" --pattern checksums.txt
	for file in "$arm_archive" "$amd_archive"; do
		listed=$(awk -v file="$file" '$2 == file { print $1 }' "$tmp/out/checksums.txt")
		actual=$(sha256 "$file")
		[ -n "$actual" ] && [ "$actual" = "$listed" ] ||
			stop "$file of the release $tag does not match checksums.txt; nothing was changed"
	done
}

git -C "$root" ls-remote --exit-code --tags origin "refs/tags/$tag" >/dev/null ||
	stop "$tag is not on origin; tag and push it first"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$tmp/out"

if lookup_error=$(gh release view "$tag" --repo zach-short/wk --json isDraft,assets \
	--jq '.isDraft, .assets[].name' 2>&1 >"$tmp/release"); then
	download_published
elif [ "$lookup_error" = "release not found" ]; then
	build_and_publish
else
	stop "cannot look up the release $tag: $lookup_error"
fi

arm=$(sha256 "$arm_archive")
amd=$(sha256 "$amd_archive")
base="https://github.com/zach-short/wk/releases/download/$tag"
gh repo clone zach-short/homebrew-tap "$tmp/tap"
cat >"$tmp/wk.rb" <<RUBY
class Wk < Formula
  desc "Warm git worktrees for parallel agents, and cleanup of finished ones"
  homepage "https://github.com/zach-short/wk"
  version "$v"

  depends_on :macos

  on_arm do
    url "$base/$arm_archive"
    sha256 "$arm"
  end
  on_intel do
    url "$base/$amd_archive"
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
if cmp -s "$tmp/wk.rb" "$tmp/tap/Formula/wk.rb"; then
	echo "release: the formula in zach-short/homebrew-tap already has wk $v"
	exit 0
fi
cat "$tmp/wk.rb" >"$tmp/tap/Formula/wk.rb"
git -C "$tmp/tap" commit -am "wk $v"
git -C "$tmp/tap" push ||
	stop "the formula was not pushed; run this again with the same version"

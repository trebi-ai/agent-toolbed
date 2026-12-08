#!/bin/sh
# Installs the agent-toolbed binary from a GitHub release.
#   AGENT_TOOLBED_VERSION      a tag such as v0.1.0 (default: the newest release)
#   AGENT_TOOLBED_INSTALL_DIR  the target folder (default: ~/.local/bin)
set -eu

repo="trebi-ai/agent-toolbed"
dir="${AGENT_TOOLBED_INSTALL_DIR:-$HOME/.local/bin}"

fail() {
	echo "agent-toolbed install: $*" >&2
	exit 1
}

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) fail "no build for $(uname -s); use go install github.com/$repo/cmd/agent-toolbed@latest" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "no build for $(uname -m)" ;;
esac

if command -v curl >/dev/null 2>&1; then
	get() { curl -fsSL "$1" -o "$2"; }
	final() { curl -fsSLI -o /dev/null -w '%{url_effective}' "$1"; }
elif command -v wget >/dev/null 2>&1; then
	get() { wget -qO "$2" "$1"; }
	final() { wget -S --spider "$1" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tail -n 1; }
else
	fail "curl or wget is necessary"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sum() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sum() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	fail "sha256sum or shasum is necessary"
fi

tag="${AGENT_TOOLBED_VERSION:-}"
if [ -z "$tag" ]; then
	tag="$(final "https://github.com/$repo/releases/latest" | tr -d '\r')"
	tag="${tag##*/}"
	case "$tag" in v*) ;; *) fail "cannot find the newest release" ;; esac
fi
case "$tag" in v*) ;; *) tag="v$tag" ;; esac

asset="agent-toolbed_${tag#v}_${os}_${arch}.tar.gz"
base="https://github.com/$repo/releases/download/$tag"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Download $asset"
get "$base/$asset" "$tmp/$asset" || fail "cannot download $base/$asset"
get "$base/SHA256SUMS" "$tmp/SHA256SUMS" || fail "cannot download $base/SHA256SUMS"

want="$(awk -v f="$asset" '$2 == f {print $1}' "$tmp/SHA256SUMS")"
[ -n "$want" ] || fail "SHA256SUMS has no line for $asset"
[ "$(sum "$tmp/$asset")" = "$want" ] || fail "the sha256 of $asset is not correct"

tar -xzf "$tmp/$asset" -C "$tmp" agent-toolbed
mkdir -p "$dir"
mv -f "$tmp/agent-toolbed" "$dir/agent-toolbed"
chmod 0755 "$dir/agent-toolbed"

echo "Installed $tag in $dir/agent-toolbed"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "Add $dir to your PATH." ;;
esac
echo "Next: agent-toolbed setup"

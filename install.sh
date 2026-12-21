#!/usr/bin/env bash
# Build pcx and install it to ~/.local/bin.
# Override with PREFIX=/usr/local or BINDIR=/custom/bin.
set -euo pipefail

root="$(cd "$(dirname "$0")" && pwd)"
bindir="${BINDIR:-${PREFIX:-$HOME/.local}/bin}"
out="$root/pcx"

if ! command -v go >/dev/null; then
	echo "go is required to build pcx" >&2
	exit 1
fi

echo "building $out"
(cd "$root" && go build -o "$out" .)

mkdir -p "$bindir"
# Never overwrite an executable in place. macOS caches code-signing data by
# file identity, and in-place updates can cause the new binary to be killed.
# Stage in the destination directory so the final rename is atomic.
staged="$(mktemp "$bindir/.pcx-install.XXXXXX")"
trap 'rm -f "$staged"' EXIT
cp "$out" "$staged"
chmod 755 "$staged"

# A repository downloaded through a browser can carry Gatekeeper's quarantine
# attribute. It may be copied onto this locally built binary, making macOS
# report that Apple cannot verify it. Removing it here is limited to the
# executable we just compiled from this checkout.
if [[ "$(uname -s)" == "Darwin" ]] && command -v xattr >/dev/null 2>&1; then
	if xattr -p com.apple.quarantine "$staged" >/dev/null 2>&1; then
		echo "removing macOS quarantine from locally built pcx"
		if ! xattr -d com.apple.quarantine "$staged"; then
			cat >&2 <<EOF
warning: macOS quarantine could not be removed.
Run:
  xattr -d com.apple.quarantine "$bindir/pcx"

Or try pcx once, then allow it under:
  System Settings > Privacy & Security > Open Anyway
EOF
		fi
	fi
fi

mv -f "$staged" "$bindir/pcx"

echo "installed $bindir/pcx"

if ! command -v herdr >/dev/null && ! command -v tmux >/dev/null && ! command -v rex >/dev/null; then
	echo "warning: install Herdr, tmux, or Rex to open live output views" >&2
fi

case ":$PATH:" in
*"$bindir"*) ;;
*) echo "warning: $bindir is not on PATH" >&2 ;;
esac

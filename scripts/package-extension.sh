#!/usr/bin/env bash
set -euo pipefail

# Packages extension/ into store-ready ZIP archives for:
#   1. Chrome Web Store (Chrome, Edge, Brave, Opera, Vivaldi)
#   2. Firefox Add-ons (AMO)
#
# Automatically narrows host_permissions (drops localhost & wildcard https://*/*)
# and injects the production backend URL into the packaged extension.
#
# Usage:
#   ./scripts/package-extension.sh https://twojadomena.pl

if [[ $# -lt 1 ]]; then
  echo "Użycie: $0 <PUBLIC_URL>   (np. $0 https://godriving.pl)" >&2
  exit 1
fi

PUBLIC_URL="${1%/}"
if [[ ! "$PUBLIC_URL" =~ ^https://[a-zA-Z0-9.-]+(:[0-9]+)?$ ]]; then
  echo "Błąd: PUBLIC_URL musi zaczynać się od https:// (np. https://godriving.pl), otrzymano: $PUBLIC_URL" >&2
  exit 1
fi

DOMAIN="$(echo "$PUBLIC_URL" | sed -E 's#^https://([^/:]+).*#\1#')"
ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
EXT_SRC="$ROOT_DIR/extension"
DIST_DIR="$ROOT_DIR/dist"
mkdir -p "$DIST_DIR"

VERSION="$(python3 -c "import json; print(json.load(open('$EXT_SRC/manifest.json'))['version'])")"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

build_target() {
  local target="$1"
  local stage="$TMP_DIR/$target"
  cp -R "$EXT_SRC" "$stage"

  # 1. Patch default serverUrl in background.js, popup.js, popup.html
  python3 - "$stage" "$PUBLIC_URL" "$DOMAIN" "$target" <<'PY'
import json, pathlib, sys

stage = pathlib.Path(sys.argv[1])
public_url = sys.argv[2]
domain = sys.argv[3]
target = sys.argv[4]

for rel in ("background.js", "popup.js", "popup.html"):
    p = stage / rel
    text = p.read_text(encoding="utf-8")
    text = text.replace("http://localhost:8080", public_url)
    p.write_text(text, encoding="utf-8")

manifest_path = stage / "manifest.json"
m = json.loads(manifest_path.read_text(encoding="utf-8"))

# Strict store-compliant host_permissions (no localhost, no https://*/* wildcard)
m["host_permissions"] = [
    "https://info-kierowca.pl/*",
    f"{public_url}/*",
]
m["homepage_url"] = public_url

if target == "chrome":
    m.pop("browser_specific_settings", None)
    m["background"] = {
        "service_worker": "background.js",
        "type": "module",
    }
elif target == "firefox":
    # Firefox MV3 AMO prefers background.scripts for broad Firefox support
    m["background"] = {
        "scripts": ["background.js"],
        "type": "module",
    }
    m["browser_specific_settings"] = {
        "gecko": {
            "id": f"godriving@{domain}",
            "strict_min_version": "115.0",
            "data_collection_permissions": {
                "required": ["none"],
            },
        }
    }

manifest_path.write_text(json.dumps(m, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
PY

  local out_zip="$DIST_DIR/godriving-extension-${target}-v${VERSION}.zip"
  rm -f "$out_zip"
  (cd "$stage" && zip -rq "$out_zip" .)
  echo "✓ Zbudowano: $out_zip"
}

build_target chrome
build_target firefox

echo ""
echo "Gotowe paczki pod domenę $PUBLIC_URL:"
echo "  - Chrome Web Store: $DIST_DIR/godriving-extension-chrome-v${VERSION}.zip"
echo "  - Firefox AMO:      $DIST_DIR/godriving-extension-firefox-v${VERSION}.zip"
echo "  - Polityka prywatności do podania w formularzu sklepu: ${PUBLIC_URL}/privacy"

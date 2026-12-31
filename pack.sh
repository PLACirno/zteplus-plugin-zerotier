#!/usr/bin/env bash
# Build the controller and pack a ZTEPlus .rpkg (unsigned, local import).
#
# Requirements: Go >= 1.24, Python >= 3.9, gzip, tar (Git Bash works).
# Optional:    curl (only used to fetch the ZeroTier binary if missing).
#
# Usage:
#   ./pack.sh [output.rpkg]
#   GO_BIN=/path/to/go ./pack.sh
#   SKIP_TESTS=1 ./pack.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT="${1:-$ROOT/dist/zteplus-plugin-zerotier-arm64.rpkg}"
GO_BIN="${GO_BIN:-go}"

PY="${PYTHON:-}"
if [ -z "$PY" ]; then
  for c in python3 python; do
    if command -v "$c" >/dev/null 2>&1; then PY="$c"; break; fi
  done
fi
if [ -z "$PY" ]; then
  echo "error: python3 not found (set PYTHON=...)" >&2
  exit 1
fi

sha256_file() {
  "$PY" -c 'import hashlib,sys;print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$1"
}

echo "[1/5] test & build controller (linux/arm64)"
if [ "${SKIP_TESTS:-0}" != "1" ]; then
  (cd "$ROOT" && "$GO_BIN" vet ./... && "$GO_BIN" test ./...)
fi
(cd "$ROOT" && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 "$GO_BIN" build -trimpath -ldflags "-s -w" -o "$ROOT/bin/zteplus-zerotier" ./cmd/zerotier-ui)
chmod 0755 "$ROOT/bin/zteplus-zerotier" 2>/dev/null || true

echo "[2/5] check ZeroTier kernel binary"
ZT="$ROOT/bin/zerotier-one"
if [ ! -f "$ZT" ]; then
  echo "  downloading ZeroTier One 1.4.6 static aarch64 ..."
  tmp="$(mktemp -d)"
  URL="https://download.zerotier.com/RELEASES/1.4.6/dist/static-binaries/zerotier-one.aarch64.gz"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 "$URL" -o "$tmp/zt.gz"
  else
    "$PY" -c 'import sys,urllib.request;urllib.request.urlretrieve(sys.argv[1],sys.argv[2])' "$URL" "$tmp/zt.gz"
  fi
  gzip -dc "$tmp/zt.gz" > "$ZT"
  rm -rf "$tmp"
  chmod 0755 "$ZT" 2>/dev/null || true
fi
WANT="$(tr -d ' \r\n' < "$ROOT/tools/zerotier-one.sha256")"
GOT="$(sha256_file "$ZT")"
if [ "$WANT" != "$GOT" ]; then
  echo "error: zerotier-one sha256 mismatch" >&2
  echo "  want $WANT" >&2
  echo "  got  $GOT" >&2
  exit 1
fi
echo "  ok sha256=$GOT"

echo "[3/5] stage package files"
STAGE="$ROOT/build/pkg"
rm -rf "$STAGE"
mkdir -p "$STAGE/bin" "$STAGE/scripts"
cp "$ROOT/manifest.json" "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_LICENSES.txt" "$STAGE/"
cp "$ROOT/bin/run.sh" "$ROOT/bin/zteplus-zerotier" "$ROOT/bin/zerotier-one" "$STAGE/bin/"
cp "$ROOT"/scripts/*.sh "$STAGE/scripts/"

echo "[4/5] pack $OUT"
"$PY" - "$ROOT" "$STAGE" "$OUT" <<'PY'
import gzip, io, os, sys, tarfile

root, stage, out = sys.argv[1], sys.argv[2], sys.argv[3]
files = []
for base, dirs, names in os.walk(stage):
    dirs.sort()
    names.sort()
    for n in names:
        p = os.path.join(base, n)
        rel = os.path.relpath(p, stage).replace(os.sep, "/")
        files.append((rel, p))
files.sort()

MTIME = 1767139200  # fixed timestamp for reproducible archives
EXEC = {"bin/run.sh", "bin/zteplus-zerotier", "bin/zerotier-one"}

def mode_for(rel):
    if rel in EXEC:
        return 0o755
    if rel.startswith("scripts/") and rel.endswith(".sh"):
        return 0o755
    return 0o644

buf = io.BytesIO()
with tarfile.open(fileobj=buf, mode="w", format=tarfile.USTAR_FORMAT) as tf:
    for rel, p in files:
        ti = tf.gettarinfo(p, arcname=rel)
        ti.uid = ti.gid = 0
        ti.uname = ti.gname = ""
        ti.mtime = MTIME
        ti.mode = mode_for(rel)
        with open(p, "rb") as f:
            tf.addfile(ti, f)
data = gzip.compress(buf.getvalue(), compresslevel=9, mtime=0)
outdir = os.path.dirname(os.path.abspath(out))
os.makedirs(outdir, exist_ok=True)
with open(out, "wb") as f:
    f.write(data)
print("  packed %d files, %d bytes" % (len(files), len(data)))
PY

echo "[5/5] verify"
"$PY" -I "$ROOT/tools/verify_rpkg.py" --in "$OUT"
echo "artifact: $OUT"
echo "sha256:   $(sha256_file "$OUT")"

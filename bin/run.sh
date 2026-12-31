#!/bin/sh
set -eu
SCRIPT_DIR="${0%/*}"
if [ "${SCRIPT_DIR}" = "$0" ]; then SCRIPT_DIR="."; fi
PKG_DIR="${RPKG_PKG_DIR:-$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)}"
RUNTIME_DIR="${RPKG_RUNTIME_DIR:-/tmp/zteplus-zerotier}"
DATA_DIR="${RPKG_DATA_DIR:-$PKG_DIR/data}"
LAN_IP="${RPKG_LAN_IP:-192.168.5.1}"
LAN_BRIDGE="${RPKG_LAN_BRIDGE:-br0}"
PORT="${RPKG_ADMIN_PORT:-9116}"
LISTEN="127.0.0.1:${PORT}"

mkdir -p "${RUNTIME_DIR}" "${DATA_DIR}"
export GOMEMLIMIT="${GOMEMLIMIT:-24MiB}"
export GOMAXPROCS="${GOMAXPROCS:-1}"

# stage_exec prints a path to an executable copy of $1 (named $2).
# When /Plugin is mounted noexec (mode 0644 / EACCES), the file is copied to
# tmpfs (RUNTIME_DIR) once and re-used until its size changes.
stage_exec() {
  st_src="$1"
  st_name="$2"
  st_dst="${RUNTIME_DIR}/${st_name}"
  if [ -x "$st_src" ]; then
    printf '%s\n' "$st_src"
    return 0
  fi
  if [ ! -x "$st_dst" ] || ! cmp -s "$st_src" "$st_dst" 2>/dev/null; then
    rm -f "$st_dst"
    cp "$st_src" "$st_dst"
    chmod 0755 "$st_dst"
  fi
  printf '%s\n' "$st_dst"
}

if [ ! -f "${PKG_DIR}/bin/zteplus-zerotier" ]; then
  echo "zerotier: missing controller bin/zteplus-zerotier" >&2
  exit 1
fi
if [ ! -f "${PKG_DIR}/bin/zerotier-one" ]; then
  echo "zerotier: missing kernel bin/zerotier-one" >&2
  exit 1
fi

CTRL_BIN="$(stage_exec "${PKG_DIR}/bin/zteplus-zerotier" zteplus-zerotier)"
ZT_BIN="$(stage_exec "${PKG_DIR}/bin/zerotier-one" zerotier-one)"

exec "${CTRL_BIN}" \
  --listen "${LISTEN}" \
  --data-dir "${DATA_DIR}" \
  --runtime-dir "${RUNTIME_DIR}" \
  --lan-ip "${LAN_IP}" \
  --lan-bridge "${LAN_BRIDGE}" \
  --zt-bin "${ZT_BIN}" \
  --pkg-dir "${PKG_DIR}"

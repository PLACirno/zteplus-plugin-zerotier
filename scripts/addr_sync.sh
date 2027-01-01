#!/bin/sh
# ZTEPlus ZeroTier hook: make sure the managed IPv4 addresses and gateway
# routes reported by the network controller actually exist on the zt*
# interface.
#
# Why: the bundled ZeroTier One 1.4.6 installs them through its own RTNETLINK
# code, which resolves the interface by name from an in-process cache. On some
# firmwares that cache misses the freshly created tap, addAddress/addRoute give
# up silently, and the kernel never retries — leaving the zt interface without
# its assigned address while `listnetworks` still reports it. This script
# applies the same values from net.env (ZT_ADDRS / ZT_ROUTES) with the system
# `ip` tool. Idempotent; IPv4 only.
set -eu

RUNTIME_DIR="${RPKG_RUNTIME_DIR:-/tmp/zteplus-zerotier}"
NET_ENV="${RUNTIME_DIR}/net.env"

DEV=""
ADDRS=""
ROUTES=""
if [ -f "$NET_ENV" ] && [ ! -L "$NET_ENV" ]; then
  while IFS='=' read -r k v; do
    case "$k" in
      DEV) DEV="$v" ;;
      ZT_ADDRS) ADDRS="$v" ;;
      ZT_ROUTES) ROUTES="$v" ;;
    esac
  done < "$NET_ENV"
fi

case "$DEV" in
  zt*) ;;
  *) exit 0 ;;
esac
case "$DEV" in
  .|..|all|default|-*|*[!a-zA-Z0-9_.-]*|????????????????*) exit 0 ;;
esac
if ! command -v ip >/dev/null 2>&1; then
  exit 0
fi

CUR_ADDRS="$(ip addr show dev "$DEV" 2>/dev/null || true)"
if [ -z "$CUR_ADDRS" ]; then
  exit 0
fi

# Addresses: "10.147.17.5/24,10.147.18.9/24"
for a in $(printf '%s' "$ADDRS" | tr ',' ' '); do
  case "$a" in
    [0-9]*.[0-9]*.[0-9]*.[0-9]*/[0-9]|[0-9]*.[0-9]*.[0-9]*.[0-9]*/[0-9][0-9]) ;;
    *) continue ;;
  esac
  case "$a" in *[!0-9./]*) continue ;; esac
  case "$CUR_ADDRS" in
    *"inet $a "*) continue ;;
  esac
  ip addr add "$a" dev "$DEV" 2>/dev/null || true
done

# Gateway routes (main table): "10.20.30.0/24,10.147.17.1;..."
# (printf '%s\n' so the last entry is newline-terminated; `while read` skips an
# unterminated final line.)
CUR_ROUTES="$(ip route show dev "$DEV" 2>/dev/null || true)"
printf '%s\n' "$ROUTES" | tr ';' '\n' | while IFS=, read -r target via; do
  [ -n "$target" ] && [ -n "$via" ] || continue
  case "$target" in
    [0-9]*.[0-9]*.[0-9]*.[0-9]*/[0-9]|[0-9]*.[0-9]*.[0-9]*.[0-9]*/[0-9][0-9]) ;;
    *) continue ;;
  esac
  case "$target" in *[!0-9./]*) continue ;; esac
  case "$via" in
    [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;;
    *) continue ;;
  esac
  case "$via" in *[!0-9.]*) continue ;; esac
  case "$CUR_ROUTES" in
    *"$target via $via"*) continue ;;
  esac
  ip route replace "$target" via "$via" dev "$DEV" 2>/dev/null || \
    ip route add "$target" via "$via" dev "$DEV" 2>/dev/null || true
done
exit 0

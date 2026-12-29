#!/bin/sh
# Instala status en este servidor y lo abre en cada inicio de sesión.
# Uso: sudo ./install.sh [ruta-al-binario]
set -e
[ "$(id -u)" = 0 ] || { echo "Ejecutalo con sudo"; exit 1; }
cd "$(dirname "$0")"
case "$(uname -m)" in
  x86_64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) echo "Arquitectura no soportada: $(uname -m)"; exit 1 ;;
esac
BIN=${1:-./status-linux-$ARCH}
[ -f "$BIN" ] || { echo "No encuentro $BIN"; exit 1; }
install -m 0755 "$BIN" /usr/local/bin/status

USER_NAME=${SUDO_USER:-root}
PROFILE="$(getent passwd "$USER_NAME" | cut -d: -f6)/.profile"
touch "$PROFILE"
# quita hooks anteriores (este y el prototipo "estado")
sed -i '/^# estado: dashboard/,/^fi$/d; /^# status: panel/,/^fi$/d' "$PROFILE"
cat >> "$PROFILE" <<'HOOK'
# status: panel del servidor al iniciar sesión (q para ir a la consola; STATUS_SKIP=1 lo desactiva)
if [ -t 0 ] && [ -t 1 ] && [ -z "$STATUS_SKIP" ] && command -v status >/dev/null 2>&1; then
  case $- in *i*) status ;; esac
fi
HOOK
chown "$USER_NAME" "$PROFILE"
rm -f /usr/local/bin/estado
echo "status $(/usr/local/bin/status --version | cut -d' ' -f2) instalado; se abre al iniciar sesión como $USER_NAME"

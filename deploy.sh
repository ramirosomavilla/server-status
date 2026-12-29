#!/bin/sh
# Compila e instala en el servidor por SSH. Uso: ./deploy.sh usuario@host
set -e
HOST=${1:?Uso: ./deploy.sh usuario@host}
cd "$(dirname "$0")"
./build.sh >/dev/null
case "$(ssh "$HOST" uname -m)" in aarch64|arm64) ARCH=arm64 ;; *) ARCH=amd64 ;; esac
scp -q "dist/status-linux-$ARCH" install.sh "$HOST:/tmp/"
ssh -t "$HOST" "sudo sh /tmp/install.sh /tmp/status-linux-$ARCH && rm -f /tmp/install.sh /tmp/status-linux-$ARCH"

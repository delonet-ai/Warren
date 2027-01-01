#!/bin/sh
# Build offline. Private signing seed stays outside both kits.
set -eu
umask 077
[ "$#" -eq 4 ] || { echo "Нужны путь к ключу, новый каталог, номер и метка сборки" >&2;exit 1; }
case "$1:$2" in /*:/*) ;; *) exit 1;; esac
key=$1
out=$2
cd "$(dirname "$0")/.."
sh tools/update-sums.sh --check
mkdir "$out"
mkdir "$out/module" "$out/bin"
export GOPROXY=off CGO_ENABLED=0
(cd core && go build -trimpath -o "$out/sign" ./cmd/warren-maint &&
 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o "$out/module/warren-maint" ./cmd/warren-maint &&
 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o "$out/bin/warren-core" ./cmd/warren-core)
if [ ! -e "$key" ]; then "$out/sign" keygen "$key"; fi
(cd core && GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags='-s -w' -o "$out/bin/warren-directory" ./cmd/warren-directory)
cp payload/warren-directory.service tools/install-directory.sh "$out/bin/"
(cd "$out/bin" && sha256sum warren-directory warren-directory.service install-directory.sh >directory.sha256)
tar -C "$out/bin" -czf "$out/directory.tgz" warren-directory warren-directory.service install-directory.sh directory.sha256
cp "$key.pub" "$out/module/public"
cp luci-app-warren-maint/* "$out/module/"
cp payload/warren-maint.init payload/warren-support.init "$out/module/"
(cd "$out/module" && sha256sum acl.json menu.json view.js public warren-maint warren-maint.init warren-support.init support.sh install.sh >SHA256SUMS)
tar -C "$out/module" -czf "$out/install.tgz" .
sh tools/build-router-upload.sh "$out/legacy"
"$out/sign" pack "$key" 1 "$4" "$3" "$out/legacy" "$out/warren1.wup"
mkdir "$out/luci-app-warren2"
cp luci-app-warren2/panel.css luci-app-warren2/acl.json "$out/luci-app-warren2/"
{ printf "%s\n" "'use strict';'require view';'require rpc';"; cat luci-app-warren2/panel.js luci-app-warren2/luci.js; } >"$out/view.js"
sed -n 's/^const PatchedEngineSHA256 = "\([0-9a-f]*\)"$/\1/p' core/lab/persistent.go >"$out/engine.sha256"
"$out/sign" pack "$key" 2 "$4" "$3" "$out" "$out/warren2.wup"
(cd "$out" && sha256sum install.tgz warren1.wup warren2.wup directory.tgz >CHECKSUMS)

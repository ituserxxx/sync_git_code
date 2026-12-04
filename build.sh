#!/usr/bin/env bash
# 构建脚本：前端无需构建（原生 HTML/CSS/JS，直接 go:embed 进二进制）
set -euo pipefail

APP="syncgit"
cd "$(dirname "$0")"

LDFLAGS="-s -w"

build() {
  local goos="$1" goarch="$2" out="$3"
  echo "==> 构建 ${goos}/${goarch} → ${out}"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "$LDFLAGS" -o "$out" .
  if command -v upx >/dev/null 2>&1; then
    upx -q "$out" >/dev/null 2>&1 || true
  fi
  du -h "$out" | awk '{print "    体积: "$1}'
}

case "${1:-local}" in
  local)
    build "$(go env GOOS)" "$(go env GOARCH)" "$APP"
    echo "完成：./${APP}"
    ;;
  linux)
    build linux amd64 "${APP}-linux-amd64"
    build linux arm64 "${APP}-linux-arm64"
    ;;
  windows)
    build windows amd64 "${APP}-windows-amd64.exe"
    ;;
  all)
    build linux amd64 "${APP}-linux-amd64"
    build linux arm64 "${APP}-linux-arm64"
    build windows amd64 "${APP}-windows-amd64.exe"
    build darwin arm64 "${APP}-darwin-arm64"
    ;;
  *)
    echo "用法: ./build.sh [local|linux|windows|all]"
    exit 1
    ;;
esac

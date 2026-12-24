#!/usr/bin/env bash
# 交叉编译 ZoomClient 的 Linux amd64 二进制，供 Harbor Installed agent 安装进容器。
# 在仓库根目录执行：bash integrations/harbor/build_linux.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="$ROOT/integrations/harbor/assets/zoomclient-linux-amd64"

mkdir -p "$(dirname "$OUT")"
cd "$ROOT"

# 纯 Go 项目，CGO_ENABLED=0 产出静态链接二进制，容器内可直接运行。
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$OUT" .

echo "已生成: $OUT"
ls -lh "$OUT"

#!/usr/bin/env bash
# 打包发布版本：交叉编译各平台的单文件程序，生成压缩包、校验和与发布说明。
#
#   scripts/release.sh 1.2.0
#
# 环境变量：
#   TARGETS     要构建的平台，默认见下方
#   SKIP_TESTS  设为 1 跳过 go vet / go test
#
# 产物在 dist/<版本>/：
#   sokit-go_<版本>_<系统>_<架构>.tar.gz（Windows 为 .zip）
#   SHA256SUMS.txt
#   RELEASE_NOTES.md（取自 CHANGELOG.md 中对应版本一节）
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${1:-}"
if [[ -z "$VERSION" ]]; then
    echo "用法: scripts/release.sh <版本号>，例如 scripts/release.sh 1.2.0" >&2
    exit 2
fi
VERSION="${VERSION#v}"
TARGETS="${TARGETS:-darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64}"
OUT="dist/$VERSION"

if ! awk -v v="$VERSION" '$0 ~ "^## " v "( |$)" { found = 1 } END { exit !found }' CHANGELOG.md; then
    echo "CHANGELOG.md 中没有「## $VERSION」一节，请先补充更新日志" >&2
    exit 1
fi

if [[ "${SKIP_TESTS:-}" != 1 ]]; then
    echo "==> go vet / go test"
    go vet ./...
    go test -count=1 ./...
fi

rm -rf "$OUT"
mkdir -p "$OUT"
export CGO_ENABLED=0 COPYFILE_DISABLE=1 # 纯 Go 构建；macOS tar 不打包 ._ 元数据文件

for target in $TARGETS; do
    os="${target%/*}"
    arch="${target#*/}"
    name="sokit-go_${VERSION}_${os}_${arch}"
    dir="$OUT/$name"
    bin="sokit-go"
    [[ "$os" == windows ]] && bin="sokit-go.exe"

    echo "==> $os/$arch"
    mkdir -p "$dir"
    GOOS="$os" GOARCH="$arch" go build -trimpath \
        -ldflags "-s -w -X main.version=$VERSION" \
        -o "$dir/$bin" .
    cp README.md LICENSE CHANGELOG.md "$dir/"

    if [[ "$os" == windows ]]; then
        (cd "$OUT" && zip -qr "$name.zip" "$name")
    else
        (cd "$OUT" && tar -czf "$name.tar.gz" "$name")
    fi
    rm -rf "$dir"
done

(
    cd "$OUT"
    if command -v sha256sum >/dev/null; then
        sha256sum -- *.tar.gz *.zip >SHA256SUMS.txt
    else
        shasum -a 256 -- *.tar.gz *.zip >SHA256SUMS.txt
    fi
)

awk -v v="$VERSION" '
    $0 ~ "^## " v "( |$)" { p = 1; next }
    p && /^## / { exit }
    p { print }
' CHANGELOG.md >"$OUT/RELEASE_NOTES.md"

echo
echo "完成：$OUT"
ls -lh "$OUT"

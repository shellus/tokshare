#!/usr/bin/env sh
# tokshare 一行安装脚本（Linux / macOS）
# 用法示例：
#   curl -fsSL https://your-server.example/download/install.sh | sh -s -- --server https://your-server.example --key XXXX-XXXX-XXXX
#   curl -fsSL https://your-server.example/download/install.sh | sh -s -- --server https://your-server.example --pool XXXX-XXXX-XXXX --name 昵称
set -eu

SERVER=""
CHANNEL="stable"

# 先扫描 --server 与 --channel，所有参数随后原样透传给 `tokshare install`
prev=""
for arg in "$@"; do
  case "$prev" in
    --server) SERVER="$arg"; prev=""; continue ;;
    --channel) CHANNEL="$arg"; prev=""; continue ;;
  esac
  case "$arg" in
    --server) prev="--server" ;;
    --server=*) SERVER="${arg#--server=}" ;;
    --channel) prev="--channel" ;;
    --channel=*) CHANNEL="${arg#--channel=}" ;;
  esac
done

if [ -z "$SERVER" ] && [ -n "${TOKSHARE_SERVER:-}" ]; then
  SERVER="$TOKSHARE_SERVER"
fi
if [ -z "$SERVER" ]; then
  echo "错误: 请通过 --server <URL> 指定 tokshare 服务器地址" >&2
  exit 1
fi
SERVER="${SERVER%/}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  linux|darwin) ;;
  *) echo "错误: 不支持的操作系统: $OS" >&2; exit 1 ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "错误: 不支持的架构: $ARCH" >&2; exit 1 ;;
esac

HOME_DIR="${TOKSHARE_HOME:-$HOME/.tokshare}"
BIN_DIR="$HOME_DIR/bin"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/tokshare-install.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

fetch() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$out"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$out" "$url"
  else
    echo "错误: 需要 curl 或 wget" >&2
    exit 1
  fi
}

decode_b64() {
  if base64 -d </dev/null >/dev/null 2>&1; then
    base64 -d
  else
    base64 -D
  fi
}

sha256_file() {
  file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    echo "错误: 需要 sha256sum 或 shasum 以校验下载文件" >&2
    exit 1
  fi
}

MANIFEST_URL="$SERVER/download/manifest-${CHANNEL}.json"
MANIFEST_FILE="$TMP_DIR/manifest.json"
echo "正在获取发布清单: $MANIFEST_URL"
fetch "$MANIFEST_URL" "$MANIFEST_FILE"

PAYLOAD_B64="$(sed -n 's/.*"payload"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$MANIFEST_FILE" | head -n 1)"
if [ -z "$PAYLOAD_B64" ]; then
  echo "错误: 清单格式无效" >&2
  exit 1
fi
PAYLOAD_JSON="$(printf '%s' "$PAYLOAD_B64" | decode_b64)"

# 从紧凑 JSON 的 artifacts 数组中提取匹配 os/arch 的 file 与 sha256
PAIR="$(printf '%s' "$PAYLOAD_JSON" | tr '{' '\n' | grep "\"os\":\"${OS}\"" | grep "\"arch\":\"${ARCH}\"" | head -n 1 || true)"
ASSET_FILE="$(printf '%s' "$PAIR" | sed -n 's/.*"file":"\([^"]*\)".*/\1/p')"
ASSET_SHA256="$(printf '%s' "$PAIR" | sed -n 's/.*"sha256":"\([^"]*\)".*/\1/p')"

if [ -z "$ASSET_FILE" ] || [ -z "$ASSET_SHA256" ]; then
  echo "错误: 清单中未找到匹配 ${OS}/${ARCH} 的安装包" >&2
  exit 1
fi

ARCHIVE_PATH="$TMP_DIR/$ASSET_FILE"
echo "正在下载安装包: $ASSET_FILE"
fetch "$SERVER/download/$ASSET_FILE" "$ARCHIVE_PATH"

GOT_SHA="$(sha256_file "$ARCHIVE_PATH")"
if [ "$GOT_SHA" != "$ASSET_SHA256" ]; then
  echo "错误: 安装包 SHA-256 校验失败（预期 $ASSET_SHA256，实际 $GOT_SHA）" >&2
  exit 1
fi

mkdir -p "$TMP_DIR/extract" "$BIN_DIR"
# 状态库含账号邮箱与会话标识，目录仅当前用户可读。
chmod 700 "$HOME_DIR"
# root 解压时不得保留打包环境的属主。
tar -xzf "$ARCHIVE_PATH" --no-same-owner -C "$TMP_DIR/extract"

for bin in tokshare tokshare-launcher; do
  if [ -f "$TMP_DIR/extract/$bin" ]; then
    chmod 0755 "$TMP_DIR/extract/$bin"
    mv "$TMP_DIR/extract/$bin" "$BIN_DIR/$bin"
  fi
done

if [ ! -x "$BIN_DIR/tokshare" ]; then
  echo "错误: 安装包中缺少 tokshare 可执行文件" >&2
  exit 1
fi

# 经 curl | sh 执行时 stdin 是脚本管道；若存在 /dev/tty 则绑定到终端以支持交互勾选。
# 无控制终端（ssh 非交互、CI）时 /dev/tty 可读但打不开，须实际尝试打开。
if [ ! -t 0 ] && (: </dev/tty) 2>/dev/null; then
  exec "$BIN_DIR/tokshare" install "$@" </dev/tty
else
  exec "$BIN_DIR/tokshare" install "$@"
fi

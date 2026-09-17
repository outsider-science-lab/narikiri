#!/usr/bin/env bash
# narikiri のリリース資産（全プラットフォームバイナリ + SHA256SUMS）をビルドし、
# fgj release create でリリースを作成、作成結果を自分で読み直して検証するスクリプト。
#
# 使い方: scripts/release.sh <version> <notes-file>
#   例: scripts/release.sh v1.2.3 /path/to/notes-body.md
#
# 前提: 対象タグの commit を checkout 済みであること（tag 作成・push は行わない）。
# リリース作成（fgj release create）は API への書き込みなので FGJ_TOKEN が要る。
# 呼び出し側が渡す前提で、有無の分岐はここでは行わない（無ければ fgj release create が
# そのまま失敗する）。リリース資産の配布・ダウンロードは無認証で取得できる。
set -euo pipefail

MODULE="github.com/outsider-science-lab/narikiri"
REPO="outsider-science-lab/narikiri"

if [[ $# -ne 2 ]]; then
  echo "使い方: $0 <version> <notes-file>" >&2
  exit 1
fi

V="$1"
NOTES_FILE="$2"

# fgj のホスト解決やビルドはリポジトリルートで行う前提。
cd "$(git rev-parse --show-toplevel)"

# --- 前提チェック（ここでは副作用を起こさない） ---

if [[ -n "$(git status --porcelain)" ]]; then
  echo "作業ツリーがクリーンではありません。git status で確認してください。" >&2
  exit 1
fi

if ! git rev-parse -q --verify "refs/tags/${V}" >/dev/null; then
  echo "タグ ${V} がローカルに見つかりません。先にタグを作成してください。" >&2
  exit 1
fi

TAG_COMMIT="$(git rev-parse "${V}^{commit}")"
HEAD_COMMIT="$(git rev-parse HEAD)"
if [[ "$TAG_COMMIT" != "$HEAD_COMMIT" ]]; then
  echo "現在の HEAD (${HEAD_COMMIT}) がタグ ${V} の commit (${TAG_COMMIT}) と一致しません。" >&2
  echo "先に該当タグの commit を checkout してください。" >&2
  exit 1
fi

if [[ ! -s "$NOTES_FILE" ]]; then
  echo "notes-file ${NOTES_FILE} が存在しないか空です。" >&2
  exit 1
fi

# --- タグを切った commit がテストを通ることの最終確認 ---

go vet ./...
go test ./...

# --- ビルド ---

# dist/ のような固定名をリポジトリに置かず、mktemp で作業用出力ディレクトリを作る。
OUT="$(mktemp -d)"
echo "出力先: $OUT"

build() {
  local goos="$1" goarch="$2" ext="$3"
  local out="$OUT/narikiri-${V}-${goos}-${goarch}${ext}"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath \
    -ldflags="-s -w -X ${MODULE}/internal/version.Version=${V}" \
    -o "$out" .
}
build linux   amd64 ""
build linux   arm64 ""
build darwin  amd64 ""
build darwin  arm64 ""
build windows amd64 ".exe"
build windows arm64 ".exe"

# サブシェルで OUT に cd してから sha256sum することで、SHA256SUMS の中身をパス無しの
# ファイル名だけにする（`sha256sum -c` はカレントディレクトリ基準で照合するため）。
(
  cd "$OUT"
  sha256sum narikiri-"${V}"-* > SHA256SUMS
)

# --- ネイティブバイナリでバージョン埋め込みを確認する ---

NATIVE_GOOS="$(go env GOOS)"
NATIVE_GOARCH="$(go env GOARCH)"
NATIVE_EXT=""
if [[ "$NATIVE_GOOS" == "windows" ]]; then
  NATIVE_EXT=".exe"
fi
NATIVE_BIN="$OUT/narikiri-${V}-${NATIVE_GOOS}-${NATIVE_GOARCH}${NATIVE_EXT}"

if [[ ! -x "$NATIVE_BIN" ]]; then
  echo "ネイティブ環境 (${NATIVE_GOOS}/${NATIVE_GOARCH}) に対応するビルド成果物がありません: $NATIVE_BIN" >&2
  exit 1
fi

NATIVE_VERSION_OUTPUT="$("$NATIVE_BIN" -v 2>&1)"
if [[ "$NATIVE_VERSION_OUTPUT" != *"$V"* ]]; then
  echo "ネイティブバイナリの -v 出力にバージョン ${V} が含まれていません: ${NATIVE_VERSION_OUTPUT}" >&2
  exit 1
fi

# --- リリース作成 ---

fgj release create "$V" \
  "$OUT"/narikiri-"${V}"-* \
  "$OUT"/SHA256SUMS \
  -t "$V" \
  -F "$NOTES_FILE"

# --- 検証（fgj release create の終了コード・標準出力は信用しない） ---

# GET で取り直す。-F/-f を付けると method が POST に化ける既知の不具合があるので付けない。
RELEASE_JSON="$(fgj api "/repos/${REPO}/releases/tags/${V}")"

EXPECTED_ASSETS="$(cd "$OUT" && find . -maxdepth 1 -type f -printf '%f\n' | sort)"
ACTUAL_ASSETS="$(printf '%s' "$RELEASE_JSON" | python3 -c "
import json, sys
d = json.load(sys.stdin)
for a in d['assets']:
    print(a['name'])
" | sort)"

if [[ "$EXPECTED_ASSETS" != "$ACTUAL_ASSETS" ]]; then
  echo "アップロードした資産一覧とリリースの資産一覧が一致しません。" >&2
  echo "期待:" >&2
  echo "$EXPECTED_ASSETS" >&2
  echo "実際:" >&2
  echo "$ACTUAL_ASSETS" >&2
  exit 1
fi

# タグが期待する commit を指しているか。注釈付きタグは tag オブジェクト自体と
# commit を指す ^{} の2行が返るので、後者（実体の commit）で照合する。
REMOTE_TAG_COMMIT="$(git ls-remote --tags origin "refs/tags/${V}^{}" | cut -f1)"
if [[ -z "$REMOTE_TAG_COMMIT" ]]; then
  # 軽量タグの場合は ^{} 行が無いので、そのままの行を使う。
  REMOTE_TAG_COMMIT="$(git ls-remote --tags origin "refs/tags/${V}" | cut -f1)"
fi
if [[ "$REMOTE_TAG_COMMIT" != "$TAG_COMMIT" ]]; then
  echo "リモートのタグ ${V} が指す commit (${REMOTE_TAG_COMMIT}) がローカルのタグの commit (${TAG_COMMIT}) と一致しません。" >&2
  exit 1
fi

# 少なくとも1資産（linux/amd64 のバイナリ）を実際にダウンロードしてハッシュを照合する。
# リリース配布は無認証で取得できる。
VERIFY_ASSET="narikiri-${V}-linux-amd64"
VERIFY_URL="https://code.ledyba.org/${REPO}/releases/download/${V}/${VERIFY_ASSET}"
VERIFY_TMP="$(mktemp)"
curl -sSL -o "$VERIFY_TMP" "$VERIFY_URL"

LOCAL_HASH="$(sha256sum "$OUT/$VERIFY_ASSET" | cut -d' ' -f1)"
DOWNLOADED_HASH="$(sha256sum "$VERIFY_TMP" | cut -d' ' -f1)"
rm -f "$VERIFY_TMP"

if [[ "$LOCAL_HASH" != "$DOWNLOADED_HASH" ]]; then
  echo "ダウンロードした ${VERIFY_ASSET} のハッシュがビルド結果と一致しません。" >&2
  echo "ローカル:     $LOCAL_HASH" >&2
  echo "ダウンロード: $DOWNLOADED_HASH" >&2
  exit 1
fi

echo "検証OK: ${V} の資産一覧・タグ・ハッシュがすべて一致しました。"

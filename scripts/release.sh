#!/usr/bin/env bash
# narikiri のリリース資産（全プラットフォームのバイナリ + SHA256SUMS）をビルドし、
# GitHub にリリースを作る。GitHub Actions（.github/workflows/release.yml）から呼ばれる。
#
# 使い方: scripts/release.sh [--dry-run] <version>
#   --dry-run: ビルドとリリース本文の組み立てまで行い、GitHub には触らない。
#
# 前提:
# - 注釈付きタグ <version> があり、その commit を checkout 済みであること。
#   タグのメッセージの本文（2行目以降）が、リリース本文の先頭になる。
# - テストは呼び出し側で済ませてあること。
# - --dry-run でなければ、リリースを作れるトークンが GH_TOKEN にあること。
set -euo pipefail

MODULE="github.com/outsider-science-lab/narikiri"
REPO="outsider-science-lab/narikiri"

DRY_RUN=
if [[ "${1:-}" == "--dry-run" ]]; then
  DRY_RUN=1
  shift
fi
if [[ $# -ne 1 ]]; then
  echo "使い方: $0 [--dry-run] <version>" >&2
  exit 1
fi
V="$1"

cd "$(git rev-parse --show-toplevel)"

# --- 前提チェック（ここでは副作用を起こさない） ---

if [[ ! "$V" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "バージョン ${V} が vX.Y.Z の形ではありません。" >&2
  exit 1
fi

if [[ -n "$(git status --porcelain)" ]]; then
  echo "作業ツリーがクリーンではありません。git status で確認してください。" >&2
  exit 1
fi

if [[ "$(git cat-file -t "refs/tags/${V}" 2>/dev/null)" != "tag" ]]; then
  echo "注釈付きタグ ${V} がありません。git tag -a で作ってください。" >&2
  exit 1
fi

TAG_COMMIT="$(git rev-parse "refs/tags/${V}^{commit}")"
HEAD_COMMIT="$(git rev-parse HEAD)"
if [[ "$TAG_COMMIT" != "$HEAD_COMMIT" ]]; then
  echo "現在の HEAD (${HEAD_COMMIT}) がタグ ${V} の commit (${TAG_COMMIT}) と一致しません。" >&2
  exit 1
fi

# --- リリース本文 ---

# タグの本文から、末尾に付く記録用の行を除く。
NOTES="$(git tag -l --format='%(contents:body)' "$V" | sed -E '/^(Co-Authored-By|Claude-Session):/Id')"
if [[ -z "${NOTES//[[:space:]]/}" ]]; then
  echo "タグ ${V} のメッセージに本文がありません。リリースの説明を2行目以降に書いてください。" >&2
  exit 1
fi

WORK="$(mktemp -d)"
OUT="$WORK/dist"
NOTES_FILE="$WORK/notes.md"
mkdir "$OUT"
echo "出力先: $WORK"

{
  printf '%s\n\n' "$NOTES"
  sed -e "s/@VERSION@/${V}/g" -e "s/@GO_VERSION@/$(go env GOVERSION)/g" scripts/release-footer.md
} > "$NOTES_FILE"

# --- 既存のリリースの確認 ---

# releases は、同じタグのリリースのうち draft が $1（true / false）のものの ID を出す。
releases() {
  gh api "repos/${REPO}/releases" --paginate \
    --jq ".[] | select(.tag_name == \"${V}\" and .draft == $1) | .id"
}

# タグ名ではなく ID で、下書きだけを消す。公開済みのリリースには当たらない。
delete_drafts() {
  local id ids
  ids="$(releases true)"
  for id in $ids; do
    gh api -X DELETE "repos/${REPO}/releases/${id}"
  done
}

if [[ -z "$DRY_RUN" ]]; then
  PUBLISHED="$(releases false)"
  if [[ -n "$PUBLISHED" ]]; then
    echo "${V} のリリースは公開済みです。" >&2
    exit 1
  fi
fi

# --- ビルド ---

build() {
  local goos="$1" goarch="$2" ext="${3:-}"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath \
    -ldflags="-s -w -X ${MODULE}/internal/version.Version=${V}" \
    -o "$OUT/narikiri-${V}-${goos}-${goarch}${ext}" .
}
build linux   amd64
build linux   arm64
build darwin  amd64
build darwin  arm64
build windows amd64 .exe
build windows arm64 .exe

# ファイル名だけを SHA256SUMS に載せるため、OUT の中で実行する
# （`sha256sum -c` はカレントディレクトリ基準で照合する）。
(cd "$OUT" && sha256sum narikiri-* > SHA256SUMS)

# バージョンが埋め込まれていることを、この環境で動くバイナリで確かめる。
NATIVE_BIN="$OUT/narikiri-${V}-$(go env GOOS)-$(go env GOARCH)$(go env GOEXE)"
NATIVE_VERSION_OUTPUT="$("$NATIVE_BIN" -v 2>&1)"
if [[ "$NATIVE_VERSION_OUTPUT" != *"$V"* ]]; then
  echo "バイナリの -v 出力にバージョン ${V} が含まれていません: ${NATIVE_VERSION_OUTPUT}" >&2
  exit 1
fi

if [[ -n "$DRY_RUN" ]]; then
  echo "dry-run: リリースは作りません。本文は ${NOTES_FILE}、資産は ${OUT} にあります。"
  exit 0
fi

# --- 下書きのリリースを作り、検証してから公開する ---
# 壊れた資産を selfupgrade に見せないため、公開は検証の後にする。

PRERELEASE=()
if [[ "$V" == *-* ]]; then
  PRERELEASE=(--prerelease)
fi

# 前回の実行が残した下書きを消し、失敗したときは今回の下書きも消す。
delete_drafts
trap delete_drafts ERR

gh release create "$V" "$OUT"/* \
  --repo "$REPO" --verify-tag --draft "${PRERELEASE[@]}" \
  --title "$V" --notes-file "$NOTES_FILE"

# 全資産を取り直し、手元のビルド結果と過不足なく一致することを確かめる。
gh release download "$V" --repo "$REPO" --dir "$WORK/downloaded"
diff -r "$OUT" "$WORK/downloaded"

gh release edit "$V" --repo "$REPO" --draft=false
trap - ERR

echo "公開しました: https://github.com/${REPO}/releases/tag/${V}"

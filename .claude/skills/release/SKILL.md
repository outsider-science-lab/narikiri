---
name: release
description: narikiri のバイナリ入りリリース（v0.x.y タグ + Linux/macOS/Windows バイナリ + SHA256SUMS）を作るときに使う。「リリースして」「vX.Y.Z を出して」「バイナリを上げて」で起動する。
---

# narikiri のリリース手順

`code.ledyba.org` は Anubis の後ろにあり、**`Authorization` ヘッダの無い HTTP リクエストは
HTTP 200 のままボット判定のチャレンジページ（約 4KB の HTML）に差し替えられる**。
この前提がリリース本文とダウンロード検証の両方に効いてくる。詳細は各手順の中で扱う。

## 0. バージョンを決める

```bash
git tag -l | sort -V
```

直近のタグから [semver](https://semver.org/lang/ja/) で次のバージョンを決める。
後方互換な変更（バグ修正・新機能）は patch/minor、破壊的変更は major。
判断が割れる場合だけユーザーに確認する。

## 1. 作業ツリーを確認する

```bash
git status --porcelain    # 空であること
git fetch origin -q
git log --oneline -1 origin/main
go vet ./... && go test ./...
```

リリースは `origin/main` の先端から作る。ローカル `main` が遅れていないか確認する。

## 2. 全プラットフォーム分ビルドする

`CGO_ENABLED=0` の静的リンク、`-trimpath -ldflags="-s -w -X .../internal/version.Version=$V"` で揃える
（過去のリリースとビルドオプションを合わせておくと、同じソース・同じタグからは同じハッシュが再現できる）。
`-X` で `internal/version.Version` にタグを埋め込むことで `narikiri -v` / `narikiri --version` が
このタグを表示する（埋め込まないと `go run` や `go install` と同じ `dev+<commit>` 表示になってしまう）。

```bash
V=vX.Y.Z          # 0. で決めたタグ
OUT=/tmp/claude-*/*/scratchpad/$V   # scratchpad 配下に作業用ディレクトリを切る
mkdir -p "$OUT"

build() {
  goos=$1; goarch=$2; ext=$3
  out="$OUT/narikiri-${V}-${goos}-${goarch}${ext}"
  CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath \
    -ldflags="-s -w -X github.com/outsider-science-lab/narikiri/internal/version.Version=${V}" \
    -o "$out" .
}
build linux   amd64 ""
build linux   arm64 ""
build darwin  amd64 ""
build darwin  arm64 ""
build windows amd64 ".exe"

cd "$OUT" && sha256sum narikiri-${V}-* > SHA256SUMS
```

ビルド環境と同じ OS/arch の1本を `-v` で実行し、`narikiri version $V` が出ることを確認する
（`internal/version.Version` への `-X` 埋め込みが効いているかの確認。クロスコンパイルした他の
OS/arch のバイナリは実行できないので確認しなくてよい）。

`file narikiri-${V}-windows-amd64.exe` で `PE32+ executable` になっていることを確認する。
`GOOS=windows` はコンパイルが通るだけでは実機動作の保証にならない
（`cmd/run_windows.go` が実際に子プロセス起動へ分岐していることは `go vet` 止まりでは検出できない。
Windows 対応そのものへの変更が入った回は、実機か CI での動作確認を別途挟む）。

## 3. タグを打って push する

コミットは実装者名義（[[pr-workflow]] の名義分けと同じ理由）。

```bash
narikiri run sakurai-koto -- git tag -a $V -m "$(cat <<'MSG'
vX.Y.Z

<このリリースの内容を一言>

Co-Authored-By: ...
Claude-Session: ...
MSG
)"
narikiri run sakurai-koto -- git push origin $V
```

## 4. リリース本文を書く

固定で入れるもの:

- **Anubis の注意書き**: `code.ledyba.org` への匿名 HTTP は HTTP 200 のままチャレンジページに
  差し替えられるため、`Authorization` ヘッダ必須。`curl --fail` も `Invoke-WebRequest` も
  200 を正常応答として扱うのでこれを検出できない。**チェックサム照合が唯一の検出手段**なので、
  ダウンロード手順から省略しない。
- **Linux/macOS の入れ方**（`curl -H "Authorization: token $TOKEN"` → `sha256sum --ignore-missing -c` → `install`）
- **Windows (PowerShell) の入れ方**（`Invoke-WebRequest -Headers @{Authorization=...}` →
  `Get-FileHash` で照合 → `%LOCALAPPDATA%\Programs\narikiri` に配置）。windows バイナリを
  含めない回はこの節ごと省く。
- **ソースから入れる場合**: `go install <path>@<version>` は使えない
  （`?go-get=1` の解決も Anubis に差し替えられ `no go-import meta tags` になる。
  go.mod のモジュールパスをホスト名に合わせても直らない）。SSH（ポート 2222）でクローンしてから
  `go install .` する。
- **収録バイナリの表**（OS/アーキテクチャ）とビルド条件（`CGO_ENABLED=0`、Go のバージョン）
- **できることの要約**（README と同じ内容を重複させてよい。リリースページ単体で読める状態にする）

過去の本文をたたき台にする:

```bash
timeout 60 fgj api /repos/outsider-science-lab/narikiri/releases/tags/vA.B.C 2>&1 \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['body'])"
```

## 5. リリースを作る

```bash
timeout 120 fgj release create $V \
  "$OUT"/narikiri-${V}-* \
  "$OUT"/SHA256SUMS \
  -t $V \
  -F <本文ファイル>
```

## 6. 検証する（fgj の標準出力を信用しない）

[[fgj]] の注意どおり、`fgj release create` が成功と表示しても中身は自分で確認する。

```bash
# GET で取る。-F/-f を付けると method が POST に化けるので付けない。
timeout 60 fgj api /repos/outsider-science-lab/narikiri/releases/tags/$V \
  | python3 -c "
import json,sys
d=json.load(sys.stdin)
print('id=',d['id'],'assets=',len(d['assets']))
for a in d['assets']: print(f\"  {a['size']:>10}  {a['name']}\")
"

# タグが期待するコミットを指しているか
git ls-remote --tags origin | grep "refs/tags/$V"

# 資産が本物か（トークン無しだと Anubis のチャレンジページを掴む。narikiri run で通す）
timeout 60 narikiri run sakurai-koto -- sh -c \
  'curl -sSL -H "Authorization: token $FGJ_TOKEN" -o /tmp/verify.bin \
   "https://code.ledyba.org/outsider-science-lab/narikiri/releases/download/'"$V"'/narikiri-'"$V"'-linux-amd64"'
sha256sum /tmp/verify.bin "$OUT/narikiri-${V}-linux-amd64"   # 一致すること
```

サイズだけでなく、少なくとも1資産はハッシュ一致まで確認してから完了とする。

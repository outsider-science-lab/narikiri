---
name: release
description: narikiri のバイナリ入りリリース（v0.x.y タグ + Linux/macOS/Windows バイナリ + SHA256SUMS）を作るときに使う。「リリースして」「vX.Y.Z を出して」「バイナリを上げて」で起動する。
---

# narikiri のリリース手順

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

## 2. タグを打って push する

コミットは実装者名義（[[pr-workflow]] の名義分けと同じ理由）。

```bash
V=vX.Y.Z          # 0. で決めたタグ

narikiri run sakurai-koto -- git tag -a $V -m "$(cat <<'MSG'
vX.Y.Z

<このリリースの内容を一言>

Co-Authored-By: ...
Claude-Session: ...
MSG
)"
narikiri run sakurai-koto -- git push origin $V
```

## 3. リリース本文を用意して `scripts/release.sh` を実行する

`code.ledyba.org` は Anubis の後ろにあり、`Authorization` ヘッダの無いリクエストは弾かれる
（トークンの値は任意）。

リリース本文はタグに書いたメッセージ本文をたたき台にする:

```bash
git tag -l --format='%(contents)' "$V"
```

過去のリリース本文も参考にできる:

```bash
timeout 60 fgj api /repos/outsider-science-lab/narikiri/releases/tags/vA.B.C 2>&1 \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['body'])"
```

これらをたたき台に、次を含む本文ファイルを用意する:

- **Linux/macOS の入れ方**（`curl -f -H "Authorization: token <任意のトークン>"` でダウンロード →
  `sha256sum --ignore-missing -c` で照合 → `install`）
- **Windows (PowerShell) の入れ方**（`Invoke-WebRequest -Headers @{ Authorization = "token <任意のトークン>" }`
  でダウンロード → `Get-FileHash` で照合 →
  `%LOCALAPPDATA%\Programs\narikiri` に配置）。windows バイナリを含めない回はこの節ごと省く。
- **ソースから入れる場合**: `go install <モジュールパス>@<version>` は使えない。SSH（ポート 2222）で
  クローンしてから `go install .` する。
- **収録バイナリの表**（OS/アーキテクチャ）とビルド条件（`CGO_ENABLED=0`、Go のバージョン）
- **できることの要約**（README と同じ内容を重複させてよい。リリースページ単体で読める状態にする）

本文ファイルができたら、ビルド・リリース作成・検証を1コマンドで行う:

```bash
scripts/release.sh "$V" <本文ファイル>
```

対象タグの commit を checkout した状態（`git rev-parse "$V^{commit}"` が `HEAD` と一致する状態）で、
作業ツリーがクリーンな状態から実行する。ビルド内容・検証内容は `scripts/release.sh` 自体のコメントを参照。

`FGJ_TOKEN` が要るので、`narikiri run sakurai-koto -- scripts/release.sh "$V" <本文ファイル>` のように
ラッパー経由で実行するか、CI で `FGJ_TOKEN` を secret として設定してから呼び出す。

`GOOS=windows` はコンパイルが通るだけでは実機動作の保証にならない
（`cmd/run_windows.go` が実際に子プロセス起動へ分岐していることは `go vet` 止まりでは検出できない）。
Windows 対応そのものへの変更が入った回は、実機か CI での動作確認を別途挟む。

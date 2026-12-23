---
name: release
description: narikiri のバイナリ入りリリース（v0.x.y タグ + Linux/macOS/Windows バイナリ + SHA256SUMS）を作るときに使う。「リリースして」「vX.Y.Z を出して」「バイナリを上げて」で起動する。
---

# narikiri のリリース手順

リリースは GitHub（`github.com/outsider-science-lab/narikiri`）に置く。
注釈付きタグを GitHub に push すると、GitHub Actions（`.github/workflows/release.yml`）が
Linux・macOS・Windows でテストし、`scripts/release.sh` でビルド・リリース作成・検証まで行う。

開発は Forgejo（`origin`）で行い、GitHub には `main` とタグだけを、リリースのときに手で push する。

## 0. バージョンを決める

```bash
narikiri run sakurai-koto -- git fetch origin --tags
git tag -l | sort -V
```

直近のタグから [semver](https://semver.org/lang/ja/) で次のバージョンを決める。
後方互換な変更（バグ修正・新機能）は patch/minor、破壊的変更は major。
判断が割れる場合だけユーザーに確認する。

`v1.0.0-rc.1` のように `-` を含むタグはプレリリースになり、`selfupgrade` の対象にならない。

## 1. タグを打つ

タグのメッセージの 2 行目以降が、そのままリリース本文の先頭になる。前のタグからの変更を、使う人に向けて
Markdown で書く。インストール手順と収録バイナリの表は `scripts/release-footer.md` から自動で足されるので書かない。

```bash
V=vX.Y.Z
git log --oneline --no-merges "$(git describe --tags --abbrev=0 origin/main)..origin/main"   # 変更の一覧

narikiri run sakurai-koto -- git tag -a "$V" origin/main --cleanup=whitespace -F - <<'MSG'
vX.Y.Z

<このリリースの内容を一言>

## 変更点

- **<機能>** — <何ができるようになったか>
MSG
```

- `--cleanup=whitespace` が無いと、`#` で始まる見出しの行がコメントとして消える。
- GitHub では素の `#nn` が GitHub 側の Issue へのリンクになる。Issue は完全な URL で書く。

push する前に、本文とビルドを手元で確かめられる（GitHub には触らない）:

```bash
git switch --detach "$V"
scripts/release.sh --dry-run "$V"
```

## 2. push する

`main` とタグは公開され、リリースも作られる。**タグの本文をユーザーに見せ、確認を取ってから** push する。

```bash
V=vX.Y.Z
GH=https://github.com/outsider-science-lab/narikiri.git
gh_push() {
  narikiri run sakurai-koto --host github.com --repo outsider-science-lab/narikiri -- git push "$GH" "$@"
}

narikiri run sakurai-koto -- git push origin "$V"
gh_push origin/main:refs/heads/main
gh_push "refs/tags/$V"
```

`git push --tags` は使わない。手元にだけある古いタグまで公開される。

前に GitHub へ push してから `.github/workflows/` を変えていると、`main` の push は
`refusing to allow a GitHub App to create or update workflow` で拒否される。bot の App に Workflows の権限が無いため。
次のコマンドを**ユーザーに実行してもらい**、GitHub の `main` が進んだのを確かめてから、タグを bot で push する。

```bash
git push https://github.com/outsider-science-lab/narikiri.git <origin/main の commit>:refs/heads/main
```

## 3. 結果を確かめる

```bash
V=vX.Y.Z
R=outsider-science-lab/narikiri
gh_run() {
  narikiri run sakurai-koto --host github.com --repo "$R" -- gh "$@"
}
gh_run run list -R "$R" --workflow release.yml --limit 3
gh_run run watch -R "$R" <run の ID> --exit-status
gh_run release view "$V" -R "$R"
```

- リリースは下書きで作られ、アップロードした全資産を取り直して照合できてから公開される。
- 一時的な失敗は、GitHub の Actions の画面で「Re-run failed jobs」を選んでやり直す。bot の App には Actions の権限が
  無いので、**ユーザーに頼む**。途中で残った下書きは、やり直しのときに消える。公開済みのタグでやり直すと、何も変えずに止まる。
- macOS のテストが 15 分ほどで `cancelled` になり、ログも無いときは、ランナーが混んでいて始まっていないことがある。
  実行の画面に `The job was not acquired by Runner` と出ていれば、コードの問題ではないので、上の手順でやり直す。
- コードを直す必要があるときは、GitHub に push したタグを動かさず、次のバージョンで出す。

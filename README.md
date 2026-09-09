# as-character

キャラクター（GitHub App / Forgejo の bot アカウント）の認証とコミット名義を、
そのコマンドのプロセス限定で設定して `git` / `gh` / `fgj` を実行するラッパー。

```bash
as-character run sakurai-koto -- git commit -m "..."
as-character run sakurai-koto -- gh pr create
as-character run sakurai-koto -- fgj pr create
```

`.git/config` にもグローバル設定にも書き込まないので、同じリポジトリを人間や
他のエージェントが同時に触っても名義と認証が混ざらない。

## 宛先の判定

`origin` の URL からホストと `owner/repo` を読み、ホストごとに認証を切り替える。

| origin | 注入するもの |
|---|---|
| GitHub App を設定したホスト | `GH_TOKEN`（installation access token）+ bot 名義 |
| Forgejo を設定したホスト | `FGJ_TOKEN` / `FGJ_HOST`（bot の PAT）+ bot 名義 |
| 上記以外・`owner/repo` の形にならない SSH パス | コミット名義のみ（`fallback_identity`） |

フォージ上のリポジトリなのに**そのホストの設定を持っていない場合はエラーで止まる**。
黙って通すと `gh` / `fgj` が自分の設定ファイルにある人間のトークンへフォールバックし、
bot のつもりで人間の名義で PR やコメントが作られてしまうため。

GitHub App のインストール ID は設定に持たない。`owner` から実行時に引くので、
App を新しい org に入れても設定を触らずにそこで動く。

`--repo <owner>/<repo>` と `--host <host>` で明示もできる（git の作業ツリーの外から叩くとき）。

## 設定

`~/.claude/@characters/<キャラクター名>/character.yaml`:

```yaml
name: sakurai-koto

# origin がフォージでないリポジトリで使う名義
fallback_identity:
  name: sakurai-koto[bot]
  email: 123456789+sakurai-koto[bot]@users.noreply.github.com

forges:
  github.com:
    kind: github-app
    app_id: 1234567
    client_id: Iv23li...
    slug: sakurai-koto
    bot_user_id: 123456789
    private_key: github.com/private.pem

  code.ledyba.org:
    kind: forgejo
    login: sakurai-koto
    user_id: 7
    email: koto@example.com
    token_file: code.ledyba.org/token
```

`setup` が書く。GitHub App は事前に GitHub 側で作り、App ID と秘密鍵を渡す。

```bash
as-character setup sakurai-koto --host github.com --app-id 1234567 --private-key ~/koto.pem
as-character setup sakurai-koto --host code.ledyba.org --email koto@example.com
```

Forgejo には GitHub App に相当する仕組みが無いので、bot は普通のユーザーアカウント + PAT になる。
`setup` は admin API でアカウントを作り、sudo で bot 名義の token を発行する。

アカウントの作成には `write:admin` スコープの token が要る。日常使いの `fgj` の token に
それを持たせずに済むよう、`AS_CHARACTER_ADMIN_TOKEN` から読む（引数にすると `ps` と
シェル履歴に残るので環境変数で渡す）。設定されていなければ `fgj auth token` を使う。

```bash
read -rs AS_CHARACTER_ADMIN_TOKEN && export AS_CHARACTER_ADMIN_TOKEN
as-character setup sakurai-koto --host code.ledyba.org --email koto@example.com
unset AS_CHARACTER_ADMIN_TOKEN
```

**Forgejo はコミットの作者リンクをメールアドレスで判定する。** `--email` に渡した
アドレスがそのまま `GIT_AUTHOR_EMAIL` になるので、bot アカウントに登録するアドレスと
コミットのアドレスは必ず一致する。

bot は対象リポジトリの collaborator でないと private リポジトリを読めず、PR も作れない
（`The target couldn't be found.` で落ちる）。`grant` で追加する。

```bash
as-character grant sakurai-koto --repo outsider-science-lab/narikiri --host code.ledyba.org
```

GitHub では App のインストールがこれに相当するので `grant` は要らない。

## そのほかのコマンド

```bash
as-character resolve sakurai-koto   # 宛先と名義の判定結果（トークンは発行しない）
as-character token   sakurai-koto   # 認証トークンを出す（値が端末に残る）
as-character grant   sakurai-koto --repo <owner>/<repo>   # Forgejo の collaborator に追加
as-character list                   # キャラクターと設定済みホスト
```

宛先の確認は `resolve` を使う。`token` は値がスクロールバックに残る。

## トークンキャッシュ

GitHub App の installation access token は1時間で切れるので、
`${XDG_CACHE_HOME:-~/.cache}/as-character/<キャラクター>/<ホスト>/<owner>.json` に置く。
`~/.claude/@characters` はマシン間で同期されるレポジトリの中なので、そこには置かない。

## ビルド

```bash
go build -o ~/.local/bin/as-character .
```

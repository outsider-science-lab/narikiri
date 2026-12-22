# コマンドに書いた宛先を、リポジトリの中でも外でも読む

`gh` と `fgj` のトークンは、起動時の環境変数でしか渡せない。そのため `narikiri run` は、コマンドを起動する前に、
どのホストの、どの `owner` を操作するのかを決める。これを宛先と呼ぶ（`cmd/root.go` の `resolveTarget`）。

git の HTTPS の認証は、宛先によらず、git が実際に接続したホストと `owner` で credential helper が選ぶ。

## 優先順

次の順に、最初に決まったものを使う。

1. `--host` / `--repo`
2. コマンドに書いた宛先
3. `origin`

- `--repo` だけを渡したときは、ホストを `origin` から補う。補えなければ 125 で止まる。
- `resolve`・`token`・`grant` はコマンドを実行しないので、2 が無い。
- `origin` から決められないとき（リポジトリの外、`origin` が無くほかの remote だけがある）は、宛先の無い `Plan` と理由の両方を返す。
  `run` と `resolve` は続け、`token` と `grant` は止まる。`run` は名義を付け、`gh` / `fgj` の認証を塞いで実行する。
  手元の操作まで止めると、ラッパーを外して実行するしかなくなるため。
- remote が 1 つだけでも、`origin` という名前でなければ宛先とは見なさない。

宛先が決まると、トークンと一緒に `GH_HOST` か、`FGJ_HOST` と `FGJ_HOSTNAME` を、そのホストに固定する。
ホストを書かないコマンドは、そこにしかつながらない。
コミットの名義も、宛先のホストのものになる。`ssh` の扱いは、宛先には関わらない（[ssh-gate.md](ssh-gate.md)）。

## 読む側と、検査する側

コマンドの引数を見る所は 2 つあり、広さが違う。

| | 役目 | 広さ | 理由 |
|---|---|---|---|
| `targetFromArgv` | 宛先を読む | 狭い。確実に読める形だけ | `origin` より優先するので、読み違えると別の宛先になる |
| `checkHostMismatch` | 宛先と違うホストを指していれば止める | 広い。書かれたかもしれないホストを拾う | 見落とすと、トークンを別のホストへ送る |

ホストは、どちらも `normalizeHost`（小文字にし、末尾の `/` を除く）で揃えてから比べる。`fgj` では、ポートが違えば別のホストとする。

### 読む形

`gh` か `fgj` を直接実行したときの、`--` より前だけを読む。

| コマンド | 形 |
|---|---|
| `gh` | `-R` / `--repo` の値（`OWNER/REPO`、`HOST/OWNER/REPO`、URL、`git@HOST:OWNER/REPO`）。ホストの先頭の `www.` は、`gh` と同じく落とす |
| `gh` | `gh api [/]repos/<owner>/<repo>…` |
| `gh` | `gh repo view X` と `gh repo clone X` の、動詞の直後の X |
| `gh` | `--hostname`。`owner` も読めたときだけ使う |
| `fgj` | `-R` / `--repo` の値が `HOST/OWNER/REPO` のときのホスト |
| `fgj` | `--hostname` |
| `fgj` | `fgj api http(s)://HOST/…` |

- `gh` はホストと `owner` を、`fgj` はホストだけを読む。トークンの単位が、それぞれ `owner` とホストだから。
- 省かれたホストは、`gh` なら `github.com`。`fgj` なら推測せず、`origin` に任せる。
- 形の合わない値は飛ばす。`-b "-R を直す"` のような本文が、先に読めた宛先を消さないように。
- `-bRelease/notes` のように、R の後ろにも続くまとめ書きは読まない。`-b` の値と見分けられない。
- 環境変数の `GH_REPO`・`GH_HOST`・`FGJ_HOST` と、`bash -c '…'` や `env gh …` の中は読まない。

### 検査するもの

| 実行するコマンド | 見るもの |
|---|---|
| `fgj` | `--hostname`、`-R HOST/…`、`api` に渡した URL |
| `gh` | `--hostname`。加えて、`-R` の値、各引数の先頭（`--name=` と `-x=` は飛ばす）、環境変数 `GH_REPO` のうち、`*.ghe.com` と `github.localhost` を指すもの |
| それ以外 | `gh` / `fgj` を起動するものかもしれない引数より後ろの `--hostname` |

- `gh` か `fgj` かは、読む側では `gh`・`fgj`（と `.exe`）だけ、検査する側では広く見る（`mentionsCLI`）。`fgj.cmd`、`fgj-dev`、`my-gh` のような名前と、
  `bash -c 'fgj "$@"' _ …` のようなスクリプトにも当てる。`docker run` の `-e GH_TOKEN` や `-e GH_DEBUG=1` のような、環境変数だけの引数には当てない。
- 関係の無いコマンドでも、`docker run --name gh-runner --hostname web` のように、`gh` / `fgj` と読める引数の後ろに `--hostname` があると止まる。
  `--hostname` を先に書けば通る。
- `gh` で見るホストが 2 つだけなのは、`github.com` のほかに `GH_TOKEN` が送られるのがそこだけだから。
  ほかのホストには `GH_ENTERPRISE_TOKEN` が送られ、それは塞いである。
- 塞いだ値しか渡らない組み合わせ（宛先が Forgejo のときの `gh` など）でも、ホストがずれていれば止める。エラーの文では、トークンを送ってしまうときと区別する。
- `docker run --hostname web`、`grep fgj -R a/b/c` のような、関係の無いコマンドは止めない。
- 使えるトークンが無いときは検査しない。渡るのは塞いだ値だけで、漏れるものが無い。

## App が無いときは、`origin` に戻す

GitHub のリポジトリの中から `gh api repos/cli/cli` のように、App の無い `owner` の公開リポジトリを読む使い方がある。
その `owner` のトークンは取れないので、`origin` のトークンで実行し、そのことを知らせる（`envFromOrigin`）。

- 戻すのは、`--host` / `--repo` が無く、App が無いと確かめられ、`origin` が同じホストの別の `owner` で、そのトークンを取れたときだけ。
- GitHub に届かなかったときは戻さない。App があるかもしれないのに、別の `owner` のトークンで実行することになる。
- トークンを渡すホストは変わらない。使うのは、`origin` だけで決めたときと同じトークン。
- 戻せなければ、`gh` の認証を塞ぎ、公開の情報を読む方法と App の入れ方を知らせる。直接の `gh` は覚え書きを読まないので、App を入れた後は、同じコマンドをやり直せばよい。

## 止められないもの

- スクリプト・エイリアス・拡張の中や、`gh` / `fgj` と分からない別名で、別のホストを指す `fgj` と、`*.ghe.com` を指す `gh`。narikiri からは、関係の無いコマンドと見分けられない。
- `timeout 30 fgj -R <別のホスト>/…` のように、ほかのコマンドから起動する `fgj` の `-R` と URL。`*.ghe.com` を指す `gh` も、`--hostname` のほかは同じ。
  `grep fgj -R a/b/c` と見分けられない。

`fgj` は `FGJ_TOKEN` をどのホストにも送るので、環境変数で渡す方式では塞げない。設定の置き場を指定できれば、
ホストの決まったトークンを渡せる（[ledyba/fgj-dev#20](https://code.ledyba.org/ledyba/fgj-dev/issues/20)）。

## 採らなかった案

- **`origin` が無いときだけ、コマンドから読む。** 別のフォージのリポジトリの中の `gh -R` と `fgj -R` が使えない。
  `Plan` を 2 回作る分岐も要る。
- **サブコマンドごとに全部のフラグを定義して読む。** 表が大きく、`gh` の更新で古くなる。知らないフラグの扱いを誤ると、宛先を見落とす。
- **フラグだけを読み、位置引数は読まない。** `gh api repos/…` と `gh repo view` に、`--host` と `--repo` を二重に書くことになる。
- **宛先を決められないときは止める。** `status` や `commit` まで止まる。

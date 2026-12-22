# git の ssh を、人間の鍵で通さない

キャラクターの認証はトークンだけで、SSH 鍵は持たない。git が `ssh` でつなぐと、手元にある人間の鍵で通り、
フォージには人間の操作として残る。`narikiri run` は、次の 2 段でこれを防ぐ。

1. **読み替え**: 設定のあるホストへの `ssh` の URL を、`url.https://<ホスト>/.insteadOf` で HTTPS にする。認証は credential helper が bot のトークンで行う。
2. **関門**: それでも残った `ssh` を、隠しサブコマンド `narikiri ssh-gate` が判定する。通すのは、フォージでない `origin` 自身への接続だけ。

どちらも、ホストの設定があるかどうかだけで決め、起動時にトークンを取れたかどうかは見ない。
取れていなくても、git がつなぐときに credential helper が取り直す。

## 読み替え

設定は `GIT_CONFIG_*` で渡し、`.git/config` にもグローバル設定にも書かない（`forge.HTTPSRewrites`）。
`insteadOf` は前方一致なので、URL の書き方ごとに登録する。

- 決まった形: `ssh://git@H/`、`ssh://git@H:22/`、`ssh://H/`、`ssh://H:22/`、`git@H:`、`git@H:/`、`H:`、`H:/`。
  `git@H:/` が別に要るのは、`git@H:` だけだと `git@H:/owner/repo` が `https://H//owner/repo` になるため。
- 拾う形: ほかのポートやユーザー名は設定に無いので、`git remote -v` に出る全 remote の URL と、コマンドの引数のうち
  全体が `ssh` の URL になっているものから、パスの手前までを書いてあるとおりに拾う。

git は、書き換えを 1 回だけ行う。長い一致が勝ち、同じ長さなら先に読んだものが勝つ。設定ファイルは環境変数より先に読まれるので、

- 利用者は、同じ書き出しの規則で narikiri の読み替えを上書きできる（HTTPS を提供しないホストで使う）。
- 利用者の規則が HTTPS を `ssh` に戻すこともある。読み替えだけでは防げないので、関門が要る。

親の `git -c` の設定は、`GIT_CONFIG_PARAMETERS` で届き、`GIT_CONFIG_COUNT` より後に読まれる。`credential.helper` のリセットが
入っていると narikiri のヘルパーまで消えるので、親に `GIT_CONFIG_PARAMETERS` があれば、その末尾にも credential の設定を足す。
読み替えの設定は足さない。効かなくても、関門が止める。

## 関門

### 判定の順番

1. `ssh` の引数を読めなければ止める。受け付けるのは、git が渡すもの（`-o SendEnv=…`、`-p`、`-P`、`-4`、`-6`、`-batch`）だけ。
   知らないオプションは、接続先を変えるもの（`-o ProxyCommand` など）かもしれない。
2. 接続先が、設定ファイルにあるどれかのキャラクターのホストなら止める。`origin` であっても通さない。
3. 起動時に読んだ、フォージでない `origin` と、接続先（`user@host`）・ポート・リポジトリのパスが一致すれば通す。
4. それ以外は止める。設定ファイルを読めないときと、narikiri を起動できないときも止まる。

### `GIT_SSH_COMMAND` の形

```sh
narikiri_ssh() { '<narikiri>' --config '<設定>' ssh-gate '<名前>' --origin '<URL>' -- "$@" </dev/null || exit; eval '<手元の ssh> "$@"'; }; narikiri_ssh
```

- **通してよい `origin` は、起動時に決めて渡す。** git は `ssh` を呼ぶときに `GIT_DIR` や `GIT_CONFIG_COUNT` を環境から消すので、
  関門の中で読み直すと違う答えになる。値は `git remote -v` から読む。利用者の書き換えが済んだ、git が実際に使う URL が出る。
  `--host` と `--repo` は `gh` / `fgj` の宛先を決めるもので、`origin` が何かを変えないので、関門には関わらない。
- **関門は判定だけをし、`ssh` は起動しない。** 手元の `ssh` の値（`GIT_SSH_COMMAND` や `core.sshCommand`）は sh の断片なので、
  git が起動した sh にそのまま実行させる。通してよい `origin` が無ければ、`eval …` の代わりに `exit 1` が入る。
- 関門の標準出力は git の通信路なので、何も書かない。

### `GIT_SSH_VARIANT`

git は、`ssh` の種類（ポートの渡し方など）をコマンドの名前から決める。関門の名前からは決められず、
探りの呼び出し（`-G`）が失敗すると、ポート付きの URL は関門に届く前に止まり、理由が出ない。そこで、種類を必ず明示する。
通してよい `origin` があれば手元の `ssh` に合わせ、無ければ `ssh` にする。
名前が `plink` と `tortoiseplink` でないものは、`ssh` と見なす。

### 入れ子

`narikiri run` の中の `narikiri run` は、そこの `origin` を読んで、関門を入れ直す。
利用者が親の環境に入れた `GIT_SSH_COMMAND` と `GIT_SSH_VARIANT` は、`NARIKIRI_SSH_COMMAND` と `NARIKIRI_SSH_VARIANT` に控える。
親の値が関門か、README の「付け忘れを止める」の塞ぎなら、書き出しで見分けて、控えたほうを使う。
`core.sshCommand` の値は控えない。内側は別のリポジトリかもしれないので、そこで読む。

## 採らなかった案

- **読み替えだけにする。** 利用者の `insteadOf` / `pushInsteadOf` が `ssh` に戻すと、人間の鍵で通る。
- **`ssh` を固定で塞ぐ。** 接続先を見ないので、フォージでない `origin` を通せないか、全部を通すかになる。
- **関門が `ssh` も起動する。** 手元の `ssh` の値は sh の断片なので、narikiri が sh を探して渡し直すことになる。
- **キャラクターごとに SSH 鍵を持つ。** フォージへの公開鍵の登録と、鍵の管理が増える。

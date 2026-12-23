# narikiri

キャラクター（GitHub App / Forgejo の bot アカウント）の認証とコミット名義を、
そのコマンドのプロセス限定で設定して `git` / `gh` / `fgj` を実行するラッパー。

```bash
narikiri run sakurai-koto -- git commit -m "..."
narikiri run sakurai-koto -- gh pr create
narikiri run sakurai-koto -- fgj pr create
```

`.git/config` にもグローバル設定にも書き込まないので、同じリポジトリを人間や
他のエージェントが同時に触っても名義と認証が混ざらない。

## `run` の終了コード

`narikiri run` は、実行したコマンドの終了コードをそのまま返す。
Windows では、シグナルで終わった Git Bash のコマンドの終了コードだけは、Git Bash で直接呼んだときと同じ 128 + 番号（Ctrl+C なら 130）に直して返す。
コマンドを実行できなかったときは、次の番号になる。

| 終了コード | 意味 |
|---|---|
| 125 | narikiri 自身の失敗（設定が読めない、未設定のキャラクター、引数やフラグの誤り、`--repo` だけを渡してホストを決められない、ホストのずれで止めた、親の `GIT_CONFIG_*` が壊れている、など） |
| 126 | コマンドは見つかったが起動できない（実行できる形式でない、実行権が無い、カレントディレクトリの実行ファイルを名前だけで指した、など） |
| 127 | コマンドが見つからない。`PATH` にある同じ名前のファイルに実行権が無いときと、Windows で拡張子の無いファイルを指したときも含む（スクリプトは `bash <スクリプト>` の形で渡す） |

コマンド自身が 125〜127 で終わったときは、番号だけでは区別できない。ほかのサブコマンドの失敗は 1。

トークンを用意できないだけなら 125 にはならない。警告を出してコマンドを実行し、その終了コードを返す。

### Windows での動き

Linux と macOS では、narikiri のプロセスがそのままコマンドに置き換わる。Windows では置き換えられないので、
narikiri がコマンドの親として残り、次のように動く。仕組みは [docs/design/windows-exec.md](docs/design/windows-exec.md) にある。

- **引数**は、Git Bash の `bash` などにも、`*.md` や `{a,b}` を展開させずにそのまま届く。
  `cmd.exe`・`wsl.exe`・`.cmd`・`.bat` と、WSL の入口の `bash.exe`（`System32` や `WindowsApps` にあるもの）は例外で、
  コマンドラインを独自の規則で読むので、手を加えずに渡す。
  Git Bash のプログラムには、空白か記号のある引数は 8,186 字までしか届かず、エラーも出ない。長い本文は、標準入力かファイルで渡す
- **強制終了**: narikiri だけを強制終了しても、中のコマンドと、そこから起動したもの（切り離して起動したサーバーやブラウザーも含む）が終わる
- **常駐プロセス**: コマンドが自分で終わったときは、コマンドが残したプロセス（git の fsmonitor など）は動き続ける
- **Ctrl+C**: narikiri はコマンドの終了を待ち、その終了コードを返す。
  ウィンドウを出すだけのプログラム（GUI）のように、コンソールにつながらないコマンドには Ctrl+C が届かないので、そのプログラムを閉じるまで待つ
- ジョブオブジェクトから抜ける指定（`CREATE_BREAKAWAY_FROM_JOB`）でプロセスを起動するコマンドは、
  「アクセスが拒否されました」（エラー 5）で失敗することがある

## インストール

[GitHub のリリース](https://github.com/outsider-science-lab/narikiri/releases/latest)に、
Linux・macOS・Windows のバイナリと入れ方がある。入れたあとは `narikiri selfupgrade` で最新リリースに更新できる。

## 宛先の判定

宛先は、`narikiri run` の `--host` / `--repo`、コマンドに書いた宛先、`origin` の順に、最初に決まったものを使い、
ホストごとに認証を切り替える。仕組みは [docs/design/target.md](docs/design/target.md) にある。

コマンドから読むのは、`gh` / `fgj` を直接実行したときの次の形だけ。

- `gh`: `-R [<ホスト>/]<owner>/<repo>`（URL でもよい）、`gh api repos/<owner>/<repo>/…`、`gh repo view|clone <owner>/<repo>`（動詞のすぐ後ろに書いたもの）。
  ホストを省くと、`--hostname <ホスト>`、それも無ければ `github.com`
- `fgj`: `-R <ホスト>/<owner>/<repo>`、`--hostname <ホスト>`、`fgj api https://<ホスト>/…`。ホストが無ければ `origin`

`gh` で指した `owner` に App が無く、`origin` も GitHub なら、`origin` のトークンで実行して知らせる（公開の情報を読むため）。
`origin` が GitHub でなければ、`narikiri run` に `--host github.com --repo <App のある owner>/<repo>` を付けると、公開の情報を読める。

| 宛先 | 注入するもの |
|---|---|
| GitHub App を設定したホスト | `GH_TOKEN`（installation access token）/ `GH_HOST` + bot 名義 |
| Forgejo を設定したホスト | `FGJ_TOKEN` / `FGJ_HOST`（bot の PAT）+ bot 名義 |
| 設定の無いホスト | コミット名義のみ（`fallback_identity`）と警告 |
| `owner/repo` の形にならない URL（SSH のパスなど） | コミット名義のみ（`fallback_identity`） |
| 宛先なし（git リポジトリの外・`origin` が無い） | コミット名義のみ（`fallback_identity`） |

フォージ上のリポジトリなのにトークンを用意できない場合（ホストの設定が無い、GitHub App が入っていない、
通信できないなど）も、止めずに名義だけを付けて実行する。`commit` や `rebase` のような手元の操作まで止めると、
ラッパーを外して実行するしかなくなるため。足りないものは警告として標準エラー出力に出す。
GitHub のトークンの取得を待つのは 5 秒まで。`narikiri run <キャラクター> -- gh …` のように `gh` を直接実行するときだけ、30 秒まで待つ。
スクリプトの中で `gh` を呼ぶときも、待つのは 5 秒まで。回線が遅くて足りなければ、先に `narikiri run <キャラクター> -- gh --version` を 1 回実行する。取れたトークンは、その後のスクリプトでも使われる。
警告が別の宛先（`git -C`、`--host` / `--repo` など）で出たなら、案内の `narikiri run <キャラクター> -- gh --version` は、そのリポジトリの中で実行するか、同じ `--host` と `--repo` を付けて実行する。
取れなかったことは短い間覚えておき、続けて呼んでも待たせない（[トークンキャッシュ](#トークンキャッシュ)）。
git の認証は、接続するときに取り直す。ホストの設定が無ければ使えるトークンも無いので、`ssh` と、認証の要る HTTPS の接続は止まる。

`git` に `-C`・`--git-dir`・`--work-tree` を渡したときは、それが指すリポジトリの `origin` で判定する。

宛先なしのときも、git は使える。認証は接続先で選ぶので（後述）、`clone` はリポジトリの外からそのまま実行できる。

```bash
narikiri run sakurai-koto -- git clone https://code.ledyba.org/<owner>/<repo>.git
```

`gh` / `fgj` も、コマンドに宛先を書けばリポジトリの外から実行できる。

```bash
narikiri run sakurai-koto -- fgj issue list -R code.ledyba.org/<owner>/<repo>
narikiri run sakurai-koto -- gh issue list -R <owner>/<repo>
```

宛先を上の形で書けないコマンドと、スクリプトの中で `gh` / `fgj` を呼ぶときは、`narikiri run` に `--host <ホスト>` と `--repo <owner>/<repo>` を渡す。
GitHub のトークンは `owner` ごとに違うので、`--host github.com` には `--repo` も要る。

リポジトリの外で宛先を決められなければ、認証を塞いだことを警告として標準エラー出力に出す。

`origin` が無くほかの remote だけがあるリポジトリでは、どれが宛先か決められないので、同じく警告を出し、宛先なしとして扱う。
手元の操作は `fallback_identity` の名義で動く。`gh` / `fgj` と、人間の鍵を使う `ssh` は塞がれる。
HTTPS の git は、接続先で認証を選ぶので、bot のトークンで通る。

使えるトークンが無い枠（`GH_TOKEN` / `GH_ENTERPRISE_TOKEN` / `FGJ_TOKEN`）には、無効な値
`narikiri-blocked` を入れる。
空けておくと `gh` / `fgj` が自分の設定ファイルにある人間のトークンを使い、
bot のつもりの操作が人間の名義で残ってしまうため。

宛先を決められないときと、フォージ無しのリポジトリでは `gh` / `fgj` が、GitHub のリポジトリの中ではホストを書かない `fgj` が、認証エラーになる。

bot のトークンを別のホストへ送らないよう、`gh` / `fgj` の指すホストが宛先とずれていたら、実行前に止める。見るのは次のもの。

- `gh` / `fgj` の `--hostname`
- `fgj` の `-R HOST/OWNER/REPO` と、`fgj api` に渡した URL
- `gh` の引数と環境変数 `GH_REPO` が指す `*.ghe.com` と `github.localhost`（`gh` は、`github.com` のほかに、ここにも `GH_TOKEN` を送る）

`fgj.cmd` や `fgj-dev` のように、`gh` / `fgj` と分かる名前なら同じに見る。

環境変数 `FGJ_HOSTNAME` と `GH_HOST` は宛先のホストで上書きする。

次のものは止められない。`fgj` は、環境変数で受け取ったトークンをどのホストにも送る（[ledyba/fgj-dev#20](https://code.ledyba.org/ledyba/fgj-dev/issues/20)）。

- スクリプト・エイリアス・拡張の中や、`gh` / `fgj` と分からない別名で、別のホストを指す `fgj` と、`*.ghe.com` を指す `gh`
- `timeout 30 fgj -R <別のホスト>/<owner>/<repo>` のように、ほかのコマンドから起動する `fgj` の `-R` と URL。`*.ghe.com` を指す `gh` も、`--hostname` のほかは同じ

git の認証だけは、上の判定によらず、git が実際に接続したホストと `owner` で選ぶ。
`narikiri run sakurai-koto -- make release` のようなスクリプトの中で別のリポジトリに触っても、
そのリポジトリのトークンを使い、別のホストには送らない。
渡せるトークンが無ければ、理由を標準エラー出力に出して git を止める。人間の資格情報は聞きに行かない。
見るのはホスト名だけなので、同じホスト名ならポートが違っても、暗号化しない `http://` でもトークンを送る。
`gh repo clone` のように `gh` が中で起動する git の認証は、接続先ではなく、起動時の `GH_TOKEN` で決まる。

次の認証は塞がない。手元の設定がそのまま使われる。

- `~/.netrc`、URL に埋め込んだ資格情報（`url.<base>.insteadOf` で書き換わる場合も含む）、`http.<url>.extraHeader`
- 設定に無い名前（`~/.ssh/config` の別名、IP アドレス、別のホスト名）でフォージを指し、`owner/repo` の形でもない `origin` の SSH 鍵。
  フォージでない `origin` と見分けられない
- `git` を通さずに呼んだ `ssh`・`scp` と、libgit2 を使うツールの SSH 鍵
- スクリプトの中で `GIT_SSH_COMMAND` を入れ直した後の SSH 鍵
- スクリプトの中で `GIT_CONFIG_COUNT` を消した後の、HTTPS の資格情報（`unset $(git rev-parse --local-env-vars)` も含む）。`ssh` は止まる
- `narikiri run` に渡した git や、スクリプトの中の git に `-c credential.helper=` を付けて、narikiri のヘルパーを消したときの、HTTPS の資格情報

GitHub App のインストール ID は設定に持たない。`owner` から実行時に引くので、
App を新しい org に入れても設定を触らずにそこで動く。
入れる直前に「App が無い」と確かめていれば、`gh` を直接実行するときと git の HTTPS の認証を除いて、動くまで最長 10 分かかる。
`narikiri run <キャラクター> -- gh --version` を 1 回実行すれば、その後はすぐ動く。

親の環境が `GIT_CONFIG_COUNT` などで渡した git の設定は残り、narikiri の分はその後ろに付く。親の credential helper は使わない。
親の `GIT_CONFIG_*` が壊れている（数でない、`GIT_CONFIG_KEY_<n>` が足りない、設定の名前になっていない、など）と、git がどこでも動かないので、実行前に 125 で止まる。
親の `git -c`（`GIT_CONFIG_PARAMETERS` で届く。フックや `rebase --exec` の中など）も同じに扱う。

### 別のリポジトリでコミットする

コミット名義と `gh` / `fgj` のトークンは、`narikiri run` を起動したときに 1 度だけ決まる。中のコマンドが別のリポジトリに
移っても変わらないので、移った先のコミットにも、起動した場所の名義が付く。名義はホストごとに持つので、コミットで違いが出るのは、
2 つのリポジトリのホストが違うとき。そのときは、次のどちらかで書く。`gh` のトークンは `owner` ごとに違うので、
`gh` は `owner` が違うだけでも、移ってから `narikiri run` を呼ぶ。

```bash
narikiri run sakurai-koto -- git -C ../other commit -m "..."      # 指した先の origin で決まる
cd ../other && narikiri run sakurai-koto -- git commit -m "..."   # 移ってから narikiri run を呼ぶ
```

`narikiri run sakurai-koto -- bash -c 'cd ../other && git commit -m "..."'` では、元のリポジトリの名義になる。
名義は環境変数で渡していて、途中で変えるには git の実行に割り込む仕組みが要るため、この動きにしている。

### `ssh` の URL

人間の SSH 鍵で通ってしまわないよう、git の `ssh` の接続は次のように扱う。仕組みは [docs/design/ssh-gate.md](docs/design/ssh-gate.md) にある。

| 接続先 | 動作 |
|---|---|
| キャラクターに設定のあるホスト | HTTPS に読み替え、bot のトークンでつなぐ。`origin` 以外の remote、コマンドに渡した URL、submodule も同じ |
| どのキャラクターにも設定の無いホストにある、`owner/repo` の形でない `origin` 自身（`backup:/srv/git/x` など。`pushurl` も含む） | 手元の `ssh` でつなぐ（`GIT_SSH_COMMAND`、`core.sshCommand`、`GIT_SSH` も効く） |
| それ以外 | 止めて、理由と直し方を出す |

`narikiri run` の中では、`git remote -v` に読み替えた後の HTTPS の URL が出る。`.git/config` の URL は変わらない。

次のものは止まる。

- bot が読めない非公開リポジトリ。`Repository not found` になる。Forgejo では `narikiri grant` で bot を足し、GitHub では App を入れる
- `owner/repo` と読める形の、フォージでない `origin`（`ssh://backup/srv/x`、`backup:~/x.git` など）。`backup:/srv/x` のように
  `<ホスト>:/<絶対パス>` の形で書けば、手元の `ssh` でつなぐ。ポートが要るなら `[backup:2222]:/srv/x` と書く
- フォージでない remote のうち、`origin` でないもの（`git push backup` など）。その remote を `origin` にしたリポジトリから実行する
- フォージでない `origin` の submodule。`origin` とパスが違うため
- フォージでない `origin` の Git LFS。`git-lfs` は、止まった理由を見せないことがある
- 自分の git の設定の `insteadOf` か `pushInsteadOf` が、設定のあるホストの HTTPS の URL を `ssh` に書き換えているとき。その規則を外す
- submodule にだけ書かれた、設定のあるホストのポート付きの URL など。`origin` が HTTPS で、`.gitmodules` が
  `ssh://git@<ホスト>:2222/…` のときに当たる（`origin` も同じ書き出しなら読み替わる）。エラーに出る
  `narikiri run <名前> -- git -c url.….insteadOf=…` の形で実行する

HTTPS を提供しないホストや、443 以外のポートで提供するホストでは、自分の git の設定にその URL を書く。
同じ書き出しの規則は、利用者のものが narikiri のものより優先される。前方一致なので、使っている URL の形ごとに要る。

```bash
git config --global --add url.http://git.example.com:3000/.insteadOf ssh://git@git.example.com/
git config --global --add url.http://git.example.com:3000/.insteadOf ssh://git@git.example.com:2222/
git config --global --add url.http://git.example.com:3000/.insteadOf git@git.example.com:
```

## 付け忘れを止める

`narikiri run` を付けずに実行した `git` / `gh` / `fgj` は、人間の名義と認証で動く。
AI エージェントの環境変数に次の値を入れておくと、付け忘れた操作は失敗し、`narikiri run` を付けたときだけ
キャラクターの名義と認証に置き換わる。

Claude Code では、`~/.claude/settings.json` の `env` に書く。

```json
{
  "GIT_AUTHOR_NAME": "",
  "GIT_AUTHOR_EMAIL": "narikiri run キャラクター -- git … の形で実行する",
  "GIT_COMMITTER_NAME": "",
  "GIT_COMMITTER_EMAIL": "narikiri run キャラクター -- git … の形で実行する",
  "GH_TOKEN": "narikiri-blocked",
  "GH_ENTERPRISE_TOKEN": "narikiri-blocked",
  "FGJ_TOKEN": "narikiri-blocked",
  "GIT_SSH_COMMAND": "f() { echo \"narikiri: narikiri run キャラクター -- git … の形で実行する\" >&2; exit 1; }; f",
  "GIT_SSH_VARIANT": "ssh",
  "GIT_CONFIG_COUNT": "2",
  "GIT_CONFIG_KEY_0": "credential.helper",
  "GIT_CONFIG_VALUE_0": "",
  "GIT_CONFIG_KEY_1": "credential.helper",
  "GIT_CONFIG_VALUE_1": "!f() { echo \"narikiri: narikiri run キャラクター -- git … の形で実行する\" >&2; echo quit=1; }; f"
}
```

Codex では、同じ値を `~/.codex/config.toml` に書く。`shell_environment_policy` の `filters` の `include` か
`include_only` で残す変数を絞っている場合は、ここに挙げた名前も加える（一致しない変数は、`set` で入れたものも取り除かれる）。

```toml
[shell_environment_policy.set]
GIT_AUTHOR_NAME = ""
GIT_AUTHOR_EMAIL = "narikiri run キャラクター -- git … の形で実行する"
GIT_COMMITTER_NAME = ""
GIT_COMMITTER_EMAIL = "narikiri run キャラクター -- git … の形で実行する"
GH_TOKEN = "narikiri-blocked"
GH_ENTERPRISE_TOKEN = "narikiri-blocked"
FGJ_TOKEN = "narikiri-blocked"
GIT_SSH_COMMAND = "f() { echo \"narikiri: narikiri run キャラクター -- git … の形で実行する\" >&2; exit 1; }; f"
GIT_SSH_VARIANT = "ssh"
GIT_CONFIG_COUNT = "2"
GIT_CONFIG_KEY_0 = "credential.helper"
GIT_CONFIG_VALUE_0 = ""
GIT_CONFIG_KEY_1 = "credential.helper"
GIT_CONFIG_VALUE_1 = "!f() { echo \"narikiri: narikiri run キャラクター -- git … の形で実行する\" >&2; echo quit=1; }; f"
```

- 止まるもの: コミットを作る操作（`commit`・`merge`・`rebase`・`stash` など）、`ssh` の接続、HTTPS の認証、`gh` / `fgj`
- 動くもの: `status`・`diff`・`log`・`switch` など、名義も認証も使わない操作と、認証の要らない HTTPS の fetch

名前が空だと、git は `user.name` の設定があってもコミットを拒み、エラーにメールアドレスの欄を出す。そこに直し方を書いてある。
同じ理由で、自分でコミットを作るテストやスクリプトも、一時リポジトリに `user.name` を設定していても止まる。
`GIT_SSH_COMMAND` の `f() { echo "narikiri: ` という書き出しは変えない。`narikiri run` は、これを見て、
利用者の `ssh` の設定ではないと判断し、接続先を見て通すかを決める関門に入れ替える。

付け忘れて止まったら、`narikiri run` を付けて同じコマンドをやり直す。途中の状態が残る次の操作だけは、続け方が違う。

| 止まった操作 | 続け方 |
|---|---|
| 始めたばかりの `rebase`・`pull --rebase` | `git rebase --abort` で戻してから、`narikiri run` を付けてやり直す |
| `cherry-pick` | `narikiri run` を付けて `git cherry-pick --continue` |
| `revert` | 取り消す変更がステージに残っているので、`narikiri run` を付けて `git commit --no-edit`。複数のコミットを指定していたら、続けて `git revert --continue` も同じように付けて実行する |

競合を直した後の `git rebase --continue` で付け忘れたときは、`--abort` しない（直した内容が消える）。
`narikiri run` を付けて `--continue` をやり直す。

次のものは塞げず、手元の設定がそのまま使われる。

- `~/.netrc`、URL に埋め込んだ資格情報、`http.<url>.extraHeader`
- git 用の環境変数を消すスクリプト（`unset $(git rev-parse --local-env-vars)` など）の中の、HTTPS の認証
- Windows から `wsl` で実行したコマンド（環境変数が WSL の中に届かない）

## 設定

`${XDG_CONFIG_HOME:-~/.config}/narikiri/config.yaml`（`--config` で変えられる。Windows でも `%AppData%` ではなくこちらを見る）:

```yaml
characters:
  sakurai-koto:
    # origin がフォージでないか、設定の無いホストのリポジトリで使う名義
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
        private_key: |
          -----BEGIN RSA PRIVATE KEY-----
          ...
          -----END RSA PRIVATE KEY-----

      code.ledyba.org:
        kind: forgejo
        login: sakurai-koto
        user_id: 7
        email: koto@example.com
        token: gto_xxxxxxxx
```

### 設定ファイルの権限

秘密鍵と PAT の値そのものが入るので、所有者だけが読める形で置く。narikiri がディレクトリとファイルを作るときにそう設定し、読むときにも確かめる。

- POSIX: ファイル 0600 / ディレクトリ 0700
- Windows: 所有者・SYSTEM・Administrators だけを許し、継承を切った DACL。ディレクトリには
  `(OI)(CI)` を付けるので、あとから中に作られたファイルにも継承される

他のユーザーから読める状態になっているか、読めないと確かめられなければ、`setup` を含めどのコマンドも直し方
（`chmod` / `icacls`）を示して止まる。
Windows で緩さの原因が親ディレクトリからの継承なら、エラーがディレクトリを直す
`icacls` も併せて示す（ファイルだけ直しても次の同期で戻るため）。
権限が変わった事に心当たりがあれば、これらのコマンドを使って直す。`config.yaml` を消して `setup` で作り直してもよい。

### ローカルキャラクター

`setup` を実行する時に `--host` を省略すると、フォージには触らず `fallback_identity` だけを `--name`/`--email` から直接設定する（フォージを使わない、ローカル専用のキャラクター向け）。

```bash
narikiri setup sakurai-koto --name "sakurai-koto[bot]" --email "123456789+sakurai-koto[bot]@users.noreply.github.com"
```

### bot の権限

GitHub App の権限、Forgejo の token のスコープ、collaborator の権限は、[docs/permissions.md](docs/permissions.md) にまとめてある。
要る権限の一覧と、確かめる・付ける・変える・取り消す手順がある。

### Github App

GitHub App は事前に GitHub 側で作り、App ID と秘密鍵を渡す。

```bash
narikiri setup sakurai-koto --host github.com --app-id 1234567 --private-key ~/koto.pem
narikiri setup sakurai-koto --host code.ledyba.org --email koto@example.com
```

### Forgejo bot用アカウント

Forgejo には GitHub App に相当する仕組みが無いので、bot は普通のユーザーアカウント + PAT になる。
`setup` は admin API でアカウントを用意し、bot 名義の token を発行する。

#### アカウント作成

サイトの管理者の、`write:admin` と `read:user` スコープの token が要る。
`setup token` で、ホストごとに保存しておく。token は端末で聞かれる（パイプで渡せば 1 行目を読む）。管理者のパスワードは要らない。

**設定ファイルのディレクトリを git などで同期しているなら、先に `admin_config.yaml` を除いておく。** サイト全体を操作できる token が入る。
`git check-ignore -q admin_config.yaml` が 0 で終われば、除けている。

```bash
narikiri setup token --host code.ledyba.org
narikiri setup sakurai-koto --host code.ledyba.org --email koto@example.com
```

- 保存先は、`config.yaml` と同じディレクトリの `admin_config.yaml`。権限の扱いは [`config.yaml` と同じ](#設定ファイルの権限)
- 保存したくなければ、環境変数 `NARIKIRI_ADMIN_TOKEN` で渡す。両方あれば、環境変数を使う
- `fgj` の設定にある token は使わない。日常使いの token に、管理者の権限を持たせずに済む

`setup` は、次の順に行う。

1. アカウントが無ければ、ランダムなパスワードで作る
2. bot の token を発行し、設定ファイルに書く
3. 設定ファイルにあった前の token を消す。ほかの token（別の PC で発行したものなど）は残す

- Forgejo は v16 以降が要る。それより古いと、管理者の token で bot の token を発行する API が無い
- アイコンの設定などで bot としてログインするときは、`--show-password` を付ける。**bot のパスワードをランダムな値に変えて**
  端末に出し、Enter を押すと画面から消える。付けなければ、今あるアカウントのパスワードは変えない
- 人間のアカウントを触らないように、管理者のアカウントと、登録されているアドレスが `--email` と違うアカウントは拒む

**Forgejo はコミットの作者リンクをメールアドレスで判定する。** `--email` に渡した
アドレスがそのまま `GIT_AUTHOR_EMAIL` になるので、bot アカウントに登録するアドレスと
コミットのアドレスは必ず一致する。

#### コラボレーターとして追加

bot は対象リポジトリの collaborator でないと private リポジトリを読めず、PR も作れない
（`The target couldn't be found.` で落ちる）。`grant` で追加する。

```bash
narikiri grant sakurai-koto --repo outsider-science-lab/narikiri --host code.ledyba.org
```

GitHub では App のインストールがこれに相当するので `grant` は要らない。

## そのほかのコマンド

```bash
narikiri resolve sakurai-koto   # 宛先と名義の判定結果（トークンは発行しない）
narikiri token   sakurai-koto   # 認証トークンを出す（値が端末に残る）
narikiri grant   sakurai-koto --repo <owner>/<repo>   # Forgejo の collaborator に追加
narikiri list                   # キャラクターと設定済みホスト
narikiri setup token --host <host>   # Forgejo の管理者の token を保存
narikiri selfupgrade            # narikiri 自身を最新リリースに更新
```

宛先の確認は `resolve` を使う。`token` は値がスクロールバックに残る。
`resolve` が見るのは `--host` / `--repo` と `origin` だけで、`run` のコマンドに書いた宛先は反映しない。

## トークンキャッシュ

GitHub App の installation access token は1時間で切れるので、
`${XDG_CACHE_HOME:-~/.cache}/narikiri/<キャラクター>/<ホスト>/<owner>.json` に置く
（Windows でも `%LocalAppData%` ではなくこちらを見る）。
`~/.config/narikiri` はマシン間で同期されるレポジトリの中なので、そこには置かない。

トークンを取れなかったことも、次の 2 つは `<owner>.json` の隣の `marks/<owner>.json` に覚えておき、その間は問い合わせずにコマンドを実行する。

| 覚えること | 長さ |
|---|---|
| `owner` に App がインストールされていない | 10 分 |
| GitHub から応答が無かった | 1 分 |

- 認証が要る操作（`gh` の直接の実行、git の HTTPS の認証、`narikiri token`）は、これを見ずに問い合わせる。待つのは 30 秒まで
- トークンを取れれば、覚えたことが残っていてもトークンを使う
- `narikiri setup <キャラクター> --host <ホスト>` は、そのキャラクターのトークンも覚えたことも消す

仕組みは [docs/design/token-wait.md](docs/design/token-wait.md) にある。

## ビルド

```bash
go build -o ~/.local/bin/narikiri .
```

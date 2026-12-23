# bot の権限

キャラクターの bot に要る権限と、それを確かめ、付け、変え、取り消す手順。

- GitHub では、権限は GitHub App に付ける。App を入れたすべてのリポジトリで同じになる
- Forgejo では、token のスコープと、リポジトリごとの collaborator の権限の、両方で許された操作だけができる

## 標準の権限

**どのキャラクターにも、同じ権限を付ける。** キャラクターを足すときも、これに合わせる。

| フォージ | 付けるもの |
|---|---|
| GitHub App（Repository permissions） | Contents・Issues・Pull requests・Discussions: Read and write、Metadata: Read-only（必ず付く） |
| Forgejo の token のスコープ | `write:repository`・`write:issue`・`read:user`（`narikiri setup` が付ける） |
| Forgejo の collaborator | write（`narikiri grant` が付ける） |

役割ごとに分けないのは、分けても防げることが少ないため。どのキャラクターの認証も同じ設定ファイルにあり、
`narikiri run` に別の名前を渡せば、その権限で動く。

この権限があれば、push もマージもできる。**人間が承認するまでマージさせないようにするには、ブランチ保護を使う**（[マージを制限する](#マージを制限する)）。

## 操作ごとに要る権限

| 操作 | GitHub App | Forgejo のスコープ | Forgejo の collaborator |
|---|---|---|---|
| コードを読む・`clone`・`fetch` | Contents: read | `read:repository` | read |
| PR を読む | Pull requests: read | `read:repository` | read |
| Issue を読む | Issues: read | `read:issue` | read |
| Issue を立てる | Issues: write | `write:issue` | read |
| Issue・PR にコメントする | Issues か Pull requests: write | `write:issue` | read |
| PR を作る | Pull requests: write | `write:repository` | read |
| レビューを投稿する・Approve する | Pull requests: write | `write:repository` | read |
| `push`・ブランチの削除 | Contents: write | `write:repository` | write |
| PR をマージする | Contents: write | `write:repository` | write |
| リリースを作る | Contents: write | `write:repository` | write |
| `.github/workflows/` を変える `push` | Contents: write と Workflows: write | – | – |
| CI の結果を読む | Checks: read、Commit statuses: read | `read:repository` | read |
| GitHub Actions の実行とログを読む | Actions: read | – | – |
| GitHub Actions をやり直す | Actions: write | – | – |

- `write` は `read` を含む
- 公開リポジトリを読むだけなら、GitHub App の権限も、Forgejo の collaborator への追加も要らない。Forgejo のスコープは、公開リポジトリでも要る
- Forgejo では、Approve と push が同じスコープになる。スコープだけでは「Approve はできるが push はできない」を作れない
- 標準の権限に、Checks・Commit statuses・Actions・Workflows は入っていない。非公開リポジトリの CI の結果を読むことと、
  `.github/workflows/` を変える push は、人間が行うか、App に権限を足す

## 確かめる

### GitHub

App が求めている権限:

```bash
narikiri run <キャラクター> --host github.com --repo <owner>/<repo> -- gh api apps/<App の slug> --jq .permissions
```

`<owner>` は App を入れた owner。App に足した権限は、入れた先の owner が承認するまで効かないので、実際に使える権限とは違うことがある。
承認を待っているかどうかは、入れた先の設定の画面で見る。

- org: `https://github.com/organizations/<org>/settings/installations`
- 個人: `https://github.com/settings/installations`

操作を試して確かめるときは、非公開リポジトリを使う。公開リポジトリは、権限が無くても読める。

### Forgejo

token のスコープ（値は表示されない）:

```bash
narikiri run <キャラクター> --host <ホスト> -- fgj api users/<bot のログイン名>/tokens
```

リポジトリでの権限。応答の `permissions` の `pull` が read、`push` が write にあたる:

```bash
narikiri run <キャラクター> --host <ホスト> -- fgj api repos/<owner>/<repo>
```

## 付ける

### GitHub

1. GitHub の Settings → Developer settings → GitHub Apps で App を作り、[標準の権限](#標準の権限)を選ぶ。Webhook は使わないので、Active を外す
2. App の画面で秘密鍵を作り、App ID と一緒に渡す

   ```bash
   narikiri setup <キャラクター> --host github.com --app-id <App ID> --private-key <秘密鍵の .pem>
   ```

3. `https://github.com/apps/<App の slug>/installations/new` で、使う owner に入れる

owner を増やすときは、3 だけを行う。

### Forgejo

サイトの管理者は、次の 2 つで済む。`setup` には、`write:admin` と `read:user` スコープの token と、v16 以降の Forgejo が要る（渡し方は [README](../README.md#アカウント作成)）。

```bash
narikiri setup <キャラクター> --host <ホスト> --email <bot のメールアドレス>
narikiri grant <キャラクター> --host <ホスト> --repo <owner>/<repo>
```

`grant` は、使うリポジトリごとに 1 回行う。そのリポジトリの管理者の token が要る。

サイトの管理者でないか、Forgejo が v16 より古ければ、`setup` で token を発行できない。手で用意する。

1. bot のアカウントを登録し、その名義で Settings → Applications から、[標準の権限](#標準の権限)のスコープの token を作る
2. 名義だけの設定を作る。[設定ファイル](../README.md#設定)が無ければ、所有者だけが読める形で作られる

   ```bash
   narikiri setup <キャラクター> --name <bot のログイン名> --email <bot のメールアドレス>
   ```

3. 設定ファイルの、そのキャラクターの `forges: {}` を、次のものに置き換える。`forges` の字下げは `fallback_identity` に揃える

   ```yaml
           forges:
               <ホスト>:
                   kind: forgejo
                   login: <bot のログイン名>
                   email: <bot のメールアドレス>
                   token: <token>
   ```

4. `narikiri grant` で、リポジトリの collaborator に追加する

## 変える

### GitHub

1. App の設定の Permissions & events で権限を変え、保存する。減らした権限は、すぐに効かなくなる
2. 権限を足したときは、App を入れた owner ごとに、[上の設定の画面](#github)で承認する。承認するまでは、前の権限のまま動く
3. 発行済みのトークンを捨てる。捨てないと、足した権限が使えるまで最長 1 時間かかる

   ```bash
   narikiri setup <キャラクター> --host github.com
   ```

   捨てるのは、実行した PC にあるものだけ。ほかの PC でも使っているなら、そこでも実行する

### Forgejo

発行済みの token のスコープは変えられないので、発行し直す。`setup` をもう一度実行すると、標準のスコープの token を新しく発行し、
設定ファイルを書き換えてから、前の token を消す。

```bash
narikiri setup <キャラクター> --host <ホスト> --email <bot のメールアドレス>
```

- `--email` には、bot のアカウントに登録してあるアドレスを渡す。違うと、人間のアカウントを触らないように止まる
- bot のパスワードは変わらない。アイコンの設定などで bot としてログインするなら、`--show-password` を付ける。パスワードをランダムな値に変えて、端末に一時的に表示する
- 初めの `setup` に `--login` を付けていたら、同じものを付ける。付けないと、キャラクター名のアカウントを新しく作る

設定ファイルを複数の PC に写しているときは、写し直すまで、ほかの PC では認証に失敗する。

collaborator の権限は、`narikiri grant` で write になる。ほかの権限にするときは、リポジトリの Settings → Collaborators で変える。

## 取り消す

| したいこと | GitHub | Forgejo |
|---|---|---|
| 1 つのリポジトリから外す | App を入れた先の設定の画面で、対象のリポジトリから外す | リポジトリの Settings → Collaborators で外す |
| 認証情報が漏れた | App の画面で新しい秘密鍵を作り、`setup` に `--private-key` で渡してから、古い鍵を消す | [`setup` をやり直す](#forgejo-2)（前の token は消える） |
| キャラクターをやめる | App を削除する | bot のアカウントを、サイトの管理者が無効にするか削除する |

設定ファイルには全キャラクターの認証情報が入っている。ファイルごと漏れたら、全員の分を入れ替える。

キャラクターをやめるときは、設定ファイルからもその項目を消す。

## マージを制限する

push とマージは、どちらのフォージでも同じ権限なので、App の権限やスコープでは分けられない。`main` にブランチ保護を設定して分ける。

| したいこと | Forgejo（Settings → Branches） | GitHub（Settings → Rules） |
|---|---|---|
| 人間が承認した PR だけを、bot がマージできる | `main` への push を禁じ、必要な承認を 1 件以上にし、承認の許可リストに人間だけを入れる | マージの前に PR と、Code Owners の承認を求める。`CODEOWNERS` で、`*` の持ち主を人間にする |
| 人間だけがマージできる | マージの許可リストに人間だけを入れる | 「Restrict updates」を有効にし、Bypass list に、人間だけのチームか、Repository admin のロールを入れる |

- GitHub の Rules は、無料のプランでは公開リポジトリでしか使えない。非公開リポジトリでは、Pro・Team・Enterprise Cloud のどれかが要る
- GitHub の Bypass list には、人間を個人では入れられない。個人のリポジトリにはチームが無いので、ロールで入れる
- 必要な承認の数だけを決めると、bot どうしの Approve で足りてしまうことがある。承認できる人も人間に絞る
- bot は PR のブランチに push できる。承認の後に足されたコミットがそのままマージされないように、新しいコミットで古い承認を取り消す設定も有効にする
  （GitHub は「Dismiss stale pull request approvals when new commits are pushed」、Forgejo は「Dismiss stale approvals」）
- GitHub では、App を Bypass list に入れない

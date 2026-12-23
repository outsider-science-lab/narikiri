package cmd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	forgejo "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3"
	"github.com/google/go-github/v88/github"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

var (
	setupAppID      int64
	setupPrivateKey string
	setupLogin      string
	setupName       string
	setupEmail      string
	setupFullName   string
	setupShowPass   bool
)

var setupCmd = &cobra.Command{
	Use:   "setup <character> [--host <host>]",
	Short: "キャラクターの名義を用意する（--host 省略時はフォージ無しの名義）",
	Long: `指定したホストで、そのキャラクターが名乗るための設定を作る。

--host を省略すると、origin がフォージでないリポジトリで使う名義
（fallback_identity）を --name と --email から直接設定する。

github.com では、GitHub App の秘密鍵と app_id から slug と bot ユーザー ID を引いて
config.yaml に書く。インストール先の選択はしない（実行時に owner から引くので、
App を新しい org に入れても設定を触らずに動く）。

Forgejo では bot 用のユーザーアカウントを admin API で作り、その名義の
personal access token を発行して保存する。write:admin と read:user スコープの token が要る
（NARIKIRI_ADMIN_TOKEN か、fgj auth login で保存したもの）。やり直すと新しい token を発行し、
設定にあった前の token を消す。

token の発行にはそのアカウントのパスワードが要るので、実行するたびに bot のパスワードを
ランダムな値に変える。アイコンの設定などでログインするなら、--show-password で表示する。`,
	Example: `  narikiri setup sakurai-koto --name "sakurai-koto[bot]" --email "123456789+sakurai-koto[bot]@users.noreply.github.com"
  narikiri setup sakurai-koto --host github.com --app-id 1234567 --private-key ~/koto.pem
  narikiri setup sakurai-koto --host code.ledyba.org --email koto@example.com`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		cfg, err := config.LoadOrEmpty(configPath)
		if err != nil {
			return err
		}
		if cfg.Characters == nil {
			cfg.Characters = map[string]*config.Character{}
		}
		c := cfg.Characters[name]
		if c == nil {
			c = &config.Character{Forges: map[string]*config.Forge{}}
			cfg.Characters[name] = c
		}
		c.Name = name

		touchedForge := flagHost != ""
		if touchedForge && setupName != "" {
			return fmt.Errorf("--name は --host と一緒には使えない（フォージ上の名義は login / slug から決まる）")
		}
		if setupShowPass {
			if !touchedForge || flagHost == "github.com" {
				return fmt.Errorf("--show-password は、Forgejo の --host と一緒に使う")
			}
			// ファイルやログに残さない。発行した後では遅いので、先に確かめる。
			if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
				return fmt.Errorf("--show-password は、対話的な端末で実行する")
			}
			restore, err := enableEscapes(os.Stdout)
			if err != nil {
				return fmt.Errorf("この端末では、表示したパスワードを消せない: %w", err)
			}
			defer restore()
		}
		var botPassword string
		defer func() {
			// 途中で失敗しても、パスワードを変えた後なら出す。
			if setupShowPass && botPassword != "" {
				showPassword(os.Stdin, cmd.OutOrStdout(), botLogin(c), botPassword)
			}
		}()
		var revokeOld func()
		switch {
		case flagHost == "":
			err = setupFallback(c, setupName, setupEmail)
		case flagHost == "github.com":
			err = setupGitHub(cmd, c)
		default:
			botPassword, revokeOld, err = setupForgejo(cmd, c)
		}
		if err != nil {
			return err
		}

		if err := cfg.Save(configPath); err != nil {
			return err
		}
		if revokeOld != nil {
			revokeOld()
		}
		if touchedForge {
			// fallback_identity だけの変更は forge のトークンに影響しないので、
			// forge を触ったときだけ古いトークンを捨てる。
			cache, err := tokencache.New()
			if err != nil {
				return err
			}
			if err := cache.Clear(name); err != nil {
				return err
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s を書いたでケロ🐸\n", configPath)
		return nil
	},
}

// setupFallback は fallback_identity（origin がフォージでないリポジトリで使う名義）を設定する。
// ネットワークには触らない。
func setupFallback(c *config.Character, name, email string) error {
	if name == "" || email == "" {
		return fmt.Errorf("--host を渡さないときは --name と --email が要る（フォージを使わないキャラクターの名義）")
	}
	c.FallbackIdentity = config.Identity{Name: name, Email: email}
	return nil
}

func setupGitHub(cmd *cobra.Command, c *config.Character) error {
	f := c.Forges[flagHost]
	if f == nil {
		f = &config.Forge{Kind: config.KindGitHubApp}
		if c.Forges == nil {
			c.Forges = map[string]*config.Forge{}
		}
		c.Forges[flagHost] = f
	}

	if setupAppID != 0 {
		f.AppID = setupAppID
	}
	if setupPrivateKey != "" {
		pem, err := os.ReadFile(setupPrivateKey)
		if err != nil {
			return err
		}
		f.PrivateKey = config.NormalizePEM(string(pem))
	}
	if f.AppID == 0 || f.PrivateKey == "" {
		return fmt.Errorf("--app-id と --private-key が要る（GitHub App の設定画面から取る）")
	}

	cl, err := forge.AppClient(f)
	if err != nil {
		return err
	}
	app, _, err := cl.Apps.Get(ctx(), "")
	if err != nil {
		return fmt.Errorf("App の情報を取れない（app_id と秘密鍵が対応しているか）: %w", err)
	}
	f.Slug = app.GetSlug()
	f.ClientID = app.GetClientID()

	// bot ユーザーの ID はコミット名義の noreply アドレスに要る。
	anon, err := github.NewClient()
	if err != nil {
		return err
	}
	botID, err := fetchBotUserID(ctx(), anon, f.Slug)
	if err != nil {
		return err
	}
	f.BotUserID = botID

	if c.FallbackIdentity.IsZero() {
		c.FallbackIdentity = c.Identity(flagHost)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "GitHub App: %s[bot] (app_id=%d, bot_user_id=%d)\n", f.Slug, f.AppID, f.BotUserID)
	return nil
}

// fetchBotUserID は GitHub App の bot ユーザー（<slug>[bot]）の ID を引く。
//
// GET /users/{username} は公開エンドポイントで、App の JWT はむしろ弾かれる
// （401 Bad credentials）。JWT が使えるのは /app 系のエンドポイントだけで、
// permission の乗る先が installation 単位のため App 自身の JWT には無い（https://code.ledyba.org/outsider-science-lab/narikiri/issues/4）。
// なので cl には未認証のクライアントを渡す。
func fetchBotUserID(ctx context.Context, cl *github.Client, slug string) (int64, error) {
	bot, _, err := cl.Users.Get(ctx, slug+"[bot]")
	if err != nil {
		return 0, fmt.Errorf("bot ユーザー %s[bot] を引けない: %w", slug, err)
	}
	return bot.GetID(), nil
}

// botLogin は、setup が使う Forgejo のアカウント名を返す。
func botLogin(c *config.Character) string {
	if setupLogin != "" {
		return setupLogin
	}
	return c.Name
}

// setupForgejo は bot アカウントを用意し、token を発行して c に入れる。
//
// Forgejo は v11.0.4 (https://codeberg.org/forgejo/forgejo/issues/9070) から、token の発行を、パスワードでの
// Basic 認証でしか受け付けない。admin のパスワードと sudo では、admin が二要素認証やパスキーを使っていると
// 通らないので、bot のパスワードをランダムな値に変え、bot 自身として発行する。password は、その値。
// 変えた後に失敗したときも返す。
//
// revokeOld は、c に入っていた前の token を消す。新しい token を設定ファイルに書いた後で呼ぶ。
// 先に消すと、書けなかったときに使える token が無くなる。前の token が無ければ nil。
func setupForgejo(cmd *cobra.Command, c *config.Character) (password string, revokeOld func(), err error) {
	login := botLogin(c)
	if setupEmail == "" {
		return "", nil, fmt.Errorf("--email が要る（Forgejo はコミットの作者リンクをメールアドレスで判定するので、bot アカウントに登録するアドレスを決める必要がある）")
	}

	adminToken, err := humanToken(flagHost)
	if err != nil {
		return "", nil, err
	}
	base := apiScheme(flagHost) + "://" + flagHost
	admin, err := forgejo.NewClient(base, forgejo.SetToken(adminToken))
	if err != nil {
		// NewClient は生成時にバージョン確認で GET /version を叩く。token が無効だと
		// Forgejo は 401 のメッセージに token をそのまま含めて返す（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、
		// SDK の生メッセージは出さない。
		return "", nil, fmt.Errorf("Forgejo に接続できないか、%s の token が無効", adminTokenEnv)
	}

	out := cmd.OutOrStdout()
	password, err = randomPassword()
	if err != nil {
		return "", nil, err
	}
	mustChange := false
	user, resp, err := admin.GetUserInfo(login)
	if err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) {
		// 401 のメッセージには token が含まれるので、SDK の生メッセージは出さない。
		return "", nil, fmt.Errorf("%s のアカウントがあるかを調べられない（%s に write:admin と read:user スコープの token を入れる）", login, adminTokenEnv)
	}
	if err != nil {
		fullName := setupFullName
		if fullName == "" {
			fullName = login
		}
		user, resp, err := admin.AdminCreateUser(forgejo.CreateUserOption{
			Username:           login,
			FullName:           fullName,
			Email:              setupEmail,
			Password:           password,
			MustChangePassword: &mustChange,
		})
		if err != nil {
			// 401 のエラーメッセージには送った token がそのまま含まれる（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、
			// SDK の生メッセージは出さない。
			if resp != nil && resp.StatusCode == http.StatusUnauthorized {
				return "", nil, fmt.Errorf("bot アカウントを作れない（%s の token が無効）", adminTokenEnv)
			}
			return "", nil, fmt.Errorf("bot アカウントを作れない（%s に write:admin スコープの token を入れる）: %w", adminTokenEnv, err)
		}
		fmt.Fprintf(out, "bot アカウントを作ったでケロ🐸: %s (id=%d)\n", user.UserName, user.ID)
	} else {
		fmt.Fprintf(out, "bot アカウントは既にあるでケロ🐸: %s (id=%d)\n", user.UserName, user.ID)
		// --login の間違いで、人間のパスワードを変えない。
		if user.IsAdmin {
			return "", nil, fmt.Errorf("%s は管理者のアカウントなので、bot として使えない（setup は bot のパスワードを変える）", login)
		}
		if !strings.EqualFold(user.Email, setupEmail) {
			return "", nil, fmt.Errorf("%s に登録されているアドレスは %s で、--email と違う。別人のアカウントでなければ、--email に登録されているアドレスを渡す（setup は bot のパスワードを変える）", login, user.Email)
		}
		resp, err := admin.AdminEditUser(login, forgejo.EditUserOption{
			SourceID:           user.SourceID,
			LoginName:          user.LoginName,
			Password:           password,
			MustChangePassword: &mustChange,
		})
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusUnauthorized {
				return "", nil, fmt.Errorf("bot のパスワードを変えられない（%s の token が無効）", adminTokenEnv)
			}
			return "", nil, fmt.Errorf("bot のパスワードを変えられない（%s に write:admin スコープの token を入れる）: %w", adminTokenEnv, err)
		}
		fmt.Fprintln(out, "bot のパスワードを新しくしたでケロ🐸")
		if !setupShowPass {
			fmt.Fprintln(out, "ログインするなら、--show-password を付けてやり直すと表示する")
		}
	}

	// 401 のメッセージには、送ったパスワードがそのまま含まれる
	// （https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、SDK の生メッセージは出さない。
	errLogin := fmt.Errorf("token を発行できない（%s のパスワードは変わったが、それでログインできない。二要素認証かパスキーがあれば、--show-password を付けてやり直し、表示されたパスワードでログインして外す）", login)
	asBot, err := forgejo.NewClient(base, forgejo.SetBasicAuth(login, password))
	if err != nil {
		return password, nil, errLogin
	}
	token, resp, err := asBot.CreateAccessToken(login, forgejo.CreateAccessTokenOption{
		// 同じ名前の token があると、Forgejo は発行を断る。
		Name: "narikiri-" + time.Now().UTC().Format("20060102-150405"),
		Scopes: []forgejo.AccessTokenScope{
			forgejo.AccessTokenScopeRepositoryWrite,
			forgejo.AccessTokenScopeIssueWrite,
			forgejo.AccessTokenScopeUserRead,
		},
	})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return password, nil, errLogin
		}
		return password, nil, fmt.Errorf("token を発行できない: %w", err)
	}

	if old := c.Forges[flagHost]; old != nil && old.Token != "" {
		revokeOld = func() {
			if old.Login != login {
				fmt.Fprintf(out, "前の token は %s のアカウントに残っている。要らなければ、そのアカウントにログインして消す\n", old.Login)
				return
			}
			revokeForgejoToken(out, asBot, login, old.Token)
		}
	}
	if c.Forges == nil {
		c.Forges = map[string]*config.Forge{}
	}
	c.Forges[flagHost] = &config.Forge{
		Kind:   config.KindForgejo,
		Login:  login,
		UserID: user.ID,
		Email:  setupEmail,
		Token:  token.Token,
	}
	if c.FallbackIdentity.IsZero() {
		c.FallbackIdentity = c.Identity(flagHost)
	}

	fmt.Fprintln(out, "token を発行したでケロ🐸")
	fmt.Fprintf(out, "\n%s を対象リポジトリの collaborator に追加しないと PR を作れないかもしれないでケロ🐸\n", login)
	return password, revokeOld, nil
}

// revokeForgejoToken は、login の token のうち、値が token のものを消す。
//
// 新しい token はもう使えるので、消せなくても setup は失敗にせず、手で消すように知らせる。
// ほかの token には触らない。別の PC の設定で使っているかもしれない。
func revokeForgejoToken(out io.Writer, asBot *forgejo.Client, login, token string) {
	tokens, _, err := asBot.ListAccessTokens(login, forgejo.ListAccessTokensOptions{ListOptions: forgejo.ListOptions{PageSize: 50}})
	if err != nil {
		// 401 のメッセージにはパスワードが含まれる（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、err は出さない。
		fmt.Fprintf(out, "前の token を消せない（%s の token の一覧を取れない）。Forgejo に残っているので、手で消す\n", login)
		return
	}
	for _, t := range tokens {
		// 一覧に値は載らない。見分けられるのは末尾 8 文字だけ。
		if t.TokenLastEight == "" || !strings.HasSuffix(token, t.TokenLastEight) {
			continue
		}
		if _, err := asBot.DeleteAccessToken(login, t.ID); err != nil {
			fmt.Fprintf(out, "前の token を消せない。Forgejo に残っているので、手で消す: %s の %s (id=%d)\n", login, t.Name, t.ID)
			return
		}
		fmt.Fprintf(out, "前の token を消したでケロ🐸: %s (id=%d)\n", t.Name, t.ID)
		return
	}
	fmt.Fprintf(out, "前の token は %s の token の一覧に見つからないので、何も消していない\n", login)
}

// showPassword は、bot のパスワードを端末の代替画面に出し、Enter で消す。スクロールバックに残さない。
func showPassword(in io.Reader, out io.Writer, login, password string) {
	fmt.Fprintf(out, "\x1b[?1049h\x1b[H%s のパスワード（次に setup を実行すると変わる）:\n\n%s\n\nEnter を押すと消える", login, password)
	_, _ = bufio.NewReader(in).ReadString('\n')
	fmt.Fprint(out, "\x1b[2J\x1b[?1049l")
}

// adminTokenEnv は setup 専用の admin token を渡す環境変数。
//
// bot アカウントの作成とパスワードの変更には write:admin スコープが要るが、日常使いの fgj の token に
// それを持たせたくない。コマンドライン引数にすると ps とシェル履歴に残るので、
// 環境変数で受け取る。
const adminTokenEnv = "NARIKIRI_ADMIN_TOKEN"

// humanToken は、setup を実行している人間自身の token を取る。
// bot アカウントの用意には admin 権限が要るので、bot 自身の token では行えない。
func humanToken(host string) (string, error) {
	if token := strings.TrimSpace(os.Getenv(adminTokenEnv)); token != "" {
		return token, nil
	}

	token, _, err := loadFgjHost(host)
	if err != nil {
		return "", fmt.Errorf("%s の token が要る（`fgj auth login --hostname %s`）: %w", host, host, err)
	}
	if token != "" {
		return token, nil
	}
	return "", fmt.Errorf("%s の token が fgj の設定に無い（`fgj auth login --hostname %s`、または %s に write:admin スコープの token を入れる）", host, host, adminTokenEnv)
}

// loadFgjHost は fgj の設定ファイル（~/.config/fgj/config.yaml）から、
// 指定したホストの token / api_protocol フィールドを読む。ホストが無ければ空文字を返す。
//
// hosts.<host>.token / .api_protocol は fgj 自身の README が公式に説明している
// フォーマット（https://codeberg.org/romaintb/fgj#configuration）。
func loadFgjHost(host string) (token, protocol string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	buf, err := os.ReadFile(filepath.Join(home, ".config", "fgj", "config.yaml"))
	if err != nil {
		return "", "", err
	}
	var cfg struct {
		Hosts map[string]struct {
			Token       string `yaml:"token"`
			APIProtocol string `yaml:"api_protocol"`
		} `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(buf, &cfg); err != nil {
		return "", "", err
	}
	h := cfg.Hosts[host]
	return h.Token, h.APIProtocol, nil
}

// apiScheme は fgj の config.yaml に保存された api_protocol からホストの scheme を決める。
// 未設定・config 未読み込みなら forgejo-sdk 従来どおり https にフォールバックする。
func apiScheme(host string) string {
	_, protocol, err := loadFgjHost(host)
	if err != nil || protocol == "" {
		return "https"
	}
	return protocol
}

func randomPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func init() {
	setupCmd.Flags().StringVar(&flagHost, "host", "", "設定するホスト（例 github.com, code.ledyba.org）")
	setupCmd.Flags().Int64Var(&setupAppID, "app-id", 0, "GitHub App の App ID")
	setupCmd.Flags().StringVar(&setupPrivateKey, "private-key", "", "GitHub App の秘密鍵（.pem）。中身を設定ファイルに取り込む")
	setupCmd.Flags().StringVar(&setupLogin, "login", "", "Forgejo の bot アカウント名（既定: キャラクター名）")
	setupCmd.Flags().StringVar(&setupName, "name", "", "コミットの author 名（--host 省略時の fallback_identity 用）")
	setupCmd.Flags().StringVar(&setupEmail, "email", "", "コミットの author メールアドレス（--host 省略時は fallback_identity 用、Forgejo では bot アカウントの登録アドレス）")
	setupCmd.Flags().StringVar(&setupFullName, "full-name", "", "Forgejo の bot アカウントの表示名（既定: login）")
	setupCmd.Flags().BoolVar(&setupShowPass, "show-password", false, "Forgejo の bot の新しいパスワードを、端末に一時的に表示する")
	rootCmd.AddCommand(setupCmd)
}

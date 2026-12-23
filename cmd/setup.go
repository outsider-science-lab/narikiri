package cmd

import (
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
personal access token を発行して保存する。やり直すと新しい token を発行し、
設定にあった前の token を消す。トークン発行には admin の実パスワードが要る。
NARIKIRI_ADMIN_PASSWORD を設定するか、対話的な端末ならその場でエコー無しに入力する。`,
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
		var revokeOld func()
		switch {
		case flagHost == "":
			err = setupFallback(c, setupName, setupEmail)
		case flagHost == "github.com":
			err = setupGitHub(cmd, c)
		default:
			revokeOld, err = setupForgejo(cmd, c)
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

// setupForgejo は bot アカウントを用意し、token を発行して c に入れる。
//
// revokeOld は、c に入っていた前の token を消す。新しい token を設定ファイルに書いた後で呼ぶ。
// 先に消すと、書けなかったときに使える token が無くなる。前の token が無ければ nil。
func setupForgejo(cmd *cobra.Command, c *config.Character) (revokeOld func(), err error) {
	login := setupLogin
	if login == "" {
		login = c.Name
	}
	if setupEmail == "" {
		return nil, fmt.Errorf("--email が要る（Forgejo はコミットの作者リンクをメールアドレスで判定するので、bot アカウントに登録するアドレスを決める必要がある）")
	}

	adminToken, err := humanToken(flagHost)
	if err != nil {
		return nil, err
	}
	base := apiScheme(flagHost) + "://" + flagHost
	admin, err := forgejo.NewClient(base, forgejo.SetToken(adminToken))
	if err != nil {
		// NewClient は生成時にバージョン確認で GET /version を叩く。token が無効だと
		// Forgejo は 401 のメッセージに token をそのまま含めて返す（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、
		// SDK の生メッセージは出さない。
		return nil, fmt.Errorf("Forgejo に接続できないか、%s の token が無効", adminTokenEnv)
	}

	out := cmd.OutOrStdout()
	user, _, err := admin.GetUserInfo(login)
	if err != nil {
		// パスワードは使わない（認証は下で作る token で行う）が、
		// アカウント作成には要るのでランダム値を渡して捨てる。
		password, perr := randomPassword()
		if perr != nil {
			return nil, perr
		}
		mustChange := false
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
				return nil, fmt.Errorf("bot アカウントを作れない（%s の token が無効）", adminTokenEnv)
			}
			return nil, fmt.Errorf("bot アカウントを作れない（%s に write:admin スコープの token を入れる）: %w", adminTokenEnv, err)
		}
		fmt.Fprintf(out, "bot アカウントを作ったでケロ🐸: %s (id=%d)\n", user.UserName, user.ID)
	} else {
		fmt.Fprintf(out, "bot アカウントは既にあるでケロ🐸: %s (id=%d)\n", user.UserName, user.ID)
	}

	// admin が sudo で bot 名義の token を発行する。
	// トークン発行 API は実パスワードでの Basic 認証しか受け付けない（上のコメント参照）ので、
	// token 認証ではなく Basic 認証 + sudo にする。
	adminLogin, err := humanLogin(flagHost)
	if err != nil {
		return nil, err
	}
	adminPassword, err := humanPassword()
	if err != nil {
		return nil, err
	}
	asBot, err := forgejo.NewClient(base, forgejo.SetBasicAuth(adminLogin, adminPassword), forgejo.SetSudo(login))
	if err != nil {
		// NewClient のバージョン確認の GET /version にも Basic 認証ヘッダーが付く。
		// パスワードが違うと Forgejo は 401 のメッセージに入力値をそのまま含めて返す
		// （https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、SDK の生メッセージは出さない。上の admin クライアントが同じ
		// base で既に通っているので、ここで失敗するのは認証が原因。
		return nil, fmt.Errorf("token を発行できない（%s か %s が間違っている可能性がある）", adminLoginEnv, adminPasswordEnv)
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
		// 401 のエラーメッセージには Basic 認証へ渡したパスワードがそのまま
		// 含まれる（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので、SDK の生メッセージは出さない。
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return nil, fmt.Errorf("token を発行できない（%s か %s が間違っている可能性がある）", adminLoginEnv, adminPasswordEnv)
		}
		return nil, fmt.Errorf("token を発行できない: %w", err)
	}

	if old := c.Forges[flagHost]; old != nil && old.Token != "" {
		revokeOld = func() {
			// --login を変えてやり直したときは、前の token は別のアカウントにある。
			asBot.SetSudo(old.Login)
			revokeForgejoToken(out, asBot, old.Login, old.Token)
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
	return revokeOld, nil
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

// adminTokenEnv は setup 専用の admin token を渡す環境変数。
//
// bot アカウントの作成には write:admin スコープが要るが、日常使いの fgj の token に
// それを持たせたくない。コマンドライン引数にすると ps とシェル履歴に残るので、
// 環境変数で受け取る。
const adminTokenEnv = "NARIKIRI_ADMIN_TOKEN"

// humanToken は、setup を実行している人間自身の token を取る。
// bot アカウントの作成には admin 権限が要るので、bot 自身の token では行えない。
func humanToken(host string) (string, error) {
	if token := strings.TrimSpace(os.Getenv(adminTokenEnv)); token != "" {
		return token, nil
	}

	_, token, _, err := loadFgjHost(host)
	if err != nil {
		return "", fmt.Errorf("%s の token が要る（`fgj auth login --hostname %s`）: %w", host, host, err)
	}
	if token != "" {
		return token, nil
	}
	return "", fmt.Errorf("%s の token が fgj の設定に無い（`fgj auth login --hostname %s`、または %s に write:admin スコープの token を入れる）", host, host, adminTokenEnv)
}

// adminPasswordEnv は、bot 名義のトークン発行専用に admin の実パスワードを渡す環境変数。
//
// Forgejo は v11.0.4 (https://codeberg.org/forgejo/forgejo/issues/9070) で POST /users/{name}/tokens の認証を強化し、
// 実パスワードでの Basic 認証以外（既存の個人アクセストークンなど）を拒否するようになった。
// write:admin スコープの token をどれだけ強くしてもこの呼び出しだけは通らないため、
// ここだけ admin の実パスワードが要る。
const adminPasswordEnv = "NARIKIRI_ADMIN_PASSWORD"

// adminLoginEnv は、上の実パスワードと対にする admin のログイン名を渡す環境変数。
// 省略時は fgj の設定ファイルの user フィールドを使う。
const adminLoginEnv = "NARIKIRI_ADMIN_LOGIN"

// humanLogin は、bot 名義の token を Basic 認証で発行するために要る、
// setup を実行している人間自身のログイン名を取る。
func humanLogin(host string) (string, error) {
	if login := strings.TrimSpace(os.Getenv(adminLoginEnv)); login != "" {
		return login, nil
	}

	user, _, _, err := loadFgjHost(host)
	if err != nil {
		return "", fmt.Errorf("%s の admin ログイン名が要る（%s、または `fgj auth login --hostname %s`）: %w", host, adminLoginEnv, host, err)
	}
	if user != "" {
		return user, nil
	}
	return "", fmt.Errorf("%s の admin ログイン名が fgj の設定に無い（%s、または `fgj auth login --hostname %s`）", host, adminLoginEnv, host)
}

// humanPassword は、bot 名義の token を発行する Basic 認証に要る admin の実パスワードを取る。
// 保存はせず、この呼び出しの間だけ使う。環境変数が無ければ、端末が対話的なときだけ
// エコー無しでその場で入力を求める（パイプ実行など非対話的なときは promptPassword が
// term.IsTerminal で弾く）。
func humanPassword() (string, error) {
	if password := os.Getenv(adminPasswordEnv); password != "" {
		return password, nil
	}
	return promptPassword()
}

func promptPassword() (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("token 発行には admin の実パスワードが要る（%s、または対話的に入力できる端末で実行する）", adminPasswordEnv)
	}
	fmt.Fprint(os.Stderr, "admin の実パスワード（bot 名義の token 発行にのみ使い、保存しない）: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("パスワードを読めない: %w", err)
	}
	if len(password) == 0 {
		return "", fmt.Errorf("token 発行には admin の実パスワードが要る（%s）", adminPasswordEnv)
	}
	return string(password), nil
}

// loadFgjHost は fgj の設定ファイル（~/.config/fgj/config.yaml）から、
// 指定したホストの user / token / api_protocol フィールドを読む。ホストが無ければ空文字を返す。
//
// hosts.<host>.user / .token / .api_protocol は fgj 自身の README が公式に説明している
// フォーマット（https://codeberg.org/romaintb/fgj#configuration）。
func loadFgjHost(host string) (user, token, protocol string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", "", err
	}
	buf, err := os.ReadFile(filepath.Join(home, ".config", "fgj", "config.yaml"))
	if err != nil {
		return "", "", "", err
	}
	var cfg struct {
		Hosts map[string]struct {
			User        string `yaml:"user"`
			Token       string `yaml:"token"`
			APIProtocol string `yaml:"api_protocol"`
		} `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(buf, &cfg); err != nil {
		return "", "", "", err
	}
	h := cfg.Hosts[host]
	return h.User, h.Token, h.APIProtocol, nil
}

// apiScheme は fgj の config.yaml に保存された api_protocol からホストの scheme を決める。
// 未設定・config 未読み込みなら forgejo-sdk 従来どおり https にフォールバックする。
func apiScheme(host string) string {
	_, _, protocol, err := loadFgjHost(host)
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
	rootCmd.AddCommand(setupCmd)
}

package cmd

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	forgejo "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/outsider-science-lab/as-character/internal/character"
	"github.com/outsider-science-lab/as-character/internal/forge"
	"github.com/outsider-science-lab/as-character/internal/tokencache"
)

var (
	setupAppID      int64
	setupPrivateKey string
	setupLogin      string
	setupEmail      string
	setupFullName   string
)

var setupCmd = &cobra.Command{
	Use:   "setup <character> --host <host>",
	Short: "キャラクターに1ホストぶんの名義を用意する",
	Long: `指定したホストで、そのキャラクターが名乗るための設定を作る。

github.com では、GitHub App の秘密鍵と app_id から slug と bot ユーザー ID を引いて
character.yaml に書く。インストール先の選択はしない（実行時に owner から引くので、
App を新しい org に入れても設定を触らずに動く）。

Forgejo では bot 用のユーザーアカウントを admin API で作り、その名義の
personal access token を発行して保存する。`,
	Example: `  as-character setup sakurai-koto --host github.com --app-id 1234567 --private-key ~/koto.pem
  as-character setup sakurai-koto --host code.ledyba.org --email koto@example.com`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if flagHost == "" {
			return fmt.Errorf("--host が要る")
		}
		name := args[0]
		c, err := character.LoadOrNew(charactersDir, name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(c.Dir(), flagHost), 0o755); err != nil {
			return err
		}

		if flagHost == "github.com" {
			err = setupGitHub(cmd, c)
		} else {
			err = setupForgejo(cmd, c)
		}
		if err != nil {
			return err
		}

		if err := c.Save(); err != nil {
			return err
		}
		// 名義が変わった以上、古い宛先で取ったトークンは信用しない。
		cache, err := tokencache.New()
		if err != nil {
			return err
		}
		if err := cache.Clear(name); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s を書いたでケロ🐸\n", filepath.Join(c.Dir(), character.ConfigName))
		return nil
	},
}

func setupGitHub(cmd *cobra.Command, c *character.Character) error {
	f := c.Forges[flagHost]
	if f == nil {
		f = &character.Forge{Kind: character.KindGitHubApp}
		if c.Forges == nil {
			c.Forges = map[string]*character.Forge{}
		}
		c.Forges[flagHost] = f
	}

	if setupAppID != 0 {
		f.AppID = setupAppID
	}
	if setupPrivateKey != "" {
		dst := filepath.Join(flagHost, "private.pem")
		pem, err := os.ReadFile(setupPrivateKey)
		if err != nil {
			return err
		}
		if err := os.WriteFile(c.Path(dst), pem, 0o600); err != nil {
			return err
		}
		f.PrivateKey = dst
	}
	if f.AppID == 0 || f.PrivateKey == "" {
		return fmt.Errorf("--app-id と --private-key が要る（GitHub App の設定画面から取る）")
	}

	cl, err := forge.AppClient(c, f)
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
	bot, _, err := cl.Users.Get(ctx(), f.Slug+"[bot]")
	if err != nil {
		return fmt.Errorf("bot ユーザー %s[bot] を引けない: %w", f.Slug, err)
	}
	f.BotUserID = bot.GetID()

	if c.FallbackIdentity.IsZero() {
		c.FallbackIdentity = c.Identity(flagHost)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "GitHub App: %s[bot] (app_id=%d, bot_user_id=%d)\n", f.Slug, f.AppID, f.BotUserID)
	return nil
}

func setupForgejo(cmd *cobra.Command, c *character.Character) error {
	login := setupLogin
	if login == "" {
		login = c.Name
	}
	if setupEmail == "" {
		return fmt.Errorf("--email が要る（Forgejo はコミットの作者リンクをメールアドレスで判定するので、bot アカウントに登録するアドレスを決める必要がある）")
	}

	adminToken, err := humanToken(flagHost)
	if err != nil {
		return err
	}
	base := "https://" + flagHost
	admin, err := forgejo.NewClient(base, forgejo.SetToken(adminToken))
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	user, _, err := admin.GetUserInfo(login)
	if err != nil {
		// パスワードは使わない（認証は下で作る token で行う）が、
		// アカウント作成には要るのでランダム値を渡して捨てる。
		password, perr := randomPassword()
		if perr != nil {
			return perr
		}
		mustChange := false
		fullName := setupFullName
		if fullName == "" {
			fullName = login
		}
		user, _, err = admin.AdminCreateUser(forgejo.CreateUserOption{
			Username:           login,
			FullName:           fullName,
			Email:              setupEmail,
			Password:           password,
			MustChangePassword: &mustChange,
		})
		if err != nil {
			return fmt.Errorf("bot アカウントを作れない（%s に write:admin スコープの token を入れる）: %w", adminTokenEnv, err)
		}
		fmt.Fprintf(out, "bot アカウントを作ったでケロ🐸: %s (id=%d)\n", user.UserName, user.ID)
	} else {
		fmt.Fprintf(out, "bot アカウントは既にあるでケロ🐸: %s (id=%d)\n", user.UserName, user.ID)
	}

	// admin が sudo で bot 名義の token を発行する。
	asBot, err := forgejo.NewClient(base, forgejo.SetToken(adminToken), forgejo.SetSudo(login))
	if err != nil {
		return err
	}
	token, _, err := asBot.CreateAccessToken(login, forgejo.CreateAccessTokenOption{
		Name: "as-character",
		Scopes: []forgejo.AccessTokenScope{
			forgejo.AccessTokenScopeRepositoryWrite,
			forgejo.AccessTokenScopeIssueWrite,
			forgejo.AccessTokenScopeUserRead,
		},
	})
	if err != nil {
		return fmt.Errorf("token を発行できない: %w", err)
	}

	tokenFile := filepath.Join(flagHost, "token")
	if err := os.WriteFile(c.Path(tokenFile), []byte(token.Token+"\n"), 0o600); err != nil {
		return err
	}

	if c.Forges == nil {
		c.Forges = map[string]*character.Forge{}
	}
	c.Forges[flagHost] = &character.Forge{
		Kind:      character.KindForgejo,
		Login:     login,
		UserID:    user.ID,
		Email:     setupEmail,
		TokenFile: tokenFile,
	}
	if c.FallbackIdentity.IsZero() {
		c.FallbackIdentity = c.Identity(flagHost)
	}

	fmt.Fprintf(out, "token を保存したでケロ🐸: %s\n", c.Path(tokenFile))
	fmt.Fprintf(out, "\n%s を対象リポジトリの collaborator に追加しないと PR を作れないかもしれないでケロ🐸\n", login)
	return nil
}

// adminTokenEnv は setup 専用の admin token を渡す環境変数。
//
// bot アカウントの作成には write:admin スコープが要るが、日常使いの fgj の token に
// それを持たせたくない。コマンドライン引数にすると ps とシェル履歴に残るので、
// 環境変数で受け取る。
const adminTokenEnv = "AS_CHARACTER_ADMIN_TOKEN"

// humanToken は、setup を実行している人間自身の token を取る。
// bot アカウントの作成には admin 権限が要るので、bot 自身の token では行えない。
func humanToken(host string) (string, error) {
	if token := strings.TrimSpace(os.Getenv(adminTokenEnv)); token != "" {
		return token, nil
	}

	out, err := exec.Command("fgj", "auth", "token", "--hostname", host).Output()
	if err == nil {
		if token := strings.TrimSpace(string(out)); token != "" {
			return token, nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	buf, err := os.ReadFile(filepath.Join(home, ".config", "fgj", "config.yaml"))
	if err != nil {
		return "", fmt.Errorf("%s の token が要る（`fgj auth login --hostname %s`）: %w", host, host, err)
	}
	var cfg struct {
		Hosts map[string]struct {
			Token string `yaml:"token"`
		} `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(buf, &cfg); err != nil {
		return "", err
	}
	if h, ok := cfg.Hosts[host]; ok && h.Token != "" {
		return h.Token, nil
	}
	return "", fmt.Errorf("%s の token が fgj の設定に無い（`fgj auth login --hostname %s`、または %s に write:admin スコープの token を入れる）", host, host, adminTokenEnv)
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
	setupCmd.Flags().StringVar(&setupPrivateKey, "private-key", "", "GitHub App の秘密鍵（.pem）。character ディレクトリへコピーする")
	setupCmd.Flags().StringVar(&setupLogin, "login", "", "Forgejo の bot アカウント名（既定: キャラクター名）")
	setupCmd.Flags().StringVar(&setupEmail, "email", "", "Forgejo の bot アカウントのメールアドレス")
	setupCmd.Flags().StringVar(&setupFullName, "full-name", "", "Forgejo の bot アカウントの表示名（既定: login）")
	rootCmd.AddCommand(setupCmd)
}

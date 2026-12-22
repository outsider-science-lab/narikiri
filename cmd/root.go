// Package cmd は narikiri のサブコマンドを定義する。
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/version"
)

var (
	configPath string
	flagRepo   string
	flagHost   string
)

var rootCmd = &cobra.Command{
	Use:   "narikiri",
	Short: "キャラクター名義で git / gh / fgj を実行する",
	Long: `キャラクター（GitHub App や Forgejo の bot アカウント）の認証と
コミット名義を、そのコマンドのプロセス限定で設定して実行する。

宛先は、--host / --repo、gh / fgj のコマンドに書いた宛先（-R など）、origin の順に決め、
ホストごとに GH_TOKEN / FGJ_TOKEN を使い分ける。フォージでない origin や、設定の無いホストでは
名義だけを設定する。
使えるトークンが無い側の gh / fgj は、人間のトークンを使わないように塞ぐ。`,
	Version:       version.String(),
	SilenceUsage:  true,
	SilenceErrors: true, // エラーは Execute で一度だけ出す
}

func Execute() {
	if c, err := rootCmd.ExecuteC(); err != nil {
		fmt.Fprintln(os.Stderr, "エラー:", err)
		os.Exit(exitCode(c, err))
	}
}

// run の終了コード。env や docker run と同じ。run はコマンドの終了コードをそのまま返すので、
// それ以外の失敗は、コマンドがふつう使わない番号にする。
const (
	exitNarikiri  = 125 // narikiri 自身の失敗
	exitCannotRun = 126 // コマンドは見つかったが起動できない
	exitNotFound  = 127 // コマンドが見つからない
)

// codedError は、終了コードの決まったエラー。
type codedError struct {
	code int
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// exitCode は、サブコマンド c が err で失敗したときの終了コードを返す。
// run の失敗は、cobra が RunE より前に返す引数やフラグの誤りも含めて、narikiri 自身の失敗にする。
func exitCode(c *cobra.Command, err error) int {
	var ce *codedError
	switch {
	case errors.As(err, &ce):
		return ce.code
	case c == runCmd:
		return exitNarikiri
	}
	return 1
}

func init() {
	def, _ := config.DefaultPath()
	rootCmd.PersistentFlags().StringVar(&configPath, "config", def, "設定ファイル")
}

// addTargetFlags は宛先を明示するフラグを付ける。
func addTargetFlags(c *cobra.Command) {
	c.Flags().StringVar(&flagRepo, "repo", "", "宛先のリポジトリ <owner>/<repo>（--host を省くと、ホストは origin から補う）")
	c.Flags().StringVar(&flagHost, "host", "", "宛先のホスト（--repo も省くと、run ではコマンドに書いた宛先、無ければ origin）")
}

// resolvePlan はキャラクターを読み、宛先を決めて Plan を組む。ネットワークには触らない。
// argv は run で実行するコマンド。ほかのサブコマンドでは nil。
//
// origin から宛先を決められないときは、その理由と一緒に、宛先の無い Plan も返す。
// 宛先が無くても続けられる run と resolve は、これを使う。
// 設定やフラグの誤りでは、Plan は nil になる。
func resolvePlan(name string, argv []string) (*forge.Plan, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	c, err := cfg.Character(name)
	if err != nil {
		return nil, err
	}

	t, err := resolveTarget(argv)
	if err != nil && hasTargetFlags() {
		return nil, err
	}
	plan := forge.Resolve(c, t)
	if err != nil {
		how := "--host と --repo で渡す"
		if argv != nil {
			how = "gh / fgj の宛先は、-R などでコマンドに書くか、`narikiri run` に --host と --repo を付ける"
		}
		return plan, fmt.Errorf("宛先を決められない（%s）: %w", how, err)
	}
	return plan, nil
}

// resolveTarget は、--host / --repo、コマンドに書いた宛先、origin の順に、最初に決まった宛先を返す。
func resolveTarget(argv []string) (remote.Target, error) {
	gitOpts := gitLocation(argv)
	if hasTargetFlags() {
		return targetFromFlags(gitOpts)
	}
	if t := targetFromArgv(argv); t.IsForge() {
		return t, nil
	}
	t, _, err := remote.FromGit(gitOpts...)
	return t, err
}

// hasTargetFlags は、--host か --repo を渡されたかを返す。
func hasTargetFlags() bool { return flagRepo != "" || flagHost != "" }

func targetFromFlags(gitOpts []string) (remote.Target, error) {
	t := remote.Target{Host: flagHost}

	if flagRepo != "" {
		owner, repo, ok := cutOwnerRepo(flagRepo)
		if !ok {
			return t, fmt.Errorf("--repo は <owner>/<repo> の形で渡す: %q", flagRepo)
		}
		t.Owner, t.Repo = owner, repo
	}

	// --repo だけではどのホストの owner/repo か決まらない。
	// origin から補えるなら補い、駄目なら明示させる。
	if t.Host == "" {
		if fromGit, _, err := remote.FromGit(gitOpts...); err == nil && fromGit.Host != "" {
			t.Host = fromGit.Host
		} else {
			return t, fmt.Errorf("--repo を渡すときは --host も渡す（origin からホストを判定できない）")
		}
	}
	return t, nil
}

func cutOwnerRepo(s string) (string, string, bool) {
	owner, repo, ok := strings.Cut(s, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", false
	}
	return owner, repo, true
}

func ctx() context.Context { return context.Background() }

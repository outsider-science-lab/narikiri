// Package cmd は as-character のサブコマンドを定義する。
package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/as-character/internal/character"
	"github.com/outsider-science-lab/as-character/internal/forge"
	"github.com/outsider-science-lab/as-character/internal/remote"
)

var (
	charactersDir string
	flagRepo      string
	flagHost      string
)

var rootCmd = &cobra.Command{
	Use:   "as-character",
	Short: "キャラクター名義で git / gh / fgj を実行する",
	Long: `キャラクター（GitHub App や Forgejo の bot アカウント）の認証と
コミット名義を、そのコマンドのプロセス限定で設定して実行する。

宛先は origin の URL から判定し、ホストごとに GH_TOKEN / FGJ_TOKEN を
使い分ける。フォージでない origin では名義だけを設定する。`,
	SilenceUsage:  true,
	SilenceErrors: true, // エラーは Execute で一度だけ出す
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "エラー:", err)
		os.Exit(1)
	}
}

func init() {
	home, _ := os.UserHomeDir()
	rootCmd.PersistentFlags().StringVar(&charactersDir, "characters-dir",
		filepath.Join(home, ".claude", "@characters"), "キャラクター設定の置き場")
}

// addTargetFlags は宛先を明示するフラグを付ける。
func addTargetFlags(c *cobra.Command) {
	c.Flags().StringVar(&flagRepo, "repo", "", "宛先のリポジトリ <owner>/<repo>（既定: origin から判定）")
	c.Flags().StringVar(&flagHost, "host", "", "宛先のホスト（既定: origin から判定）")
}

// resolvePlan はキャラクターを読み、宛先を決めて Plan を組む。ネットワークには触らない。
func resolvePlan(name string) (*forge.Plan, error) {
	c, err := character.Load(charactersDir, name)
	if err != nil {
		return nil, err
	}

	var t remote.Target
	if flagRepo != "" || flagHost != "" {
		t, err = targetFromFlags()
	} else {
		t, _, err = remote.FromGit("")
	}
	if err != nil {
		return nil, err
	}
	return forge.Resolve(c, t), nil
}

func targetFromFlags() (remote.Target, error) {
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
		if fromGit, _, err := remote.FromGit(""); err == nil && fromGit.Host != "" {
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

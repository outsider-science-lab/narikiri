package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
)

var resolveCmd = &cobra.Command{
	Use:   "resolve <character>",
	Short: "宛先と名義の判定結果を出す（トークンは発行しない）",
	Long: `--host / --repo か origin から判定した宛先と、注入する名義・環境変数名を表示する。
run のコマンドに書いた宛先（gh -R など）は反映しない。

トークンは発行も表示もしない。worktree が想定と違う owner に解決されていないかを
確かめるためのもので、値を端末に残さずに済む。`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		plan, err := resolvePlan(args[0], nil)
		if plan == nil {
			return err
		}

		out := cmd.OutOrStdout()
		kind := string(plan.Kind())
		if kind == "" {
			kind = "(フォージ無し)"
		}
		fmt.Fprintf(out, "character:  %s\n", plan.Character.Name)
		fmt.Fprintf(out, "host:       %s\n", orDash(plan.Target.Host))
		fmt.Fprintf(out, "owner/repo: %s\n", orDash(joinOwnerRepo(plan.Target.Owner, plan.Target.Repo)))
		fmt.Fprintf(out, "kind:       %s\n", kind)
		fmt.Fprintf(out, "author:     %s <%s>\n", plan.Identity.Name, plan.Identity.Email)

		env := plan.TokenEnv()
		if len(env) == 0 {
			fmt.Fprintf(out, "env:        (使えるトークンは無い。名義だけ設定し、gh / fgj の認証は塞ぐ)\n")
		} else {
			fmt.Fprintf(out, "env:        %s\n", strings.Join(env, ", "))
		}

		if err != nil {
			fmt.Fprintf(out, "\n注意: %v\n", err)
		}
		if plan.Target.IsForge() && plan.Forge == nil {
			fmt.Fprintf(out, "\n注意: %s は %s の設定を持っていない（`narikiri setup %s --host %s`。フォージの別名なら、本来のホストの HTTPS の URL を使う）\n",
				plan.Character.Name, plan.Target.Host, plan.Character.Name, plan.Target.Host)
		}
		if plan.Kind() == config.KindGitHubApp && plan.Target.Owner == "" {
			fmt.Fprintf(out, "\n注意: %v\n", &forge.NoOwnerError{Host: plan.Target.Host})
		}
		return nil
	},
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func joinOwnerRepo(owner, repo string) string {
	if owner == "" {
		return ""
	}
	if repo == "" {
		return owner
	}
	return owner + "/" + repo
}

func init() {
	addTargetFlags(resolveCmd)
	rootCmd.AddCommand(resolveCmd)
}

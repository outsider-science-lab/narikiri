package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/as-character/internal/tokencache"
)

var runCmd = &cobra.Command{
	Use:   "run <character> -- <command...>",
	Short: "キャラクター名義でコマンドを実行する",
	Example: `  as-character run sakurai-koto -- git commit -m "..."
  as-character run sakurai-koto -- gh pr create
  as-character run sakurai-koto -- fgj pr create`,
	Args: cobra.MinimumNArgs(2),
	RunE: func(_ *cobra.Command, args []string) error {
		plan, err := resolvePlan(args[0])
		if err != nil {
			return err
		}
		cache, err := tokencache.New()
		if err != nil {
			return err
		}
		env, err := plan.Env(ctx(), cache)
		if err != nil {
			return err
		}

		path, err := exec.LookPath(args[1])
		if err != nil {
			return err
		}

		// プロセスごと置き換える。ラッパーが親として残らないので、
		// シグナルも終了コードもコマンド自身のものがそのまま伝わる。
		environ := os.Environ()
		for k, v := range env {
			environ = append(environ, fmt.Sprintf("%s=%s", k, v))
		}
		return syscall.Exec(path, args[1:], environ)
	},
}

func init() {
	addTargetFlags(runCmd)
	rootCmd.AddCommand(runCmd)
}

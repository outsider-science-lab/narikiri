package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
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

		if err := checkHostMismatch(plan.Target.Host, args[1:]); err != nil {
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

// checkHostMismatch は、実行するコマンド自身が --hostname で別のホストを指していないか見る。
//
// GH_TOKEN / FGJ_TOKEN にホスト名は入っていないので、gh / fgj が判定したホストと
// ラッパーが判定したホストがずれると、**別サーバー宛にそのトークンを送ってしまう**。
// 送った先が弾くので操作自体は失敗するが、資格情報は既に渡っている。
// ずれていたら実行前に止める。
func checkHostMismatch(resolved string, argv []string) error {
	if resolved == "" {
		return nil
	}
	for i, a := range argv {
		var host string
		switch {
		case strings.HasPrefix(a, "--hostname="):
			host = strings.TrimPrefix(a, "--hostname=")
		case a == "--hostname" && i+1 < len(argv):
			host = argv[i+1]
		default:
			continue
		}
		if host != "" && host != resolved {
			return fmt.Errorf(
				"コマンドが --hostname %s を指しているのに、ラッパーは %s と判定している。"+
					"このまま実行すると %s のトークンを %s へ送ってしまう"+
					"（as-character にも --host %s --repo <owner>/<repo> を渡す）",
				host, resolved, resolved, host, host)
		}
	}
	return nil
}

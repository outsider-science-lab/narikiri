package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

var runCmd = &cobra.Command{
	Use:   "run <character> -- <command...>",
	Short: "キャラクター名義でコマンドを実行する",
	Example: `  narikiri run sakurai-koto -- git commit -m "..."
  narikiri run sakurai-koto -- gh pr create
  narikiri run sakurai-koto -- fgj pr create`,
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

		return execCommand(path, args[1:], mergeEnv(os.Environ(), env))
	},
}

func init() {
	addTargetFlags(runCmd)
	rootCmd.AddCommand(runCmd)
}

// mergeEnv は、親の環境 environ に env を重ねる。同じ名前のものは親の側を取り除く。
//
// 末尾に足すだけだと同じ名前が 2 つ残り、Unix ではたいてい先にある親の値が読まれる。
// 親のシェルに人間の GH_TOKEN があると、それが使われてしまう。
func mergeEnv(environ []string, env map[string]string) []string {
	merged := make([]string, 0, len(environ)+len(env))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if _, replaced := env[name]; !replaced {
			merged = append(merged, kv)
		}
	}
	for k, v := range env {
		merged = append(merged, k+"="+v)
	}
	return merged
}

// checkHostMismatch は、実行するコマンド自身が --hostname で別のホストを指していないか見る。
//
// GH_TOKEN / FGJ_TOKEN にホスト名は入っていないので、gh / fgj が判定したホストと
// ラッパーが判定したホストがずれると、**別サーバー宛にそのトークンを送ってしまう**。
// 送った先が弾くので操作自体は失敗するが、資格情報は既に渡っている。
// ずれていたら実行前に止める。
//
// resolved が空のときは検査しない。渡るのは forge.BlockedToken だけで、漏れるものが無い。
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
					"（narikiri にも --host %s --repo <owner>/<repo> を渡す）",
				host, resolved, resolved, host, host)
		}
	}
	return nil
}

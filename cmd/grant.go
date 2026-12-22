package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

var grantCmd = &cobra.Command{
	Use:   "grant <character> --repo <owner>/<repo>",
	Short: "Forgejo のリポジトリに bot を collaborator として追加する",
	Long: `Forgejo の bot は、対象リポジトリの collaborator でないと private リポジトリを
読めず、PR も作れない（"The target couldn't be found." で落ちる）。人間の token で
書き込み権限の collaborator として追加する。

GitHub では App のインストールがこれに相当するので、このコマンドは要らない。`,
	Example: `  narikiri grant sakurai-koto --repo outsider-science-lab/narikiri --host code.ledyba.org`,
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		plan, err := resolvePlan(args[0], nil)
		if err != nil {
			return err
		}
		if plan.Kind() != config.KindForgejo {
			return fmt.Errorf("Forgejo のホストでのみ使う（判定された宛先: %s / %s）", plan.Target.Host, orDash(string(plan.Kind())))
		}
		if plan.Target.Owner == "" || plan.Target.Repo == "" {
			return fmt.Errorf("--repo <owner>/<repo> が要る")
		}

		if err := addCollaborator(plan.Target.Host, plan.Target.Owner, plan.Target.Repo, plan.Forge.Login); err != nil {
			return err
		}

		fmt.Fprintf(cmd.OutOrStdout(), "%s を %s/%s の collaborator (write) にしたでケロ🐸\n",
			plan.Forge.Login, plan.Target.Owner, plan.Target.Repo)
		return nil
	},
}

// addCollaborator は fgj CLI に処理を委譲して collaborator を追加する。
//
// forgejo-sdk で直接 API を叩くと、クライアントに渡す base URL の scheme をこちらで
// 決め打つ必要がある（以前は https 固定で、http でしか提供されないホストが使えなかった。
// https://code.ledyba.org/outsider-science-lab/narikiri/issues/20）。fgj は ~/.config/fgj/config.yaml のホストごとの api_protocol を自分で解決する
// ので、scheme の決め打ちが要らなくなる。
//
// AddCollaborator は forgejo 側で冪等（既にいる collaborator に対して呼んでも 204 で
// 成功する）。
func addCollaborator(host, owner, repo, login string) error {
	c := grantCommand(host, owner, repo, login)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("collaborator に追加できない: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return fmt.Errorf("collaborator に追加できない: %w", err)
	}
	return nil
}

// grantCommand は fgj api の呼び出しを組み立てる。
//
// NARIKIRI_ADMIN_TOKEN が明示的に設定されているときだけ、その値を FGJ_TOKEN として
// 渡して上書きする。設定されていなければ fgj 自身が保存済みの token を使うのに任せる
// （token を得るためだけに fgj auth token を叩いて渡し直す、という無駄な往復をしない）。
func grantCommand(host, owner, repo, login string) *exec.Cmd {
	c := exec.Command("fgj", "api",
		fmt.Sprintf("repos/%s/%s/collaborators/%s", owner, repo, login),
		"-X", "PUT", "-f", "permission=write", "--hostname", host)
	c.Env = grantEnv(os.Environ(), strings.TrimSpace(os.Getenv(adminTokenEnv)))
	return c
}

// grantEnv は fgj api に渡す環境を組み立てる。
//
// 呼び出し元のプロセスに（narikiri grant とは無関係な理由で）FGJ_TOKEN が既に
// セットされていると、fgj は config.yaml に保存された token よりそれを優先してしまい、
// 「NARIKIRI_ADMIN_TOKEN が無ければ fgj 自身の保存済み token に解決を任せる」という
// 意図が呼び出し元の環境次第で崩れる。既存の FGJ_TOKEN は必ず取り除いた上で、
// adminToken が空でなければ FGJ_TOKEN として積み直す。
//
// token を渡せる環境変数（NARIKIRI_ADMIN_TOKEN と FGJ_TOKEN）が2つある以上、
// 両方セットされていたときにどちらが勝つかを決めておかないと後で挙動について揉める。
// ここでは NARIKIRI_ADMIN_TOKEN が常に勝つ。呼び出し元の FGJ_TOKEN は無視される。
func grantEnv(environ []string, adminToken string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, e := range environ {
		if strings.HasPrefix(e, "FGJ_TOKEN=") {
			continue
		}
		out = append(out, e)
	}
	if adminToken != "" {
		out = append(out, "FGJ_TOKEN="+adminToken)
	}
	return out
}

func init() {
	addTargetFlags(grantCmd)
	rootCmd.AddCommand(grantCmd)
}

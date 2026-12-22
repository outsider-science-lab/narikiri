package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/remote"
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
		env, err := runEnv(args[0], args[1:], os.Stderr)
		if err != nil {
			return err
		}

		path, err := exec.LookPath(args[1])
		if err != nil {
			return err
		}

		return execCommand(path, args[1:], mergeEnv(dropBlockedSSH(os.Environ()), env))
	},
}

func init() {
	addTargetFlags(runCmd)
	rootCmd.AddCommand(runCmd)
}

// runEnv は、キャラクター name で argv を実行するときに注入する環境変数を組み立てる。
//
// トークンを用意できなくても止めない。commit や rebase のような手元の操作まで止めると、
// ラッパーを外して実行するしかなくなり、人間の名義でコミットが残る。
// 理由は warn に出す。標準出力は実行するコマンドのものなので混ぜない。
func runEnv(name string, argv []string, warn io.Writer) (map[string]string, error) {
	plan, err := resolvePlan(name, gitLocation(argv)...)
	if errors.Is(err, remote.ErrNoRepository) {
		fmt.Fprintf(warn, "narikiri: 警告: %v\n"+
			"narikiri: 名義だけを付けて実行する。git の HTTPS の認証は接続先で選び、ssh・gh・fgj の認証は塞ぐ\n", err)
	} else if err != nil {
		return nil, err
	}
	cache, err := tokencache.New()
	if err != nil {
		return nil, err
	}

	helper, err := credentialHelper(name)
	if err != nil {
		return nil, err
	}

	env, tokenErr := plan.Env(ctx(), cache, helper)
	if tokenErr != nil {
		// 渡るのは forge.BlockedToken だけで漏れるものが無いので、宛先のずれは検査しない。
		fmt.Fprintf(warn, "narikiri: 警告: %v\n"+
			"narikiri: 名義だけを付けて実行する。この宛先への、認証の要る操作（push、gh、fgj など）は失敗する\n", tokenErr)
		return env, nil
	}
	if err := checkHostMismatch(plan.Target.Host, argv); err != nil {
		return nil, err
	}
	return env, nil
}

// commandName は、実行するコマンドの名前をディレクトリと .exe を除いて返す。
func commandName(argv []string) string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(argv[0])), ".exe")
}

// gitLocation は、argv が git のとき、どのリポジトリで動くかを決めるオプション（-C など）を取り出す。
// git 以外のコマンドや、そのオプションが無いときは空を返す。
//
// 見るのはサブコマンドより前だけ。`git commit -C <commit>` や `git diff -C` の -C は別の意味になる。
func gitLocation(argv []string) []string {
	if commandName(argv) != "git" {
		return nil
	}
	var opts []string
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "-C" || a == "--git-dir" || a == "--work-tree":
			if i+1 == len(argv) {
				return opts
			}
			i++
			opts = append(opts, a, argv[i])
		case a == "--bare" || strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree="):
			opts = append(opts, a)
		case a == "-c" || a == "--namespace" || a == "--config-env" || a == "--attr-source" || a == "--super-prefix":
			i++ // 値を取るが、リポジトリの場所には関わらない
		case !strings.HasPrefix(a, "-"):
			return opts // サブコマンド
		}
	}
	return opts
}

// dropBlockedSSH は、親の環境 environ が narikiri の塞ぎで ssh を止めていたら、それを取り除く。
//
// 名義と認証を最初から塞いだ環境（README の「付け忘れを止める」）や、宛先の違う narikiri run の
// 中から呼ばれたときに、付けたままだと、使える宛先の ssh まで通らない。
// この宛先でも塞ぐ必要があれば、forge.Env が改めて付ける。利用者が自分で設定した値には触らない。
func dropBlockedSSH(environ []string) []string {
	if !slices.ContainsFunc(environ, func(kv string) bool {
		v, ok := strings.CutPrefix(kv, "GIT_SSH_COMMAND=")
		return ok && strings.HasPrefix(v, forge.BlockedSSHPrefix)
	}) {
		return environ
	}
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_SSH_COMMAND=") || strings.HasPrefix(kv, "GIT_SSH_VARIANT=")
	})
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

// checkHostMismatch は、実行するコマンド自身が別のホストを指していないか見る。
// 見るのは --hostname と、fgj の -R / --repo に書いた HOST/OWNER/REPO、fgj api に渡した URL。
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
	// fgj だけを見る書き方がある。-R は git diff などでは別の意味になる。
	// gh は、GH_TOKEN を github.com と ghe.com のサブドメインにしか送らない。
	isFgj := commandName(argv) == "fgj"
	// PR の本文などに書いた URL を宛先と取り違えないよう、URL は api のときだけ見る。
	isFgjAPI := isFgj && slices.Contains(argv, "api")
	for i, a := range argv {
		next := ""
		if i+1 < len(argv) {
			next = argv[i+1]
		}
		var host string
		switch {
		case strings.HasPrefix(a, "--hostname="):
			host = strings.TrimPrefix(a, "--hostname=")
		case a == "--hostname":
			host = next
		case isFgj && strings.HasPrefix(a, "--repo="):
			host = repoHost(strings.TrimPrefix(a, "--repo="))
		case isFgj && a == "--repo":
			host = repoHost(next)
		case isFgj && shortRepoFlag.MatchString(a):
			repo := shortRepoFlag.FindStringSubmatch(a)[1]
			if repo == "" {
				repo = next
			}
			host = repoHost(repo)
		case isFgjAPI && (strings.HasPrefix(a, "https://") || strings.HasPrefix(a, "http://")):
			_, rest, _ := strings.Cut(a, "://")
			host, _, _ = strings.Cut(rest, "/")
		}
		if host != "" && host != resolved {
			return fmt.Errorf(
				"コマンドが %s を指しているのに、ラッパーは %s と判定している。"+
					"このまま実行すると %s のトークンを %s へ送ってしまう"+
					"（narikiri にも --host %s --repo <owner>/<repo> を渡す）",
				host, resolved, resolved, host, host)
		}
	}
	return nil
}

// shortRepoFlag は fgj の -R。-R<値>、-R=<値>、-dR のようにほかの短いオプションとまとめた形にも当たる。
var shortRepoFlag = regexp.MustCompile(`^-[a-z]*R=?(.*)$`)

// repoHost は [HOST/]OWNER/REPO の HOST を返す。書かれていなければ空。
func repoHost(repo string) string {
	parts := strings.Split(repo, "/")
	if len(parts) != 3 {
		return ""
	}
	return parts[0]
}

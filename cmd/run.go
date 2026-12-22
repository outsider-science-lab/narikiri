package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

var runCmd = &cobra.Command{
	Use:   "run <character> -- <command...>",
	Short: "キャラクター名義でコマンドを実行する",
	Long: `キャラクター名義でコマンドを実行し、その終了コードをそのまま返す。

コマンドを実行できなかったときの終了コード:
  125  narikiri 自身の失敗（設定、キャラクター、引数、宛先など）
  126  コマンドは見つかったが起動できない
  127  コマンドが見つからない`,
	Example: `  narikiri run sakurai-koto -- git commit -m "..."
  narikiri run sakurai-koto -- gh pr create
  narikiri run sakurai-koto -- fgj pr create`,
	Args: cobra.MinimumNArgs(2),
	RunE: func(_ *cobra.Command, args []string) error {
		// コマンドが無ければ、トークンを取りに行かずに終わる。
		path, err := exec.LookPath(args[1])
		if err != nil {
			return &codedError{lookPathExitCode(err), err}
		}

		env, err := runEnv(args[0], args[1:], os.Stderr)
		if err != nil {
			return err
		}

		if err := execCommand(path, args[1:], mergeEnv(os.Environ(), env)); err != nil {
			return &codedError{exitCannotRun, err}
		}
		return nil
	},
}

// lookPathExitCode は、exec.LookPath の失敗の終了コードを返す。
// パスで指したコマンドが無いときは、ErrNotFound ではなく fs.ErrNotExist が返ることがある。
// それ以外（実行権が無い、exec.ErrDot など）は、見つかったが起動できないもの。
func lookPathExitCode(err error) int {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return exitNotFound
	}
	return exitCannotRun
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
	parentConfigs, err := parentGitConfigCount()
	if err != nil {
		return nil, err
	}
	if err := checkParentGitParameters(); err != nil {
		return nil, err
	}

	plan, err := resolvePlan(name, gitLocation(argv)...)
	if plan != nil && plan.NoTarget {
		if t := targetFromArgv(argv); t.IsForge() {
			plan = forge.Resolve(plan.Character, t)
			err = nil
		}
	}
	if errors.Is(err, remote.ErrNoRepository) {
		fmt.Fprintf(warn, "narikiri: 警告: %v\n"+
			"narikiri: 名義だけを付けて実行する。git の認証は接続先で選び、gh・fgj の認証は塞ぐ\n", err)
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

	// remote は、宛先を決める --host / --repo とは関わりなく、git が実際に使うものを読む。
	gitOpts := gitGlobalOptions(argv)
	remotes := remote.Remotes(gitOpts...)
	urls := slices.Clone(argv) // git に直接渡した URL もある
	for _, r := range remotes {
		urls = append(urls, r.URL)
	}

	// gh は手元の操作ではないので、待たせてもトークンを取りに行く。
	plan.NeedsToken = commandName(argv) == "gh"
	env, tokenErr := plan.Env(ctx(), cache)
	// ssh の関門も git の設定も、トークンを用意できなくても要る。下の分岐より後に置くと、そのときだけ人間の認証で通ってしまう。
	if err := putSSHGate(env, name, nonForgeOrigins(remotes), gitOpts); err != nil {
		return nil, err
	}
	credentials := forge.CredentialConfig(helper)
	putGitConfig(env, parentConfigs, slices.Concat(credentials, forge.HTTPSRewrites(plan.Character, urls)))
	putGitParameters(env, credentials)
	if tokenErr != nil && forge.Remembered(tokenErr) {
		// 続けて呼ばれるたびに出るので、全文は、問い合わせた回だけにする。
		fmt.Fprintf(warn, "narikiri: 警告: 名義だけを付けて実行し、`gh` の認証は塞ぐ。%v\n", tokenErr)
		return env, nil
	}
	if tokenErr != nil {
		// 渡るのは forge.BlockedToken だけで漏れるものが無いので、宛先のずれは検査しない。
		note := "この宛先への、認証の要る操作（push、gh、fgj など）は失敗する"
		switch plan.Kind() {
		case config.KindGitHubApp:
			note = "`gh` など、この宛先のトークンを使う操作は失敗する（git の HTTPS の認証は、接続するときに取り直す）"
		case config.KindForgejo:
			note = "gh・fgj の認証は塞ぐ。git の認証は、接続するときに取り直す"
		}
		fmt.Fprintf(warn, "narikiri: 警告: %v\nnarikiri: 名義だけを付けて実行する。%s\n", tokenErr, note)
		return env, nil
	}
	if err := checkHostMismatch(plan.Target.Host, argv); err != nil {
		return nil, err
	}
	return env, nil
}

// targetFromArgv は、gh / fgj に渡した -R / --repo から宛先を読む。
// 読めなければ空の Target を返す。fgj は、ホストが -R にも --hostname にも無ければ推測しない。
//
// 使うのは、ほかに宛先が無いときだけ。
func targetFromArgv(argv []string) remote.Target {
	var host string
	switch commandName(argv) {
	case "gh":
		host = "github.com" // gh の既定。forge.Env が GH_HOST でも同じホストに固定する
	case "fgj":
	default:
		return remote.Target{}
	}

	var repo string
	for i, a := range argv {
		if a == "--" {
			break // ここから後はオプションではない
		}
		if v, ok := flagValue(argv, i, "--hostname"); ok {
			host = v
		} else if v, ok := repoFlagValue(argv, i); ok {
			repo = v
		}
	}
	if h := repoHost(repo); h != "" {
		host, repo = h, strings.TrimPrefix(repo, h+"/")
	}
	return remote.FromCredential(host, repo)
}

// flagValue は、argv[i] が長いオプション name なら、その値を返す。値は "=" でつなぐか、次の引数に書く。
func flagValue(argv []string, i int, name string) (string, bool) {
	if v, ok := strings.CutPrefix(argv[i], name+"="); ok {
		return v, true
	}
	if argv[i] != name {
		return "", false
	}
	if i+1 == len(argv) {
		return "", true
	}
	return argv[i+1], true
}

// repoFlagValue は、argv[i] が gh / fgj の -R / --repo なら、その値を返す。
func repoFlagValue(argv []string, i int) (string, bool) {
	if v, ok := flagValue(argv, i, "--repo"); ok {
		return v, true
	}
	m := shortRepoFlag.FindStringSubmatch(argv[i])
	if m == nil {
		return "", false
	}
	if m[1] == "" && i+1 < len(argv) {
		return argv[i+1], true
	}
	return m[1], true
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
	return gitOptions(argv, false)
}

// gitGlobalOptions は、gitLocation に、設定を渡すオプション（-c と --config-env）を加えて取り出す。
// argv の git と同じ設定で、別の git のコマンドを動かすときに使う。
func gitGlobalOptions(argv []string) []string {
	return gitOptions(argv, true)
}

func gitOptions(argv []string, withConfig bool) []string {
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
		case withConfig && i+1 < len(argv) && (a == "-c" || a == "--config-env"):
			i++
			opts = append(opts, a, argv[i])
		case withConfig && strings.HasPrefix(a, "--config-env="):
			opts = append(opts, a)
		case a == "-c" || a == "--namespace" || a == "--config-env" || a == "--attr-source" || a == "--super-prefix":
			i++ // 値を取るが、リポジトリの場所には関わらない
		case !strings.HasPrefix(a, "-"):
			return opts // サブコマンド
		}
	}
	return opts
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
		var host string
		if v, ok := flagValue(argv, i, "--hostname"); ok {
			host = v
		} else if v, ok := repoFlagValue(argv, i); ok && isFgj {
			host = repoHost(v)
		} else if isFgjAPI && (strings.HasPrefix(a, "https://") || strings.HasPrefix(a, "http://")) {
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

// shortRepoFlag は gh / fgj の -R。-R<値>、-R=<値>、-dR のようにほかの短いオプションとまとめた形にも当たる。
var shortRepoFlag = regexp.MustCompile(`^-[a-z]*R=?(.*)$`)

// repoHost は [HOST/]OWNER/REPO の HOST を返す。書かれていなければ空。
func repoHost(repo string) string {
	parts := strings.Split(repo, "/")
	if len(parts) != 3 {
		return ""
	}
	return parts[0]
}

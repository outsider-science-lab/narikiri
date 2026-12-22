package cmd

import (
	"cmp"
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

名義と gh / fgj のトークンは起動したときに決まり、コマンドの中で別のリポジトリに移っても変わらない。
別のリポジトリでコミットするときは、git -C <パス> を使うか、そこに移ってから narikiri run を呼ぶ。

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

	plan, err := resolvePlan(name, argv)
	if plan == nil {
		return nil, err
	}
	if err != nil {
		fmt.Fprintf(warn, "narikiri: 警告: %v\n"+
			"narikiri: 名義だけを付けて実行する。git の認証は接続先で選び、gh・fgj の認証は塞ぐ\n", err)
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
	var noApp *forge.NoAppError
	var blocked string // コマンドに書いた owner に App が無く、origin にも戻せないときの警告
	if errors.As(tokenErr, &noApp) && !hasTargetFlags() {
		if origin, originEnv := envFromOrigin(plan, argv, cache); origin != nil {
			fmt.Fprintf(warn, "narikiri: %s に App が無いので、origin（%s）のトークンで実行する。公開の情報は読める。書き込みには、%s に App が要る\n",
				noApp.Owner, origin.Target.Owner, noApp.Owner)
			plan, env, tokenErr = origin, originEnv, nil
		} else if targetFromArgv(argv).IsForge() {
			// noApp の文の gh --version は、コマンドに書いた宛先のトークンを取らないので、ここでは案内しない。
			blocked = fmt.Sprintf("%s に App が無いので、`gh` の認証は塞ぐ。"+
				"公開の情報を読むだけなら、`narikiri run` に --host %s --repo <App のある owner>/<repo> を付ける。"+
				"自分の owner なら、https://github.com/apps/%s/installations/new で入れて、同じコマンドをやり直す",
				noApp.Owner, plan.Target.Host, noApp.Slug)
		}
	}
	// ssh の関門も git の設定も、トークンを用意できなくても要る。下の分岐より後に置くと、そのときだけ人間の認証で通ってしまう。
	if err := putSSHGate(env, name, nonForgeOrigins(remotes), gitOpts); err != nil {
		return nil, err
	}
	credentials := forge.CredentialConfig(helper)
	putGitConfig(env, parentConfigs, slices.Concat(credentials, forge.HTTPSRewrites(plan.Character, urls)))
	putGitParameters(env, credentials)
	if blocked != "" {
		fmt.Fprintf(warn, "narikiri: 警告: %s\n", blocked)
		return env, nil
	}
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
	if err := checkHostMismatch(plan, argv); err != nil {
		return nil, err
	}
	return env, nil
}

// envFromOrigin は、コマンドに書いた宛先 plan の owner に App が無いとき、代わりに使う origin の Plan と環境変数を返す。
// 使えるのは、origin が同じホストの別の owner で、そのトークンを取れるときだけ。使えなければ nil を返す。
//
// GitHub のリポジトリの中から、App の無い owner の公開リポジトリを読めるようにするため。
// トークンを渡すホストは変わらない。
func envFromOrigin(plan *forge.Plan, argv []string, cache *tokencache.Cache) (*forge.Plan, map[string]string) {
	t, _, err := remote.FromGit(gitLocation(argv)...)
	if err != nil || t.Host != plan.Target.Host || strings.EqualFold(t.Owner, plan.Target.Owner) {
		return nil, nil
	}
	origin := forge.Resolve(plan.Character, t)
	origin.NeedsToken = plan.NeedsToken
	env, err := origin.Env(ctx(), cache)
	if err != nil {
		return nil, nil
	}
	return origin, env
}

// targetFromArgv は、直接実行する gh / fgj の引数に書いた宛先を読む。読めなければ空の Target を返す。
//
// origin より優先するので、確実に読める形だけを読む。書かれているかもしれないホストを
// 広く拾うのは checkHostMismatch の役目。
func targetFromArgv(argv []string) remote.Target {
	if i := slices.Index(argv, "--"); i >= 0 {
		argv = argv[:i] // ここから後はオプションではない
	}
	switch commandName(argv) {
	case "gh":
		return ghTarget(argv)
	case "fgj":
		return remote.Target{Host: fgjHost(argv)}
	}
	return remote.Target{}
}

// ghTarget は、gh の引数から宛先を読む。GitHub のトークンは owner ごとに違うので、owner まで読めたものだけを返す。
func ghTarget(argv []string) remote.Target {
	host := "github.com" // gh の既定。forge.Env が GH_HOST でも同じホストに固定する
	for i := range argv {
		if v, ok := flagValue(argv, i, "--hostname"); ok && v != "" {
			host = v
		}
	}

	var t remote.Target
	for i, a := range argv {
		repo, ok := repoFlagValue(argv, i, targetRepoFlag)
		switch {
		case ok:
		case i >= 2 && argv[1] == "api" && argv[i-1] != "--input":
			repo = apiRepo(a)
		case i == 3 && argv[1] == "repo" && (argv[2] == "view" || argv[2] == "clone"):
			repo = a
		}
		// 形の合わない値は飛ばす。-b "-R を直す" のような本文が、先に読めた宛先を消さないように。
		if r := parseGHRepo(host, repo); r.IsForge() {
			t = r
		}
	}
	return t
}

// apiRepo は、gh api に渡した [/]repos/<owner>/<repo>… の <owner>/<repo> を返す。その形でなければ空。
func apiRepo(endpoint string) string {
	path, _, _ := strings.Cut(strings.TrimPrefix(endpoint, "/"), "?")
	parts := strings.Split(path, "/")
	if len(parts) < 3 || parts[0] != "repos" {
		return ""
	}
	return parts[1] + "/" + parts[2]
}

// parseGHRepo は、gh が受け付けるリポジトリの書き方（OWNER/REPO、HOST/OWNER/REPO、URL）を読む。
// ホストが無ければ host を使う。
func parseGHRepo(host, repo string) remote.Target {
	if strings.HasPrefix(repo, "-") {
		return remote.Target{}
	}
	if strings.Contains(repo, "://") || strings.Contains(repo, "@") {
		t := remote.Parse(repo)
		host, repo = trimWWW(t.Host), t.Owner+"/"+t.Repo
	} else if h := repoHost(repo); h != "" {
		host, repo = trimWWW(h), strings.TrimPrefix(repo, h+"/")
	}
	return remote.FromCredential(normalizeHost(host), repo)
}

// trimWWW は、gh と同じく、リポジトリに書いたホストの先頭の www. を落とす。
func trimWWW(host string) string {
	return strings.TrimPrefix(normalizeHost(host), "www.")
}

// fgjHost は、fgj の引数に書いたホストを返す。無ければ空。推測はしない。
// Forgejo のトークンはホストだけで決まるので、owner は読まない。
func fgjHost(argv []string) string {
	// 食い違いは checkHostMismatch が止める。どれを選んでも、渡すトークンはそのホストのもの。
	var fromRepo, fromFlag, fromURL string
	for i, a := range argv {
		if v, ok := repoFlagValue(argv, i, targetRepoFlag); ok {
			host := repoHost(v)
			fromRepo = cmp.Or(validHost(host, strings.TrimPrefix(v, host+"/")), fromRepo)
		} else if v, ok := flagValue(argv, i, "--hostname"); ok {
			fromFlag = cmp.Or(validHost(v, "owner/repo"), fromFlag)
		} else if i >= 2 && argv[1] == "api" {
			fromURL = cmp.Or(validHost(urlHost(a), "owner/repo"), fromURL)
		}
	}
	return cmp.Or(fromRepo, fromFlag, fromURL)
}

// validHost は、host と path（owner/repo）が正しい文字だけなら、正規化した host を返す。
// ポートが違えば別のサーバーなので、ポートは落とさない。
func validHost(host, path string) string {
	host = normalizeHost(host)
	if !remote.FromCredential(host, path).IsForge() {
		return ""
	}
	return host
}

// normalizeHost は、コマンドに書かれたホストを、設定やほかのホストと比べられる形に揃える。
func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimRight(host, "/"))
}

// urlHost は、http(s) の URL のホストを、ポートなども含めて書いてあるとおりに返す。URL でなければ空。
func urlHost(s string) string {
	if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
		return ""
	}
	_, rest, _ := strings.Cut(s, "://")
	host, _, _ := strings.Cut(rest, "/")
	return host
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
// short は、短いほうの書き方（targetRepoFlag か shortRepoFlag）。
func repoFlagValue(argv []string, i int, short *regexp.Regexp) (string, bool) {
	if v, ok := flagValue(argv, i, "--repo"); ok {
		return v, true
	}
	m := short.FindStringSubmatch(argv[i])
	if m == nil {
		return "", false
	}
	if m[1] == "" && i+1 < len(argv) {
		return argv[i+1], true
	}
	return m[1], true
}

// commandName は、実行するコマンドの名前をディレクトリと .exe を除いて返す。argv が空なら空。
func commandName(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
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
//
// GH_TOKEN / FGJ_TOKEN にホスト名は入っていないので、gh / fgj が判定したホストと
// ラッパーが判定したホストがずれると、**別サーバー宛にそのトークンを送ってしまう**。
// 送った先が弾くので操作自体は失敗するが、資格情報は既に渡っている。
// ずれていたら実行前に止める。
//
// targetFromArgv と違い、宛先かもしれないものを広く拾う。-- の後ろも見る。
//
// 宛先のホストが無いときは検査しない。渡るのは forge.BlockedToken だけで、漏れるものが無い。
func checkHostMismatch(plan *forge.Plan, argv []string) error {
	resolved := plan.Target.Host
	if resolved == "" {
		return nil
	}

	// -R や URL は、git diff や grep などでは別の意味になるので、gh / fgj を直接実行するときだけ見る。
	isGH, isFgj := mentionsCLI(filepath.Base(argv[0]))
	direct := isGH || isFgj
	if !direct {
		// env や timeout から起動する gh / fgj。それより前の --hostname は、docker run などのもの。
		i := slices.IndexFunc(argv, func(a string) bool {
			gh, fgj := mentionsCLI(a)
			return gh || fgj
		})
		if i < 0 {
			return nil
		}
		argv = argv[i:]
		for _, a := range argv {
			gh, fgj := mentionsCLI(a)
			isGH, isFgj = isGH || gh, isFgj || fgj
		}
	}

	mismatch := func(source, host string) error {
		if host == "" || normalizeHost(host) == normalizeHost(resolved) {
			return nil
		}
		harm := "%[2]s で使えるトークンは渡らず、このまま実行しても認証エラーになるので止めた"
		if plan.Kind() == config.KindForgejo && isFgj || plan.Kind() == config.KindGitHubApp && isGH && ghTokenHost(host) != "" {
			harm = "このまま実行すると %[3]s のトークンを %[2]s へ送ってしまうので止めた"
		}
		return fmt.Errorf(
			"%[1]s %[2]s を指しているが、宛先は %[3]s に決まっている。"+harm+
				"（`narikiri run` に --host / --repo を付けているなら、コマンドの宛先と揃えるか外す。"+
				"付けていないなら、`narikiri run` に --host %[2]s --repo <owner>/<repo> を付ける）",
			source, host, resolved)
	}
	// PR の本文などに書いた URL を宛先と取り違えないよう、fgj の URL は api のときだけ見る。
	isAPI := slices.Contains(argv, "api")
	for i, a := range argv {
		var hosts []string
		if v, ok := flagValue(argv, i, "--hostname"); ok {
			hosts = append(hosts, v)
		}
		repo, _ := repoFlagValue(argv, i, shortRepoFlag)
		if direct && isFgj {
			hosts = append(hosts, repoHost(repo))
			if isAPI {
				hosts = append(hosts, urlHost(a))
			}
		}
		if direct && isGH {
			hosts = append(hosts, ghTokenHost(repo), ghTokenHost(a))
		}
		for _, host := range hosts {
			if err := mismatch("コマンドは", host); err != nil {
				return err
			}
		}
	}
	if direct && isGH {
		return mismatch("環境変数 GH_REPO は", ghTokenHost(os.Getenv("GH_REPO")))
	}
	return nil
}

// mentionsCLI は、引数 arg が gh / fgj を起動するものかもしれないかを返す。
//
// 名前だけを見る commandName と違い、fgj.cmd や fgj-dev のような名前と、bash -c 'fgj "$@"' のような
// スクリプトにも当てる。取り違えても止まるだけだが、見落とすとトークンを別のホストへ送る。
func mentionsCLI(arg string) (gh, fgj bool) {
	if cliEnvName.MatchString(arg) {
		return false, false
	}
	arg = cliEnvAssign.ReplaceAllString(arg, "")
	if !strings.ContainsAny(arg, " \t\r\n") {
		arg = filepath.Base(arg) // 途中のディレクトリの名前には当てない
	}
	return ghName.MatchString(arg), strings.Contains(strings.ToLower(arg), "fgj")
}

var (
	// ghName は、gh が前後の英字と続いていないものに当たる。ghc や high などには当てない。
	ghName = regexp.MustCompile(`(?i)(?:^|[^a-z])gh(?:[^a-z]|$)`)
	// cliEnvName は、docker run -e GH_TOKEN のように、gh / fgj に渡す環境変数を書いた引数。
	cliEnvName = regexp.MustCompile(`^(?:-e|--env=)?(?:GH|FGJ)_(?:TOKEN|ENTERPRISE_TOKEN|HOST|HOSTNAME|REPO)(?:=\S*)?$`)
	// cliEnvAssign は、GH_DEBUG=1 のような、そのほかの環境変数の名前の部分。値は FGJ_BIN=/opt/fgj のように実行する名前でありうるので、残して見る。
	cliEnvAssign = regexp.MustCompile(`^(?:-e|--env=)?(?:GH|FGJ)_[A-Z_]+=`)
)

// ghTokenHost は、s の先頭が、github.com のほかに gh が GH_TOKEN を送るホスト（ghe.com のサブドメインと
// github.localhost）なら、それを返す。先頭の --name=、-x=、スキーム://、user@ は飛ばす。
// ほかのホストには GH_ENTERPRISE_TOKEN を送り、それは塞いである。
func ghTokenHost(s string) string {
	m := ghTokenHostPrefix.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return m[1]
}

var ghTokenHostPrefix = regexp.MustCompile(`(?i)^(?:--?[a-z-]+=)?(?:[a-z+]+://)?(?:[^@/]*@)?([a-z0-9.-]+\.ghe\.com|[a-z0-9.-]*github\.localhost)(?:[:/?#]|$)`)

// targetRepoFlag は、宛先を読むときの -R。-R、-R<値>、-R=<値> と、-dR のように R で終わるまとめ書きに当たる。
// R の後ろにも続くまとめ書き（-bRelease/notes など）は、ほかのオプションの値と見分けられないので当てない。
var targetRepoFlag = regexp.MustCompile(`^-(?:[a-z]*R|R=?(.+))$`)

// shortRepoFlag は、checkHostMismatch が見る -R。まとめ書きは、値が続いていても当てる。
var shortRepoFlag = regexp.MustCompile(`^-[a-z]*R=?(.*)$`)

// repoHost は [HOST/]OWNER/REPO の HOST を返す。書かれていなければ空。
func repoHost(repo string) string {
	parts := strings.Split(repo, "/")
	if len(parts) != 3 {
		return ""
	}
	return parts[0]
}

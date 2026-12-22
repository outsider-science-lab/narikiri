package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/remote"
)

// GH_TOKEN / FGJ_TOKEN にホスト名は入っていないので、内側のコマンドが別ホストを
// 指していると、そのトークンが別サーバーへ送られてしまう。実行前に止める。
func TestCheckHostMismatch(t *testing.T) {
	tests := []struct {
		name     string
		resolved string
		argv     []string
		wantErr  bool
	}{
		{"ホストが一致していれば通す", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname", "code.ledyba.org"}, false},
		{"--hostname が無ければ通す", "code.ledyba.org",
			[]string{"fgj", "pr", "list"}, false},
		{"ずれていたら止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname", "git.example.com"}, true},
		{"= 形式でも止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname=git.example.com"}, true},
		{"fgj の -R に書いたホストがずれていたら止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "-R", "git.example.com/owner/repo"}, true},
		{"つなげて書いた -R でも止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "-Rgit.example.com/owner/repo"}, true},
		{"--repo= でも止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--repo=git.example.com/owner/repo"}, true},
		{"= でつなげた -R でも止める", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "-R=git.example.com/owner/repo"}, true},
		{"ほかの短いオプションとまとめた -R でも止める", "code.ledyba.org",
			[]string{"fgj", "pr", "close", "1", "-dR", "git.example.com/owner/repo"}, true},
		{"まとめ書きの -R に値をつなげても止める", "code.ledyba.org",
			[]string{"fgj", "pr", "close", "1", "-dRgit.example.com/owner/repo"}, true},
		{"fgj api に別のホストの URL を渡したら止める", "code.ledyba.org",
			[]string{"fgj", "api", "-X", "GET", "https://git.example.com/api/v1/user"}, true},
		{"ポートが違えば別のサーバーなので止める", "code.ledyba.org",
			[]string{"fgj", "api", "http://code.ledyba.org:8080/api/v1/user"}, true},
		{"fgj api でも宛先のホストの URL なら通す", "code.ledyba.org",
			[]string{"fgj", "api", "https://code.ledyba.org/api/v1/user"}, false},
		{"api 以外の URL は宛先ではない", "code.ledyba.org",
			[]string{"fgj", "issue", "create", "-t", "https://git.example.com/owner/repo"}, false},
		{"-R のホストが一致していれば通す", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "-R", "code.ledyba.org/owner/repo"}, false},
		{"-R にホストが無ければ通す", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "-R", "owner/repo"}, false},
		{"git diff の -R はリポジトリの指定ではない", "code.ledyba.org",
			[]string{"git", "diff", "-R", "cmd/testdata/file"}, false},
		{"フォージ無しの宛先は判定しない", "",
			[]string{"fgj", "pr", "list", "--hostname", "git.example.com"}, false},

		{"大文字と末尾の / は同じホスト", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "--hostname", "CODE.ledyba.org/"}, false},
		{"-R のホストも、ポートが違えば別のサーバー", "code.ledyba.org",
			[]string{"fgj", "pr", "list", "-R", "code.ledyba.org:3000/owner/repo"}, true},
		{"ほかのコマンドから起動する fgj の --hostname も見る", "code.ledyba.org",
			[]string{"env", "X=1", "fgj.exe", "pr", "list", "--hostname", "git.example.com"}, true},
		{"ほかのコマンドから起動する gh の --hostname も見る", "github.com",
			[]string{"timeout", "30", "/usr/bin/gh", "api", "user", "--hostname=x.ghe.com"}, true},
		{"git の --hostname は宛先ではない", "code.ledyba.org",
			[]string{"git", "--hostname", "web"}, false},
		{"docker の --hostname は宛先ではない", "code.ledyba.org",
			[]string{"docker", "run", "--hostname", "web", "alpine"}, false},
		{"gh / fgj より前の --hostname は、そのコマンドのもの", "code.ledyba.org",
			[]string{"docker", "run", "--hostname", "web", "tools", "fgj", "pr", "list"}, false},
		{"ほかのコマンドの -R は見ない", "code.ledyba.org",
			[]string{"grep", "fgj", "-R", "a/b/c"}, false},

		{"gh の --hostname", "github.com",
			[]string{"gh", "api", "user", "--hostname", "git.example.com"}, true},
		{"gh の -R が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "pr", "list", "-R", "x.ghe.com/owner/repo"}, true},
		{"つなげて書いた -R が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "pr", "list", "-dRX.GHE.com/owner/repo"}, true},
		{"--repo= が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "pr", "list", "--repo=https://x.ghe.com/owner/repo"}, true},
		{"gh の引数の URL が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "pr", "view", "https://x.ghe.com/owner/repo/pull/1"}, true},
		{"gh の引数の ssh の URL が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "repo", "clone", "ssh://git@x.ghe.com:22/owner/repo"}, true},
		{"gh の引数の scp 風の URL が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "repo", "clone", "git@x.ghe.com:owner/repo"}, true},
		{"gh の引数の HOST/OWNER/REPO が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "repo", "view", "-b", "main", "x.ghe.com/owner/repo"}, true},
		{"gh の長いオプションの値が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "issue", "develop", "1", "--branch-repo=x.ghe.com/owner/repo"}, true},
		{"= を付けた短いオプションの値が ghe.com のテナントを指す", "github.com",
			[]string{"gh", "repo", "sync", "-s=x.ghe.com/owner/repo"}, true},
		{"github.localhost にも GH_TOKEN を送る", "github.com",
			[]string{"gh", "pr", "list", "-R", "github.localhost/owner/repo"}, true},
		{"つなげて書いた値が github.localhost を指す", "github.com",
			[]string{"gh", "repo", "create", "-pgithub.localhost/owner/repo"}, true},
		{"本文の途中の ghe.com は宛先ではない", "github.com",
			[]string{"gh", "issue", "create", "-b", "詳細は https://x.ghe.com/owner/repo"}, false},
		{"名前の終わりが似ているだけの別のホスト", "github.com",
			[]string{"gh", "pr", "list", "-R", "notghe.com/owner/repo"}, false},
		{"GH_TOKEN を送らないホスト", "github.com",
			[]string{"gh", "pr", "list", "-R", "git.example.com/owner/repo"}, false},
		{"gh の -bRefs/heads/x は -R ではない", "github.com",
			[]string{"gh", "pr", "create", "-bRefs/heads/x"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHostMismatch(planFor(tt.resolved), tt.argv)
			if (err != nil) != tt.wantErr {
				t.Errorf("checkHostMismatch() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// planFor は、トークンのある宛先 host の Plan を作る。host が空なら、宛先の無い Plan。
func planFor(host string) *forge.Plan {
	c := &config.Character{Forges: map[string]*config.Forge{
		"github.com":      {Kind: config.KindGitHubApp},
		"code.ledyba.org": {Kind: config.KindForgejo},
	}}
	return forge.Resolve(c, remote.Target{Host: host})
}

// gh / fgj と分かる名前なら、どう起動しても、別のホストを指す --hostname を止める。
func TestCheckHostMismatchCLINames(t *testing.T) {
	stop := [][]string{
		{"fgj.cmd"}, {"fgj.BAT"}, {"fgj-dev"}, {"fgj_dev"}, {"fgj2"}, {"fgjdev"}, {"my-fgj"}, {filepath.Join("fgj tools", "fgj-dev.exe")},
		{"gh.cmd"}, {"gh-dev"}, {"gh_2.101"}, {"my-gh"},
		{"env", "X=1", "fgj.cmd"}, {"timeout", "30", "fgj-dev"}, {"timeout", "30", filepath.Join("my tools", "fgj.exe")},
		{"env", "-S", "fgj pr list"}, {"bash", "-c", `fgj "$@"`, "_"}, {"bash", "-c", `fgj "$@" >/dev/null`, "_"}, {"bash", "-c", `FGJ_TOKEN=$T fgj "$@"`, "_"},
		{"FGJ.CMD"}, {"FGJ_DEV"}, {"env", "FGJ_BIN=/opt/fgj", "bash", "x.sh"}, {"env", "GH_DEBUG=1", "fgj"}, {"docker", "run", "-e", "FGJ_TOKEN", "tools", "fgj-dev"},
	}
	pass := [][]string{
		{"docker", "run"}, {"docker", "run", "-e", "GH_TOKEN"}, {"docker", "run", "-eFGJ_TOKEN"}, {"docker", "run", "--env=FGJ_TOKEN=x"}, {"docker", "run", "-e", "GH_DEBUG=1"},
		{"ghc"}, {"git", "clone", "https://github.com/o/r"}, {"docker", "run", "-v", "/home/gh/data:/data"}, {"high"},
	}
	for want, argvs := range map[bool][][]string{true: stop, false: pass} {
		for _, argv := range argvs {
			argv = append(argv, "--hostname", "git.example.com")
			if err := checkHostMismatch(planFor("code.ledyba.org"), argv); (err != nil) != want {
				t.Errorf("%q: error = %v, want 止める = %v", argv, err, want)
			}
		}
	}
	// 直接実行するときは、-R と URL も見る。
	for _, argv := range []string{"fgj.cmd pr list -R git.example.com/o/r", "fgj-dev api https://git.example.com/api/v1/user"} {
		if err := checkHostMismatch(planFor("code.ledyba.org"), strings.Fields(argv)); err == nil {
			t.Errorf("%s を止めていない", argv)
		}
	}
}

// トークンを送ってしまうと書くのは、本物のトークンがそのホストへ渡るときだけ。
func TestCheckHostMismatchMessage(t *testing.T) {
	const sends, blocked = "のトークンを", "認証エラーになる"
	for _, tt := range []struct{ host, argv, want, noWant string }{
		{"code.ledyba.org", "fgj pr list --hostname git.example.com", "code.ledyba.org " + sends + " git.example.com へ送ってしまう", blocked},
		{"github.com", "gh api https://x.ghe.com/user", "github.com " + sends + " x.ghe.com へ送ってしまう", blocked},
		{"code.ledyba.org", "gh api https://x.ghe.com/user", blocked, sends},
		{"code.ledyba.org", "env gh api user --hostname github.com", blocked, sends},
		{"github.com", "gh api user --hostname git.example.com", blocked, sends}, // GH_ENTERPRISE_TOKEN を送る。塞いである
		{"github.com", "fgj api user --hostname code.ledyba.org", blocked, sends},
	} {
		err := checkHostMismatch(planFor(tt.host), strings.Fields(tt.argv))
		if err == nil || !strings.HasPrefix(err.Error(), "コマンドは ") || !strings.Contains(err.Error(), "`narikiri run` に --host") ||
			!strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), tt.noWant) {
			t.Errorf("%s: error = %v, want %q を含み、%q を含まない", tt.argv, err, tt.want, tt.noWant)
		}
	}
}

// gh は、-R が無ければ GH_REPO の指すホストへつなぐ。
func TestCheckHostMismatchGHRepo(t *testing.T) {
	for _, tt := range []struct {
		repo, argv string
		wantErr    bool
	}{
		{"x.ghe.com/owner/repo", "gh pr list", true},
		{"https://x.ghe.com/owner/repo", "gh pr list", true},
		{"owner/repo", "gh pr list", false},
		{"git.example.com/owner/repo", "gh pr list", false}, // GH_TOKEN を送らないホスト
		{"x.ghe.com/owner/repo", "git status", false},
	} {
		t.Setenv("GH_REPO", tt.repo)
		err := checkHostMismatch(planFor("github.com"), strings.Fields(tt.argv))
		if (err != nil) != tt.wantErr || err != nil && !strings.Contains(err.Error(), "GH_REPO") {
			t.Errorf("GH_REPO=%s %s: error = %v, wantErr %v", tt.repo, tt.argv, err, tt.wantErr)
		}
	}
}

// 同じ名前が 2 つあると、Unix ではたいてい先のほう（親の環境 = 人間の側）が読まれる。
// 注入する変数は、親にあったものを残さず置き換える。
func TestMergeEnvReplacesParentValue(t *testing.T) {
	parent := []string{"PATH=/bin", "GH_TOKEN=human", "GH_TOKEN_NOTE=keep", "EMPTY="}
	got := mergeEnv(parent, map[string]string{"GH_TOKEN": "bot", "FGJ_TOKEN": "bot"})
	slices.Sort(got)

	want := []string{"EMPTY=", "FGJ_TOKEN=bot", "GH_TOKEN=bot", "GH_TOKEN_NOTE=keep", "PATH=/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("mergeEnv() = %v, want %v", got, want)
	}
}

// サブコマンドより前の、リポジトリの場所を決めるオプションだけを取り出す。
func TestGitLocation(t *testing.T) {
	tests := []struct {
		argv string
		want string
	}{
		{"git -C a commit", "-C a"},
		{"git -C a -C b status", "-C a -C b"}, // 重ねて書くと、git は前の -C からの相対パスとして読む
		{"git --git-dir a/.git --work-tree=a status", "--git-dir a/.git --work-tree=a"},
		{"git --git-dir=a/.git log", "--git-dir=a/.git"},
		{"git --work-tree a status", "--work-tree a"},
		{"git --bare -C a log", "--bare -C a"}, // --bare は、書いた時点の場所をリポジトリとして固定する
		{"/usr/bin/git -C a status", "-C a"},
		{"git.exe -C a status", "-C a"},

		// 値を取るほかのオプションを、サブコマンドや -C と取り違えない
		{"git -c user.name=x -C a status", "-C a"},
		{"git --namespace -C -C a status", "-C a"},
		{"git --no-pager -C a log", "-C a"},

		{"git status", ""},
		{"git commit -C HEAD", ""},
		{"git diff -C a b", ""},
		{"git -C", ""},
		{"make -C a", ""},
		{"gh -C a", ""},
	}
	for _, tt := range tests {
		t.Run(tt.argv, func(t *testing.T) {
			if got := strings.Join(gitLocation(strings.Fields(tt.argv)), " "); got != tt.want {
				t.Errorf("gitLocation(%q) = %q, want %q", tt.argv, got, tt.want)
			}
		})
	}
}

// 設定を渡すオプションも、並びを保って取り出す。
func TestGitGlobalOptions(t *testing.T) {
	for argv, want := range map[string]string{
		"git -c a.b=x -C a --config-env c.d=E --config-env=e.f=F --git-dir=g fetch -c x": "-c a.b=x -C a --config-env c.d=E --config-env=e.f=F --git-dir=g",
		"git --namespace -c -c a.b=x fetch":                                              "-c a.b=x",
		"git -c":                                                                         "",
		"make -c a.b=x":                                                                  "",
	} {
		if got := strings.Join(gitGlobalOptions(strings.Fields(argv)), " "); got != want {
			t.Errorf("gitGlobalOptions(%q) = %q, want %q", argv, got, want)
		}
	}
}

// writeRunConfig は、code.ledyba.org だけを設定したキャラクター koto を用意する。
func writeRunConfig(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "narikiri", "config.yaml")
	cfg := &config.Config{Characters: map[string]*config.Character{"koto": {
		FallbackIdentity: config.Identity{Name: "koto-fallback", Email: "fallback@example.com"},
		Forges: map[string]*config.Forge{"code.ledyba.org": {
			Kind: config.KindForgejo, Login: "koto", Email: "koto@example.com", Token: "pat-dummy",
		}},
	}}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	old := configPath
	configPath = path
	t.Cleanup(func() { configPath = old })
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func initRepo(t *testing.T, origin string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

// git -C で別のリポジトリを指したら、いまいる場所ではなく、指した先の origin で決める。
func TestRunEnvFollowsGitLocation(t *testing.T) {
	writeRunConfig(t)
	here := initRepo(t, "https://git.example.com/owner/repo.git")
	there := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	t.Chdir(here)

	tests := []struct {
		name      string
		argv      []string
		wantEmail string
		wantToken string
	}{
		{"-C が無ければいまいる場所", []string{"git", "status"}, "fallback@example.com", forge.BlockedToken},
		{"-C なら指した先", []string{"git", "-C", there, "status"}, "koto@example.com", "pat-dummy"},
		{"--git-dir でも指した先", []string{"git", "--git-dir=" + filepath.Join(there, ".git"), "status"}, "koto@example.com", "pat-dummy"},
		{"コマンドの中で移っても、起動した場所", []string{"bash", "-c", "cd '" + there + "' && git commit"}, "fallback@example.com", forge.BlockedToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := runEnv("koto", tt.argv, &bytes.Buffer{})
			if err != nil {
				t.Fatal(err)
			}
			if env["GIT_COMMITTER_EMAIL"] != tt.wantEmail || env["FGJ_TOKEN"] != tt.wantToken {
				t.Errorf("email = %q, token = %q, want %q, %q",
					env["GIT_COMMITTER_EMAIL"], env["FGJ_TOKEN"], tt.wantEmail, tt.wantToken)
			}
		})
	}
}

// --host / --repo で決めた宛先と、コマンドの指すホストが違えば、実行前に止める。
// 渡していなければコマンドに書いた宛先を使うので、設定の無いホストなら塞ぐだけで、止めない。
func TestRunEnvStopsHostMismatch(t *testing.T) {
	writeRunConfig(t)
	t.Chdir(initRepo(t, "https://code.ledyba.org/owner/repo.git"))
	argv := []string{"fgj", "pr", "list", "--hostname", "example.invalid"}

	env, err := runEnv("koto", argv, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if env["FGJ_TOKEN"] != forge.BlockedToken {
		t.Errorf("別のホストを指すコマンドに渡した FGJ_TOKEN = %q", env["FGJ_TOKEN"])
	}

	setTargetFlags(t, "code.ledyba.org", "owner/repo")
	env, err = runEnv("koto", argv, &bytes.Buffer{})
	if err == nil || env != nil {
		t.Errorf("別のホストへトークンを送るコマンドを止めていない: err = %v, env の有無 = %t", err, env != nil)
	}
}

// --repo だけを渡したとき、足りないホストは git -C が指した先の origin で補う。
func TestRunEnvRepoFlagFollowsGitLocation(t *testing.T) {
	writeRunConfig(t)
	there := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	t.Chdir(initRepo(t, "https://git.example.com/owner/repo.git"))
	setTargetFlags(t, "", "owner/other")

	env, err := runEnv("koto", []string{"git", "-C", there, "status"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if env["FGJ_HOST"] != "code.ledyba.org" {
		t.Errorf("FGJ_HOST = %q, want code.ledyba.org", env["FGJ_HOST"])
	}
}

// 設定の無いホストのリポジトリでも、手元の commit は止めずにキャラクターの名義で残す。
func TestRunEnvUnconfiguredHostAllowsLocalCommit(t *testing.T) {
	writeRunConfig(t)
	dir := initRepo(t, "https://git.example.com/owner/repo.git")
	t.Chdir(dir)

	var warn bytes.Buffer
	env, err := runEnv("koto", []string{"git", "commit"}, &warn)
	if err != nil {
		t.Fatalf("手元の操作まで止めてはいけない: %v", err)
	}
	// ホストが ~/.ssh/config の別名なら、setup では直らない。
	for _, want := range []string{"narikiri setup koto --host git.example.com", "フォージの別名なら、本来のホストの HTTPS の URL を使う"} {
		if !strings.Contains(warn.String(), want) {
			t.Errorf("警告に %q が無い: %q", want, warn.String())
		}
	}

	c := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "test")
	c.Env = mergeEnv(os.Environ(), env)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	out, err := exec.Command("git", "log", "-1", "--format=%an <%ae> %cn <%ce>").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "koto-fallback <fallback@example.com> koto-fallback <fallback@example.com>"
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("名義 = %q, want %q", got, want)
	}

	// 宛先のずれで止めるのは、送ると漏れるトークンがあるときだけ。
	if _, err := runEnv("koto", []string{"fgj", "pr", "list", "--hostname", "code.ledyba.org"}, &warn); err != nil {
		t.Errorf("渡すトークンが無いのに止めた: %v", err)
	}
}

// 宛先が無くても、git の HTTPS の認証は接続先で選べるので、clone のような操作を止めない。
// gh / fgj は接続先で選べないので、人間の認証に落ちないよう塞ぐ。ssh も、通してよい origin が無いので止まる。
func TestRunWithoutTarget(t *testing.T) {
	outside := t.TempDir()
	noRemote := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", noRemote).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	for _, tt := range []struct {
		name     string
		dir      string
		wantWarn bool // remote が無いリポジトリでの commit は普通の操作なので、警告しない
	}{
		{"リポジトリの外", outside, true},
		{"remote が無いリポジトリ", noRemote, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writeRunConfig(t)
			t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(tt.dir))
			t.Chdir(tt.dir)
			srv := newAuthServer(t)
			setHumanCredentials(t, srv.URL)
			// 認証サーバーのホストにもトークンを設定する。
			cfg, err := config.Load(configPath)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Characters["koto"].Forges["127.0.0.1"] = &config.Forge{
				Kind: config.KindForgejo, Login: "koto", Email: "koto@example.com", Token: "pat-local",
			}
			if err := cfg.Save(configPath); err != nil {
				t.Fatal(err)
			}

			var warn bytes.Buffer
			env, err := runEnv("koto", []string{"git", "clone", srv.URL + "/owner/repo.git"}, &warn)
			if err != nil {
				t.Fatalf("宛先が無いだけで止めてはいけない: %v", err)
			}
			if got := strings.Contains(warn.String(), "--host"); got != tt.wantWarn {
				t.Errorf("警告 = %q, want 警告の有無 = %v", warn.String(), tt.wantWarn)
			}
			for _, k := range []string{"GH_TOKEN", "GH_ENTERPRISE_TOKEN", "FGJ_TOKEN"} {
				if env[k] != forge.BlockedToken {
					t.Errorf("%s = %q, want %q", k, env[k], forge.BlockedToken)
				}
			}

			git := func(args ...string) string {
				t.Helper()
				c := exec.CommandContext(t.Context(), "git", args...)
				c.Env = mergeEnv(os.Environ(), env)
				out, err := c.CombinedOutput()
				if err == nil {
					t.Fatalf("git %v が成功した: %s", args, out)
				}
				return string(out)
			}

			out := git("clone", srv.URL+"/owner/repo.git", filepath.Join(t.TempDir(), "clone"))
			if got := srv.take(); !slices.Equal(got, []string{"koto:pat-local"}) {
				t.Errorf("送られた資格情報 = %v, want koto のものだけ: %s", got, out)
			}

			out = git("-c", "core.sshCommand=echo human-ssh >&2; false #", "ls-remote", "ssh://git@example.invalid/owner/repo.git")
			if strings.Contains(out, "human-ssh") || !strings.Contains(out, "ssh の接続を止めた") || !strings.Contains(out, "HTTPS") {
				t.Errorf("ssh が、案内を出して塞がれていない: %s", out)
			}
		})
	}
}

// resolve も run と同じく続け、git がリポジトリを開けなかった理由を見せる。
func TestResolveOutsideRepository(t *testing.T) {
	writeRunConfig(t)
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Setenv("LC_ALL", "C")
	t.Chdir(dir)

	var out bytes.Buffer
	resolveCmd.SetOut(&out)
	t.Cleanup(func() { resolveCmd.SetOut(nil) })
	if err := resolveCmd.RunE(resolveCmd, []string{"koto"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "gh / fgj の認証は塞ぐ") || !strings.Contains(out.String(), "not a git repository") {
		t.Errorf("塞ぐことと、その理由を出していない: %s", out.String())
	}
	// 実行するコマンドを取らないので、-R は案内しない。
	if !strings.Contains(out.String(), "（--host と --repo で渡す）") || strings.Contains(out.String(), "-R") {
		t.Errorf("resolve で使える直し方になっていない: %s", out.String())
	}
}

// origin が無く、ほかの remote だけがあっても、手元の操作は止めない。gh / fgj の認証は塞ぎ、直し方を出す。
func TestRunWithOtherRemoteOnly(t *testing.T) {
	writeRunConfig(t)
	dir := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	gitIn(t, dir, "remote", "rename", "origin", "upstream")
	t.Chdir(dir)

	code, stderr := narikiri(t, dir, nil, "run", "koto", "--", "git", "commit", "-q", "--allow-empty", "-m", "test")
	if code != 0 {
		t.Fatalf("commit の終了コード = %d\n%s", code, stderr)
	}
	for _, want := range []string{"ほかの remote（upstream）がある", "-R などでコマンドに書く", "`narikiri run` に --host と --repo を付ける"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("警告に %q が無い: %s", want, stderr)
		}
	}
	out, err := exec.Command("git", "log", "-1", "--format=%an <%ae> %cn <%ce>").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), "koto-fallback <fallback@example.com> koto-fallback <fallback@example.com>"; got != want {
		t.Errorf("名義 = %q, want %q", got, want)
	}

	for _, argv := range [][]string{{"gh", "pr", "list"}, {"fgj", "pr", "list"}} {
		env, err := runEnv("koto", argv, &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"GH_TOKEN", "GH_ENTERPRISE_TOKEN", "FGJ_TOKEN"} {
			if env[k] != forge.BlockedToken {
				t.Errorf("%v: %s = %q, want %q", argv, k, env[k], forge.BlockedToken)
			}
		}
	}
}

// 宛先が無ければ、fgj の -R だけで、そのホストのトークンと名義を選ぶ。
func TestRunEnvUsesRepoFlagWithoutTarget(t *testing.T) {
	t.Run("リポジトリの外", func(t *testing.T) { testRepoFlag(t, t.TempDir()) })
	t.Run("remote が無いリポジトリ", func(t *testing.T) {
		dir := t.TempDir()
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, out)
		}
		testRepoFlag(t, dir)
	})
}

func testRepoFlag(t *testing.T, dir string) {
	t.Helper()
	writeRunConfig(t)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)

	var warn bytes.Buffer
	env, err := runEnv("koto", []string{"fgj", "pr", "list", "-R", "code.ledyba.org/owner/repo"}, &warn)
	if err != nil {
		t.Fatal(err)
	}
	if env["FGJ_TOKEN"] != "pat-dummy" || env["FGJ_HOST"] != "code.ledyba.org" ||
		env["GH_TOKEN"] != forge.BlockedToken || env["GIT_AUTHOR_EMAIL"] != "koto@example.com" {
		t.Errorf("-R の宛先の認証と名義になっていない: %v", env)
	}
	if warn.Len() != 0 {
		t.Errorf("宛先が分かったのに警告した: %s", warn.String())
	}
	// gh / fgj が中で git を呼んでも、人間の ssh の鍵には落とさない。
	t.Setenv(asNarikiri, "1")
	t.Setenv("GIT_SSH_COMMAND", fakeSSH("human-ssh"))
	if out := lsRemote(t, env, "ssh://git@example.invalid/owner/repo.git"); strings.Contains(out, "human-ssh") || !strings.Contains(out, "ssh の接続を止めた") {
		t.Errorf("ssh が塞がれていない: %s", out)
	}

	// -R と --hostname が食い違えば、トークンを別のホストへ送らないよう止める。
	if _, err := runEnv("koto", []string{"fgj", "pr", "list", "-R", "code.ledyba.org/owner/repo", "--hostname", "git.example.com"}, &warn); err == nil {
		t.Error("-R と --hostname が食い違っているのに止めていない")
	}
}

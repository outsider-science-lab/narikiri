package cmd

import (
	"bytes"
	"cmp"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

// 親が GIT_CONFIG_* で渡した設定は、コマンドにも届く。
func TestRunKeepsParentGitConfig(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	parent := []string{
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=demo.x", "GIT_CONFIG_VALUE_0=from-parent",
		"GIT_CONFIG_KEY_1=demo.empty", "GIT_CONFIG_VALUE_1=", // 空文字は正しい値
	}

	code, stderr := narikiri(t, repo, parent, "run", "koto", "--",
		"git", "-c", `alias.x=!echo "x=[$(git config --get demo.x)] empty=[$(git config --get demo.empty)]" >&2`, "x")
	if code != 0 || !strings.Contains(stderr, "x=[from-parent] empty=[]") {
		t.Errorf("親の設定が届いていない。終了コード = %d\n%s", code, stderr)
	}
}

// 親の GIT_CONFIG_* に人間の credential helper があっても、送られるのは bot の認証だけ。
func TestRunEnvParentCredentialHelperIsNotUsed(t *testing.T) {
	const human = "!f() { echo username=human-parent; echo password=x; }; f"
	srv := newAuthServer(t)
	for _, tt := range []struct {
		name   string
		forges map[string]*config.Forge
		want   []string
	}{
		{"トークンのあるホスト", map[string]*config.Forge{"127.0.0.1": {
			Kind: config.KindForgejo, Login: "koto-local", Email: "koto@example.com", Token: "pat-local",
		}}, []string{"koto-local:pat-local"}},
		{"トークンの無いホスト", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writeRunConfig(t)
			addForges(t, tt.forges)
			setHumanCredentials(t, srv.URL)
			t.Setenv("GIT_CONFIG_COUNT", "4")
			for i, kv := range [][2]string{
				{"credential.helper", human},
				{"credential." + srv.URL + ".helper", human},
				{"credential." + srv.URL + ".username", "human-parent"},
				{"credential." + srv.URL + ".useHttpPath", "false"},
			} {
				t.Setenv("GIT_CONFIG_KEY_"+strconv.Itoa(i), kv[0])
				t.Setenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i), kv[1])
			}
			t.Chdir(initRepo(t, "https://code.ledyba.org/owner/repo.git"))

			env, err := runEnv("koto", []string{"git", "fetch"}, &bytes.Buffer{})
			if err != nil {
				t.Fatal(err)
			}
			out := lsRemote(t, env, srv.URL+"/owner/repo.git")
			if got := srv.take(); !slices.Equal(got, tt.want) {
				t.Errorf("送られた資格情報 = %v, want %v: %s", got, tt.want, out)
			}
		})
	}
}

// 親の git -c は GIT_CONFIG_PARAMETERS で届き、GIT_CONFIG_COUNT より後に読まれる（フックや rebase --exec の中など）。
// そこで helper を消したり入れ替えたりしていても、送られるのは bot の認証だけ。
// 起動した場所の宛先のトークンを取れないときも変わらない。
func TestRunEnvParentOptionCredentialHelperIsNotUsed(t *testing.T) {
	const human = "!f() { echo username=human-option; echo password=it\\'s!; }; f"
	srv := newAuthServer(t)
	for _, tt := range []struct {
		name   string
		origin string // 空なら、トークンのあるホスト
		opts   []string
	}{
		{"リセットだけ", "", []string{"-c", "credential.helper="}},
		{"リセットと helper", "", []string{"-c", "credential.helper=", "-c", "credential.helper=" + human}},
		{"URL 付きの helper", "", []string{"-c", "credential." + srv.URL + ".helper=" + human, "-c", "credential." + srv.URL + ".useHttpPath=false"}},
		{"設定の無いホストの中", "https://git.example.com/owner/repo.git", []string{"-c", "credential.helper=", "-c", "credential.helper=" + human}},
		{"App の鍵が壊れたホストの中", "https://github.com/owner/repo.git", []string{"-c", "credential.helper=", "-c", "credential.helper=" + human}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writeRunConfig(t)
			addForges(t, map[string]*config.Forge{
				"127.0.0.1":  {Kind: config.KindForgejo, Login: "koto-local", Email: "koto@example.com", Token: "pat-local"},
				"github.com": {Kind: config.KindGitHubApp, AppID: 1, Slug: "koto", BotUserID: 42, PrivateKey: "broken"}, // 通信の前に失敗する
			})
			setHumanCredentials(t, srv.URL)
			t.Chdir(initRepo(t, cmp.Or(tt.origin, "https://code.ledyba.org/owner/repo.git")))
			t.Setenv("GIT_CONFIG_PARAMETERS", gitParameters(t, append(tt.opts, "-c", "demo.x=from-parent")...))

			var warn bytes.Buffer
			env, err := runEnv("koto", []string{"git", "fetch"}, &warn)
			if err != nil {
				t.Fatal(err)
			}
			if failed := warn.Len() > 0; failed != (tt.origin != "") {
				t.Fatalf("前提: トークンを取れなかった = %v: %s", failed, warn.String())
			}
			out := lsRemote(t, env, srv.URL+"/owner/repo.git")
			if got := srv.take(); !slices.Equal(got, []string{"koto-local:pat-local"}) {
				t.Errorf("送られた資格情報 = %v, want bot のものだけ: %s", got, out)
			}

			c := exec.Command("git", "config", "--get", "demo.x")
			c.Env = mergeEnv(os.Environ(), env)
			if out, err := c.Output(); err != nil || strings.TrimSpace(string(out)) != "from-parent" {
				t.Errorf("親の -c の設定が残っていない: %q, %v", out, err)
			}
		})
	}
}

// gitParameters は、git に opts を渡したときに、git 自身が子に渡す GIT_CONFIG_PARAMETERS を返す。
func gitParameters(t *testing.T, opts ...string) string {
	t.Helper()
	out, err := exec.Command("git", append(opts, "-c", `alias.x=!printf %s "$GIT_CONFIG_PARAMETERS"`, "x")...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// 壊れているかの判断は、git 自身と同じになる。
func TestCheckParentGitParametersMatchesGit(t *testing.T) {
	writeRunConfig(t)
	t.Chdir(t.TempDir())
	broken := 0
	for _, params := range []string{
		"", "'a.b=c'", "'a.b'", "'a.b'='c'", "'a.b'=", "'a.b=c' 'd.e'='f'\t'g.h=i' ", `'a.b=it'\''s'\!''`, `'a.x'\''y.b'='c'`, "'a.b=c\nd'", "' a.b =c'",

		" ", " 'a.b=c'", "a.b=c", "'a.b=c", "'a.b=c''d.e=f'", "'a.b=c'x", "'a.b'=c", "'a.b'='c'x", "'a.b'='c", `'a.b=c\'`, `'a.b=c'\'x`, `'a.b=c'\x''`,
		"''", "'=c'", "'a=c'", "'a'='c'", "' a.b '='c'",
	} {
		t.Setenv("GIT_CONFIG_PARAMETERS", params)
		out, gitErr := exec.Command("git", "config", "--list").CombinedOutput()
		if gitErr != nil {
			broken++
		}
		if err := checkParentGitParameters(); (err != nil) != (gitErr != nil) {
			t.Errorf("GIT_CONFIG_PARAMETERS=%q: %v, git は %v: %s", params, err, gitErr, out)
		}
	}
	if broken < 10 {
		t.Errorf("git が壊れていると答えたのは %d 個。答え合わせになっていない", broken)
	}
}

// 設定の名前として読めるかの判断も、git 自身と同じになる。
func TestGitConfigKeyMatchesGit(t *testing.T) {
	writeRunConfig(t)
	t.Chdir(t.TempDir())
	for _, key := range []string{
		"a.b", "A-1.B-2", "1.b", "a.any thing/=.b", "a..b", ".x.b", "url.https://host/.insteadOf",
		"", "foo", ".", "a.", ".b", "a.1", "a.-b", "a.b_c", "a_b.c", "a b.c", "a.b ", "a.x\ny.b",
	} {
		c := exec.Command("git", "config", "--list")
		c.Env = append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0="+key, "GIT_CONFIG_VALUE_0=")
		out, err := c.CombinedOutput()
		if got := isGitConfigKey(key); got != (err == nil) {
			t.Errorf("isGitConfigKey(%q) = %t, git は %v: %s", key, got, err, out)
		}
	}
}

// 親の GIT_CONFIG_* が壊れていると git はどこでも動かない。リポジトリの外と取り違えずに止まる。
func TestRunStopsOnBrokenParentGitConfig(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	key0, value0 := "GIT_CONFIG_KEY_0=demo.x", "GIT_CONFIG_VALUE_0=y"
	tests := []struct {
		name   string
		parent []string
		want   string // 空なら止まらない
	}{
		{"数でない", []string{"GIT_CONFIG_COUNT=abc"}, `GIT_CONFIG_COUNT が壊れている（"abc"）`},
		{"負の数", []string{"GIT_CONFIG_COUNT=-1"}, `GIT_CONFIG_COUNT が壊れている（"-1"）`},
		{"大きすぎる数", []string{"GIT_CONFIG_COUNT=99999999999999999999"}, "GIT_CONFIG_COUNT が壊れている"},
		{"KEY が足りない", []string{"GIT_CONFIG_COUNT=2", key0, value0}, "GIT_CONFIG_KEY_1 が無い"},
		{"VALUE が足りない", []string{"GIT_CONFIG_COUNT=1", key0}, "GIT_CONFIG_VALUE_0 が無い"},

		{"KEY が空", []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=", value0}, `GIT_CONFIG_COUNT が壊れている（GIT_CONFIG_KEY_0 の ""`},
		{"KEY に . が無い", []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=foo", value0}, `GIT_CONFIG_COUNT が壊れている（GIT_CONFIG_KEY_0 の "foo"`},
		{"-c の引用が壊れている", []string{"GIT_CONFIG_PARAMETERS=a.b=c"}, "GIT_CONFIG_PARAMETERS が壊れている"},

		{"COUNT が空", []string{"GIT_CONFIG_COUNT="}, ""},
		{"COUNT が無く KEY だけがある", []string{key0}, ""},
		{"VALUE が空文字", []string{"GIT_CONFIG_COUNT=1", key0, "GIT_CONFIG_VALUE_0="}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := narikiri(t, repo, tt.parent, "run", "koto", "--", "git", "rev-parse", "--git-dir")
			if tt.want == "" {
				if code != 0 {
					t.Errorf("終了コード = %d, want 0\n%s", code, stderr)
				}
				return
			}
			if code != exitNarikiri || !strings.Contains(stderr, tt.want) || strings.Contains(stderr, "宛先を決められない") {
				t.Errorf("終了コード = %d, want %d と %q\n%s", code, exitNarikiri, tt.want, stderr)
			}
		})
	}
}

// addForges は、writeRunConfig が用意したキャラクター koto にホストの設定を足す。
func addForges(t *testing.T, forges map[string]*config.Forge) {
	t.Helper()
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	for host, f := range forges {
		cfg.Characters["koto"].Forges[host] = f
	}
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
}

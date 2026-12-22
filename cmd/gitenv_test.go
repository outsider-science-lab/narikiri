package cmd

import (
	"bytes"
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
			if code != exitNarikiri || !strings.Contains(stderr, tt.want) || strings.Contains(stderr, "宛先が無い") {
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

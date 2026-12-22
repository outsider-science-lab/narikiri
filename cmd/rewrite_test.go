package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// 設定のあるホストへの ssh の URL は、どの書き方でも、git が HTTPS に読み替える。
// 利用者の規則が代わりに読み替えてしまわないよう、git の設定は置かない。
func TestRunEnvRewritesSSHToHTTPS(t *testing.T) {
	writeRunConfig(t)
	// origin は別のホスト。ほかの remote と引数にしか出てこないポートとユーザー名も拾う。
	repo := initRepo(t, "https://git.example.com/owner/repo.git")
	gitIn(t, repo, "remote", "add", "mirror", "ssh://alice@Code.Ledyba.Org:2222/owner/repo.git")
	gitIn(t, repo, "remote", "set-url", "--add", "--push", "mirror", "ssh://bob@code.ledyba.org:2223/owner/repo.git")
	t.Chdir(repo)

	env, err := runEnv("koto", []string{"git", "fetch", "git+ssh://git@code.ledyba.org:2200/owner/repo.git"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	getURL := func(url string) string {
		t.Helper()
		c := exec.Command("git", "ls-remote", "--get-url", url)
		c.Env = mergeEnv(os.Environ(), env)
		out, err := c.Output()
		if err != nil {
			t.Fatalf("git ls-remote --get-url %s: %v", url, err)
		}
		return strings.TrimSpace(string(out))
	}

	for _, url := range []string{
		"ssh://git@code.ledyba.org/owner/repo.git",
		"ssh://git@code.ledyba.org:22/owner/repo.git",
		"ssh://code.ledyba.org/owner/repo.git",
		"ssh://code.ledyba.org:22/owner/repo.git",
		"git@code.ledyba.org:owner/repo.git",
		"git@code.ledyba.org:/owner/repo.git",
		"code.ledyba.org:owner/repo.git",
		"code.ledyba.org:/owner/repo.git",
		"ssh://alice@Code.Ledyba.Org:2222/owner/repo.git",
		"ssh://bob@code.ledyba.org:2223/owner/repo.git",
		"git+ssh://git@code.ledyba.org:2200/owner/other.git",
	} {
		want := "https://code.ledyba.org/owner/repo.git"
		if strings.HasSuffix(url, "other.git") {
			want = "https://code.ledyba.org/owner/other.git"
		}
		if got := getURL(url); got != want {
			t.Errorf("%s は %s になる, want %s", url, got, want)
		}
	}
	for _, url := range []string{
		"git@git.example.com:owner/repo.git", // 設定の無いホスト
		"backup:/srv/git/owner/repo",
		"https://code.ledyba.org/owner/repo.git",
	} {
		if got := getURL(url); got != url {
			t.Errorf("%s が %s に変わった", url, got)
		}
	}
}

// setHumanGit は、人間の名義、資格情報、ssh が手元の git の設定に揃った状態を作る。
func setHumanGit(t *testing.T, srv *authServer) {
	t.Helper()
	setHumanCredentials(t, srv.URL)
	appendGlobalGitConfig(t, "[user]\n\tname = human\n\temail = human@example.com\n"+
		"[core]\n\tsshCommand = echo human-ssh >&2; false #\n")
}

// setHTTPSServer は、ホスト 127.0.0.1 への HTTPS の代わりに srv へつながるようにする。
// 利用者の規則は、同じ長さなら narikiri のものより先に読まれて勝つ。
//
// git remote -v の URL も書き換わるので、narikiri が読み替えの設定を作った後（runEnv の後）に呼ぶ。
func setHTTPSServer(t *testing.T, srv *authServer, prefixes ...string) {
	t.Helper()
	text := "[url \"" + srv.URL + "/\"]\n"
	for _, p := range prefixes {
		text += "\tinsteadOf = " + p + "\n"
	}
	appendGlobalGitConfig(t, text)
}

// ssh の origin への fetch と push は、bot のトークンで HTTPS に行く。人間の ssh は呼ばれない。
func TestRunEnvSSHOriginUsesBotToken(t *testing.T) {
	writeRunConfig(t)
	addForges(t, map[string]*config.Forge{"127.0.0.1": {
		Kind: config.KindForgejo, Login: "koto-local", Email: "koto@example.com", Token: "pat-local",
	}})
	srv := newAuthServer(t)
	const base = "ssh://git@127.0.0.1:2222/"
	setHumanGit(t, srv)

	repo := initRepo(t, base+"owner/repo.git")
	// submodule の URL は、相対でも絶対でも、親と同じ書き出しになる。
	for name, url := range map[string]string{"sub-abs": base + "owner/sub.git", "sub-rel": "../sub.git"} {
		addSubmodule(t, repo, name, url)
	}
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "test")
	t.Chdir(repo)

	env, err := runEnv("koto", []string{"git", "fetch"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasGitConfig(env, "url.https://127.0.0.1/.insteadOf", base) {
		t.Errorf("%s を HTTPS に読み替える設定が無い", base)
	}
	setHTTPSServer(t, srv, base)
	for _, args := range [][]string{
		{"ls-remote", "origin"},
		{"fetch", "origin"},
		{"push", "--dry-run", "origin", "HEAD:refs/heads/x"},
		{"submodule", "update", "--init", "sub-abs"},
		{"submodule", "update", "--init", "sub-rel"},
	} {
		out := failingGit(t, repo, env, args...)
		if got := srv.take(); !slices.Equal(got, []string{"koto-local:pat-local"}) || strings.Contains(out, "human-ssh") {
			t.Errorf("git %v: 送られた資格情報 = %v, want bot のものだけ: %s", args, got, out)
		}
	}
}

// 起動時にトークンを取れなくても、ssh の origin は HTTPS に読み替わる。
// 認証はつなぐときに取り直すので、そのとき取れれば通り、取れなければ何も送らずに止まる。
func TestRunEnvRewritesEvenWithoutToken(t *testing.T) {
	writeRunConfig(t)
	addForges(t, map[string]*config.Forge{"127.0.0.1": {
		Kind: config.KindGitHubApp, AppID: 1, Slug: "koto", BotUserID: 42, PrivateKey: "broken", // 通信の前に失敗する
	}})
	srv := newAuthServer(t)
	const base = "ssh://git@127.0.0.1:2222/"
	setHumanGit(t, srv)
	repo := initRepo(t, base+"owner/repo.git")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "test")
	t.Chdir(repo)

	var warn bytes.Buffer
	env, err := runEnv("koto", []string{"git", "push"}, &warn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "接続するときに取り直す") {
		t.Errorf("警告 = %q", warn.String())
	}
	if !hasGitConfig(env, "url.https://127.0.0.1/.insteadOf", base) {
		t.Errorf("%s を HTTPS に読み替える設定が無い", base)
	}

	setHTTPSServer(t, srv, base)
	commands := [][]string{{"ls-remote", "origin"}, {"push", "--dry-run", "origin", "HEAD:refs/heads/x"}}
	check := func(want []string, wantOut string) {
		t.Helper()
		for _, args := range commands {
			out := failingGit(t, repo, env, args...)
			if got := srv.take(); !slices.Equal(got, want) || strings.Contains(out, "human") || !strings.Contains(out, wantOut) {
				t.Errorf("git %v: 送られた資格情報 = %v, want %v と %q: %s", args, got, want, wantOut, out)
			}
		}
	}
	check(nil, "に渡す認証が無い")

	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Put("koto", "127.0.0.1", "owner", "ghs-later", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	check([]string{"x-access-token:ghs-later"}, "")
}

// git -C で指した先の remote を見る。
func TestRunEnvRewriteFollowsGitLocation(t *testing.T) {
	writeRunConfig(t)
	const base = "ssh://git@code.ledyba.org:2222/"
	there := initRepo(t, base+"owner/repo.git")
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(there))

	env, err := runEnv("koto", []string{"git", "-C", there, "fetch"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasGitConfig(env, "url.https://code.ledyba.org/.insteadOf", base) {
		t.Errorf("%s を HTTPS に読み替える設定が無い", base)
	}
}

// hasGitConfig は、env の GIT_CONFIG_* に key = value があるかを返す。
func hasGitConfig(env map[string]string, key, value string) bool {
	for name, k := range env {
		if n, ok := strings.CutPrefix(name, "GIT_CONFIG_KEY_"); ok && k == key && env["GIT_CONFIG_VALUE_"+n] == value {
			return true
		}
	}
	return false
}

// gitIn は dir で git を実行する。
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// addSubmodule は、url の submodule を、中身を取らずに repo に登録する。
func addSubmodule(t *testing.T, repo, name, url string) {
	t.Helper()
	gitIn(t, repo, "config", "-f", ".gitmodules", "submodule."+name+".path", name)
	gitIn(t, repo, "config", "-f", ".gitmodules", "submodule."+name+".url", url)
	gitIn(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+","+name)
}

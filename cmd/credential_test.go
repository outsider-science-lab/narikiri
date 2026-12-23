package cmd

import (
	"bytes"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// asNarikiri を立てて起動したテストのバイナリは、narikiri 本体として動く。
// credential.helper には os.Executable のパスが入るので、テストの中の git はこれを呼ぶ。
const asNarikiri = "NARIKIRI_TEST_AS_NARIKIRI"

// testPrograms は、テストのバイナリが、最初の引数の名前で起動されたときに動かすプログラム。
// asNarikiri は、narikiri が起動するコマンドにも引き継がれるので、それより先に見る。
var testPrograms = map[string]func(args []string){}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		if program, ok := testPrograms[os.Args[1]]; ok {
			program(os.Args[2:])
			os.Exit(0)
		}
	}
	if os.Getenv(asNarikiri) != "" {
		Execute()
		os.Exit(0)
	}
	// 塞いだ環境（README の「付け忘れを止める」）や narikiri run の中でテストを流しても、
	// 親の名義や認証の設定が入り込まないようにする。
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "NARIKIRI_SSH_") {
			os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}

// authServer は、認証を求め続け、送られてきた Basic 認証を "user:password" で記録するサーバー。
type authServer struct {
	*httptest.Server
	mu   sync.Mutex
	sent []string
}

func newAuthServer(t *testing.T) *authServer {
	s := &authServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); ok {
			s.mu.Lock()
			s.sent = append(s.sent, user+":"+pass)
			s.mu.Unlock()
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(s.Close)
	return s
}

// take は、前に呼んでから送られてきたものを返す。
func (s *authServer) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := slices.Compact(s.sent)
	s.sent = nil
	return got
}

// setHumanCredentials は、人間の資格情報が credential.helper（URL 付きの設定も含む）と
// GIT_ASKPASS のどちらからも出てくる状態を作る。
func setHumanCredentials(t *testing.T, url string) {
	t.Helper()
	dir := t.TempDir()
	helper := `"!f() { echo username=human-helper; echo password=x; }; f"`
	gitconfig := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(gitconfig, []byte("[credential]\n\thelper = "+helper+
		"\n[credential \""+url+"\"]\n\thelper = "+helper+"\n\tuseHttpPath = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	askpass := filepath.Join(dir, "askpass.sh")
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\necho human-askpass\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_ASKPASS", filepath.ToSlash(askpass))
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv(asNarikiri, "1")
}

// lsRemote は env を重ねて git ls-remote を実行し、失敗したときの出力を返す。
func lsRemote(t *testing.T, env map[string]string, url string) string {
	t.Helper()
	// このリポジトリ自身の git 設定に左右されないようにする
	return failingGit(t, t.TempDir(), env, "ls-remote", url)
}

// failingGit は env を重ねて dir で git を実行し、失敗したときの出力を返す。
func failingGit(t *testing.T, dir string, env map[string]string, args ...string) string {
	t.Helper()
	c := exec.CommandContext(t.Context(), "git", args...)
	c.Dir = dir
	c.Env = mergeEnv(os.Environ(), env)
	out, err := c.CombinedOutput()
	if err == nil {
		t.Fatalf("git %v が成功した: %s", args, out)
	}
	return string(out)
}

// appendGlobalGitConfig は、setHumanCredentials が用意した利用者の git の設定に text を足す。
func appendGlobalGitConfig(t *testing.T, text string) {
	t.Helper()
	f, err := os.OpenFile(os.Getenv("GIT_CONFIG_GLOBAL"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// トークンは、run を起動した場所の宛先ではなく、git が実際に接続したホストで選ぶ。
// 起動した場所にトークンがあっても、別のホストには送らない。
func TestRunEnvCredentialFollowsConnectedHost(t *testing.T) {
	writeRunConfig(t) // code.ledyba.org のほかに、下で 127.0.0.1 を足す
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Characters["koto"].Forges["127.0.0.1"] = &config.Forge{
		Kind: config.KindForgejo, Login: "koto-local", Email: "koto@example.com", Token: "pat-local",
	}
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	srv := newAuthServer(t) // 127.0.0.1 で待ち受ける
	configured := srv.URL + "/owner/repo.git"
	unconfigured := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/owner/repo.git"
	setHumanCredentials(t, srv.URL)

	// 前提: ラッパー無しなら helper の、helper を空にしただけなら GIT_ASKPASS の資格情報が送られる。
	// これが成り立たないと下の検査は空振りになる。
	lsRemote(t, nil, configured)
	if got := srv.take(); !slices.Equal(got, []string{"human-helper:x"}) {
		t.Fatalf("前提が崩れている。helper の資格情報が送られていない: %v", got)
	}
	lsRemote(t, map[string]string{
		"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "credential.helper", "GIT_CONFIG_VALUE_0": "",
	}, configured)
	if got := srv.take(); !slices.Equal(got, []string{"human-askpass:human-askpass"}) {
		t.Fatalf("前提が崩れている。GIT_ASKPASS の資格情報が送られていない: %v", got)
	}

	for _, origin := range []string{
		"https://code.ledyba.org/owner/repo.git", // トークンのあるホスト
		"https://git.example.com/owner/repo.git", // 設定の無いホスト
		"backup:/srv/git/owner/repo",             // フォージ無し
	} {
		t.Run(origin, func(t *testing.T) {
			t.Chdir(initRepo(t, origin))
			env, err := runEnv("koto", []string{"make", "release"}, &bytes.Buffer{})
			if err != nil {
				t.Fatal(err)
			}

			lsRemote(t, env, configured)
			if got := srv.take(); !slices.Equal(got, []string{"koto-local:pat-local"}) {
				t.Errorf("設定のあるホストに送られた資格情報 = %v, want そのホストのもの", got)
			}

			out := lsRemote(t, env, unconfigured)
			if got := srv.take(); len(got) != 0 {
				t.Errorf("設定の無いホストに資格情報が送られた: %v", got)
			}
			// 認証まで進んだうえで、理由を示して止まったことを見る。
			if !strings.Contains(out, "narikiri setup koto --host localhost") {
				t.Errorf("足りない設定を示していない: %s", out)
			}
		})
	}
}

// narikiri を起動できないときや、起動しても失敗したときも、人間の資格情報を聞きに行かずに止まる。
func TestCredentialHelperFailureStopsGit(t *testing.T) {
	writeRunConfig(t)
	srv := newAuthServer(t)
	setHumanCredentials(t, srv.URL)
	t.Chdir(initRepo(t, "https://code.ledyba.org/owner/repo.git"))
	env, err := runEnv("koto", []string{"git", "fetch"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	check := func(env map[string]string, want string) {
		t.Helper()
		out := lsRemote(t, env, srv.URL+"/owner/repo.git")
		if got := srv.take(); len(got) != 0 {
			t.Errorf("資格情報が送られた: %v", got)
		}
		if !strings.Contains(out, want) {
			t.Errorf("出力に %q が無い: %s", want, out)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	missing := maps.Clone(env)
	missing["GIT_CONFIG_VALUE_1"] = strings.Replace(env["GIT_CONFIG_VALUE_1"], filepath.ToSlash(exe), "/no/such/narikiri", 1)
	check(missing, "/no/such/narikiri: ")

	if err := os.Remove(configPath); err != nil {
		t.Fatal(err)
	}
	check(env, "設定が無い")
}

// GitHub のトークンは owner ごとに違うので、URL の owner のものを返す。
func TestCredentialGetGitHubOwner(t *testing.T) {
	writeRunConfig(t)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Characters["koto"].Forges["github.com"] = &config.Forge{
		Kind: config.KindGitHubApp, AppID: 1, Slug: "koto", BotUserID: 42, PrivateKey: "broken",
	}
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	// トークンはキャッシュから出させて、発行のための通信をしない。
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"alice", "bob"} {
		if err := cache.Put("koto", "github.com", owner, "ghs-"+owner, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	if err := cache.Put("ren", "github.com", "dave", "ghs-ren", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, in, want string
	}{
		{"alice", "protocol=https\nhost=github.com\npath=alice/repo.git\n\n", "username=x-access-token\npassword=ghs-alice\n"},
		{"bob", "capability[]=authtype\nprotocol=https\nhost=github.com\npath=bob/repo.git\nwwwauth[]=Basic realm=\"GitHub\"\n\n",
			"username=x-access-token\npassword=ghs-bob\n"},
		{"トークンを用意できない owner", "protocol=https\nhost=github.com\npath=carol/repo.git\n\n", ""},
		{"別のキャラクターのキャッシュを指す owner", "protocol=https\nhost=github.com\npath=..\\..\\ren\\github.com\\dave/repo.git\n\n", ""},
		{"パスが無い", "protocol=https\nhost=github.com\n\n", ""},
		{"ホストが無い", "protocol=https\n\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := credentialGet("koto", strings.NewReader(tt.in), &out)
			if (err != nil) != (tt.want == "") || out.String() != tt.want {
				t.Errorf("credentialGet() = %q, %v, want %q", out.String(), err, tt.want)
			}
		})
	}
}

// store と erase は git が結果を知らせてくるだけなので、トークンを出さない。
func TestCredentialAnswersOnlyGet(t *testing.T) {
	writeRunConfig(t)
	for action, want := range map[string]string{
		"get": "username=koto\npassword=pat-dummy\n", "store": "", "erase": "",
	} {
		c := exec.Command(os.Args[0], "--config", configPath, "credential", "koto", action)
		c.Env = append(os.Environ(), asNarikiri+"=1")
		c.Stdin = strings.NewReader("protocol=https\nhost=code.ledyba.org\npath=owner/repo.git\n\n")
		out, err := c.Output()
		if err != nil || string(out) != want {
			t.Errorf("credential koto %s = %q, %v, want %q", action, out, err, want)
		}
	}
}

// 空白や引用符の入ったパスでも、sh を通したあとに元の文字列へ戻る。
func TestShellQuote(t *testing.T) {
	for _, s := range []string{"C:/Program Files/narikiri.exe", "/home/o'brien/$HOME `x`/narikiri"} {
		c := exec.Command("git", "-c", "alias.x=!printf %s "+shellQuote(s), "x")
		c.Dir = t.TempDir() // このリポジトリの状態に左右されないようにする
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != s {
			t.Errorf("shellQuote(%q) を sh に通すと %q", s, out)
		}
	}
}

package forge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v88/github"
	"gopkg.in/yaml.v3"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// newTestCharacter は github.com と code.ledyba.org を設定済みのキャラクターを作る。
// GitHub 側はトークン発行にネットワークが要るので、ここでは名義の解決だけを見る。
func newTestCharacter(t *testing.T) *config.Character {
	t.Helper()

	src := `characters:
  koto:
    fallback_identity:
      name: koto[bot]
      email: 42+koto[bot]@users.noreply.github.com
    forges:
      github.com:
        kind: github-app
        app_id: 1
        slug: koto
        bot_user_id: 42
        private_key: |
          -----BEGIN RSA PRIVATE KEY-----
          -----END RSA PRIVATE KEY-----
      code.ledyba.org:
        kind: forgejo
        login: koto
        user_id: 7
        email: koto@example.com
        token: pat-xxxx
`
	var cfg config.Config
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatal(err)
	}
	c, err := cfg.Character("koto")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResolveIdentity(t *testing.T) {
	c := newTestCharacter(t)

	tests := []struct {
		name      string
		target    remote.Target
		wantKind  config.Kind
		wantEmail string
		wantEnv   []string
	}{
		{
			name:      "GitHub App のホストでは bot の noreply 名義になる",
			target:    remote.Target{Host: "github.com", Owner: "outsider-science-lab", Repo: "narikiri"},
			wantKind:  config.KindGitHubApp,
			wantEmail: "42+koto[bot]@users.noreply.github.com",
			wantEnv:   []string{"GH_TOKEN", "GH_HOST"},
		},
		{
			name:      "Forgejo では bot アカウントに登録したアドレスをそのまま使う",
			target:    remote.Target{Host: "code.ledyba.org", Owner: "outsider-science-lab", Repo: "narikiri"},
			wantKind:  config.KindForgejo,
			wantEmail: "koto@example.com",
			wantEnv:   []string{"FGJ_TOKEN", "FGJ_HOST"},
		},
		{
			name:      "フォージでない origin では名義だけ付ける",
			target:    remote.Parse("backup:/srv/git/outsider-science-lab/narikiri"),
			wantKind:  "",
			wantEmail: "42+koto[bot]@users.noreply.github.com",
			wantEnv:   nil,
		},
		{
			name:      "設定を持たないホストも名義だけになる",
			target:    remote.Target{Host: "gitlab.com", Owner: "owner", Repo: "repo"},
			wantKind:  "",
			wantEmail: "42+koto[bot]@users.noreply.github.com",
			wantEnv:   nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Resolve(c, tt.target)
			if p.Kind() != tt.wantKind {
				t.Errorf("Kind() = %q, want %q", p.Kind(), tt.wantKind)
			}
			if p.Identity.Email != tt.wantEmail {
				t.Errorf("Identity.Email = %q, want %q", p.Identity.Email, tt.wantEmail)
			}
			if strings.Join(p.TokenEnv(), ",") != strings.Join(tt.wantEnv, ",") {
				t.Errorf("TokenEnv() = %v, want %v", p.TokenEnv(), tt.wantEnv)
			}
		})
	}
}

func TestEnvForgejo(t *testing.T) {
	c := newTestCharacter(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}

	p := Resolve(c, remote.Target{Host: "code.ledyba.org", Owner: "outsider-science-lab", Repo: "narikiri"})
	env, err := p.Env(t.Context(), cache)
	if err != nil {
		t.Fatal(err)
	}

	if env["FGJ_TOKEN"] != "pat-xxxx" {
		t.Errorf("FGJ_TOKEN = %q, want %q", env["FGJ_TOKEN"], "pat-xxxx")
	}
	if env["FGJ_HOST"] != "code.ledyba.org" {
		t.Errorf("FGJ_HOST = %q", env["FGJ_HOST"])
	}
	// fgj は FGJ_HOST より FGJ_HOSTNAME を優先するので、親の環境の値を残さない。
	if env["FGJ_HOSTNAME"] != "code.ledyba.org" {
		t.Errorf("FGJ_HOSTNAME = %q", env["FGJ_HOSTNAME"])
	}
	if env["GIT_AUTHOR_NAME"] != "koto" || env["GIT_COMMITTER_EMAIL"] != "koto@example.com" {
		t.Errorf("名義が Forgejo のものになっていない: %v", env)
	}
}

// 人間の資格情報が先に使われないよう、既存のヘルパー一覧を空でリセットしてから登録する。
func TestCredentialConfig(t *testing.T) {
	got := CredentialConfig("!helper")
	want := []GitConfig{{"credential.helper", ""}, {"credential.helper", "!helper"}, {"credential.useHttpPath", "true"}}
	if !slices.Equal(got, want) {
		t.Errorf("CredentialConfig() = %q, want %q", got, want)
	}
}

// ホスト順に並び、urls からは、設定のあるホストの、まだ無い書き出しだけを足す。
func TestHTTPSRewrites(t *testing.T) {
	c := newTestCharacter(t)
	got := HTTPSRewrites(c, []string{
		"push", "ssh://git@Code.Ledyba.Org:2222/o/r", "ssh://git@Code.Ledyba.Org:2222/o/other", "git@github.com:o/r", "ssh://git@example.invalid:2222/o/r",
	})
	var want []GitConfig
	for _, host := range []string{"code.ledyba.org", "github.com"} {
		for _, prefix := range []string{
			"ssh://git@HOST/", "ssh://git@HOST:22/", "ssh://HOST/", "ssh://HOST:22/", "git@HOST:", "git@HOST:/", "HOST:", "HOST:/",
		} {
			want = append(want, GitConfig{"url.https://" + host + "/.insteadOf", strings.Replace(prefix, "HOST", host, 1)})
		}
		if host == "code.ledyba.org" {
			want = append(want, GitConfig{"url.https://code.ledyba.org/.insteadOf", "ssh://git@Code.Ledyba.Org:2222/"})
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("HTTPSRewrites() = %q, want %q", got, want)
	}
}

// 使えるトークンが無い枠も空けておかない。空いていると gh / fgj は設定ファイルにある
// 人間のトークンを使い、bot のつもりの操作が人間の名義で残る。
func TestEnvNeverLeavesTokenSlotEmpty(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c := newTestCharacter(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	// GitHub のトークンはキャッシュから出させて、発行のための通信をしない。
	if err := cache.Put("koto", "github.com", "owner", "ghs-xxxx", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		target   remote.Target
		wantGH   string
		wantFGJ  string
		wantName string
	}{
		{"GitHub の中では fgj を塞ぐ", remote.Target{Host: "github.com", Owner: "owner", Repo: "repo"},
			"ghs-xxxx", BlockedToken, "koto[bot]"},
		{"Forgejo の中では gh を塞ぐ", remote.Target{Host: "code.ledyba.org", Owner: "owner", Repo: "repo"},
			BlockedToken, "pat-xxxx", "koto"},
		{"フォージ無しでは両方塞ぐ", remote.Parse("backup:/srv/git/outsider-science-lab/narikiri"),
			BlockedToken, BlockedToken, "koto[bot]"},
		{"remote が無くても両方塞ぐ", remote.Target{},
			BlockedToken, BlockedToken, "koto[bot]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := Resolve(c, tt.target).Env(t.Context(), cache)
			if err != nil {
				t.Fatal(err)
			}
			for k, want := range map[string]string{
				"GH_TOKEN":            tt.wantGH,
				"GH_ENTERPRISE_TOKEN": BlockedToken,
				"FGJ_TOKEN":           tt.wantFGJ,
				"GIT_AUTHOR_NAME":     tt.wantName,
				"GIT_COMMITTER_NAME":  tt.wantName,
			} {
				if env[k] != want {
					t.Errorf("%s = %q, want %q", k, env[k], want)
				}
			}
			// gh の既定のホストを、トークンの宛先に固定する。親の環境や gh の設定に任せない。
			if tt.wantGH != BlockedToken && env["GH_HOST"] != tt.target.Host {
				t.Errorf("GH_HOST = %q, want %q", env["GH_HOST"], tt.target.Host)
			}
		})
	}
}

// トークンを用意できないフォージでも、手元の操作のために名義は付ける。
// 認証は人間のものに落ちないよう ssh も含めて塞ぎ、足りないものは tokenErr で名指しする。
func TestEnvWithoutTokenKeepsIdentityAndBlocksAuth(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c := newTestCharacter(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		target    remote.Target
		wantEmail string
		wantErr   string
	}{
		{"設定の無いホスト", remote.Target{Host: "gitlab.com", Owner: "owner", Repo: "repo"},
			"42+koto[bot]@users.noreply.github.com", "narikiri setup koto --host gitlab.com"},
		// newTestCharacter の秘密鍵は壊れているので、トークンの発行は通信の前に失敗する。
		{"トークンを発行できない GitHub", remote.Target{Host: "github.com", Owner: "owner", Repo: "repo"},
			"42+koto[bot]@users.noreply.github.com", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, tokenErr := Resolve(c, tt.target).Env(t.Context(), cache)
			if tokenErr == nil || !strings.Contains(tokenErr.Error(), tt.wantErr) {
				t.Errorf("tokenErr = %v, want %q を含むエラー", tokenErr, tt.wantErr)
			}
			for k, want := range map[string]string{
				"GIT_AUTHOR_EMAIL":    tt.wantEmail,
				"GIT_COMMITTER_EMAIL": tt.wantEmail,
				"GH_TOKEN":            BlockedToken,
				"GH_ENTERPRISE_TOKEN": BlockedToken,
				"FGJ_TOKEN":           BlockedToken,
			} {
				if env[k] != want {
					t.Errorf("%s = %q, want %q", k, env[k], want)
				}
			}

			// 人間の ssh（core.sshCommand で代用する）が呼ばれず、塞ぐ側のコマンドで失敗する。
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), "git",
				"-c", "core.sshCommand=echo human-ssh >&2; false #", "ls-remote", "ssh://git@example.invalid:2222/owner/repo.git")
			cmd.Dir = dir
			cmd.Env = os.Environ()
			for k, v := range env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			out, err := cmd.CombinedOutput()
			if err == nil || strings.Contains(string(out), "human-ssh") || !strings.Contains(string(out), "ssh の接続を止めた") {
				t.Errorf("ssh が塞がれていない: err = %v, 出力 = %s", err, out)
			}
		})
	}
}

// トークンのある宛先と、フォージでない宛先（backup:/srv/... など）の ssh には触らない。
func TestEnvLeavesSSHAlone(t *testing.T) {
	c := newTestCharacter(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []remote.Target{
		{Host: "code.ledyba.org", Owner: "owner", Repo: "repo"},
		remote.Parse("backup:/srv/git/outsider-science-lab/narikiri"),
	} {
		env, tokenErr := Resolve(c, target).Env(t.Context(), cache)
		if tokenErr != nil {
			t.Fatalf("%+v: %v", target, tokenErr)
		}
		if v, ok := env["GIT_SSH_COMMAND"]; ok {
			t.Errorf("%+v: GIT_SSH_COMMAND = %q, want 設定しない", target, v)
		}
	}
}

// App が入っていないのか、調べられなかっただけなのかで、利用者のすることが違う。
func TestFindInstallationError(t *testing.T) {
	tests := []struct {
		name            string
		repo, org, user int // それぞれの問い合わせに返すステータス
		want            string
	}{
		{"どれも無い", 404, 404, 404, "https://github.com/apps/koto/installations/new"},
		{"どれも調べられない", 500, 500, 500, "調べられない"},
		{"一部だけ調べられない", 502, 404, 404, "調べられない"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasPrefix(r.URL.Path, "/repos/"):
					w.WriteHeader(tt.repo)
				case strings.HasPrefix(r.URL.Path, "/orgs/"):
					w.WriteHeader(tt.org)
				default:
					w.WriteHeader(tt.user)
				}
			}))
			defer srv.Close()
			base := srv.URL + "/"
			cl, err := github.NewClient(github.WithURLs(&base, nil))
			if err != nil {
				t.Fatal(err)
			}
			_, err = findInstallation(t.Context(), cl, "koto", "owner", "repo")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("findInstallation() error = %v, want %q を含むエラー", err, tt.want)
			}
		})
	}
}

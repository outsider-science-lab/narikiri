package forge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/outsider-science-lab/as-character/internal/character"
	"github.com/outsider-science-lab/as-character/internal/remote"
	"github.com/outsider-science-lab/as-character/internal/tokencache"
)

// newTestCharacter は Forgejo だけ設定済みのキャラクターを一時ディレクトリに作る。
// GitHub 側はトークン発行にネットワークが要るので、ここでは名義の解決だけを見る。
func newTestCharacter(t *testing.T) *character.Character {
	t.Helper()
	dir := t.TempDir()
	charDir := filepath.Join(dir, "koto", "code.ledyba.org")
	if err := os.MkdirAll(charDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(charDir, "token"), []byte("pat-xxxx\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	yaml := `name: koto
fallback_identity:
  name: koto[bot]
  email: 42+koto[bot]@users.noreply.github.com
forges:
  github.com:
    kind: github-app
    app_id: 1
    slug: koto
    bot_user_id: 42
    private_key: github.com/private.pem
  code.ledyba.org:
    kind: forgejo
    login: koto
    user_id: 7
    email: koto@example.com
    token_file: code.ledyba.org/token
`
	if err := os.WriteFile(filepath.Join(dir, "koto", character.ConfigName), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := character.Load(dir, "koto")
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
		wantKind  character.Kind
		wantEmail string
		wantEnv   []string
	}{
		{
			name:      "GitHub App のホストでは bot の noreply 名義になる",
			target:    remote.Target{Host: "github.com", Owner: "outsider-science-lab", Repo: "narikiri"},
			wantKind:  character.KindGitHubApp,
			wantEmail: "42+koto[bot]@users.noreply.github.com",
			wantEnv:   []string{"GH_TOKEN"},
		},
		{
			name:      "Forgejo では bot アカウントに登録したアドレスをそのまま使う",
			target:    remote.Target{Host: "code.ledyba.org", Owner: "outsider-science-lab", Repo: "narikiri"},
			wantKind:  character.KindForgejo,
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
	if env["GIT_AUTHOR_NAME"] != "koto" || env["GIT_COMMITTER_EMAIL"] != "koto@example.com" {
		t.Errorf("名義が Forgejo のものになっていない: %v", env)
	}
	// 人間の資格情報が先に使われないよう、既存のヘルパー一覧を空でリセットしてから登録する。
	if env["GIT_CONFIG_VALUE_0"] != "" || env["GIT_CONFIG_COUNT"] != "2" {
		t.Errorf("credential.helper のリセットが効いていない: %v", env)
	}
	if !strings.Contains(env["GIT_CONFIG_VALUE_1"], "username=koto") {
		t.Errorf("credential helper の username が bot になっていない: %q", env["GIT_CONFIG_VALUE_1"])
	}
}

func TestEnvNoForge(t *testing.T) {
	c := newTestCharacter(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}

	p := Resolve(c, remote.Parse("backup:/srv/git/outsider-science-lab/narikiri"))
	env, err := p.Env(t.Context(), cache)
	if err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"GH_TOKEN", "FGJ_TOKEN", "AS_CHARACTER_TOKEN", "GIT_CONFIG_COUNT"} {
		if _, ok := env[k]; ok {
			t.Errorf("フォージ無しの origin で %s を立ててはいけない", k)
		}
	}
	if env["GIT_AUTHOR_NAME"] != "koto[bot]" {
		t.Errorf("GIT_AUTHOR_NAME = %q, want fallback_identity", env["GIT_AUTHOR_NAME"])
	}
}

// 設定を持たないフォージホストは、黙って通さずエラーにする。
// 通すと gh / fgj が人間のトークンにフォールバックし、名義が静かに混ざる。
func TestTokenUnconfiguredForgeHostFails(t *testing.T) {
	c := newTestCharacter(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}

	p := Resolve(c, remote.Target{Host: "gitlab.com", Owner: "owner", Repo: "repo"})
	if _, err := p.Env(t.Context(), cache); err == nil {
		t.Fatal("設定を持たないフォージホストでエラーにならなかった")
	}

	// フォージでない origin は従来どおり名義だけ付けて通す。
	p = Resolve(c, remote.Parse("backup:/srv/git/outsider-science-lab/narikiri"))
	if _, err := p.Env(t.Context(), cache); err != nil {
		t.Fatalf("フォージ無しの origin は通すべき: %v", err)
	}
}

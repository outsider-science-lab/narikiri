package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-github/v88/github"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

// --host を渡さない setup は fallback_identity だけを直接書く。
// name/email のどちらかが欠けたら、フォージ側の名義を借りず素直にエラーにする。
func TestSetupFallback(t *testing.T) {
	tests := []struct {
		testName string
		name     string
		email    string
		wantErr  bool
	}{
		{"name も email もあれば通す", "koto[bot]", "koto@example.com", false},
		{"name が無ければ止める", "", "koto@example.com", true},
		{"email が無ければ止める", "koto[bot]", "", true},
		{"両方無ければ止める", "", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			c := &config.Character{
				Forges: map[string]*config.Forge{
					"code.ledyba.org": {Kind: config.KindForgejo, Login: "koto"},
				},
			}
			err := setupFallback(c, tt.name, tt.email)
			if (err != nil) != tt.wantErr {
				t.Fatalf("setupFallback() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if c.FallbackIdentity.Name != tt.name || c.FallbackIdentity.Email != tt.email {
				t.Errorf("FallbackIdentity = %+v, want {%s %s}", c.FallbackIdentity, tt.name, tt.email)
			}
			if _, ok := c.Forges["code.ledyba.org"]; !ok {
				t.Error("setupFallback が既存の Forges を消した")
			}
		})
	}
}

// GET /users/{username} は公開エンドポイントで、App の JWT を付けるとむしろ 401 になる（#4）。
// fetchBotUserID が Authorization ヘッダーを付けずに叩くことを固定化する。
func TestFetchBotUserID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		if r.URL.Path != "/users/koto[bot]" {
			t.Errorf("unexpected path = %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":304281404,"login":"koto[bot]","type":"Bot"}`))
	}))
	defer server.Close()

	base := server.URL + "/"
	cl, err := github.NewClient(github.WithURLs(&base, nil))
	if err != nil {
		t.Fatal(err)
	}

	id, err := fetchBotUserID(ctx(), cl, "koto")
	if err != nil {
		t.Fatalf("fetchBotUserID() error = %v", err)
	}
	if id != 304281404 {
		t.Errorf("fetchBotUserID() = %d, want 304281404", id)
	}
}

// writeFgjConfig は $HOME/.config/fgj/config.yaml をテスト用の一時ディレクトリに書き、
// loadFgjHost がそれを読むように HOME を差し替える。
func writeFgjConfig(t *testing.T, content string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "fgj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
}

// loadFgjHost は fgj の設定ファイルから user / token / api_protocol を読む。
// api_protocol が無いホストでは空文字を返す（apiScheme 側で https にフォールバックする）。
func TestLoadFgjHost(t *testing.T) {
	writeFgjConfig(t, `
hosts:
  code.ledyba.org:
    user: koto
    token: tok-koto
    api_protocol: http
  github.com:
    user: nagi
    token: tok-nagi
`)

	user, token, protocol, err := loadFgjHost("code.ledyba.org")
	if err != nil {
		t.Fatalf("loadFgjHost() error = %v", err)
	}
	if user != "koto" || token != "tok-koto" || protocol != "http" {
		t.Errorf("loadFgjHost() = (%q, %q, %q), want (koto, tok-koto, http)", user, token, protocol)
	}

	user, token, protocol, err = loadFgjHost("github.com")
	if err != nil {
		t.Fatalf("loadFgjHost() error = %v", err)
	}
	if user != "nagi" || token != "tok-nagi" || protocol != "" {
		t.Errorf("loadFgjHost() = (%q, %q, %q), want (nagi, tok-nagi, \"\")", user, token, protocol)
	}
}

// apiScheme は api_protocol が設定されたホストではそれを使い、
// 未設定のホストや config が読めないときは forgejo-sdk 従来どおり https にフォールバックする。
func TestAPIScheme(t *testing.T) {
	writeFgjConfig(t, `
hosts:
  code.ledyba.org:
    user: koto
    token: tok-koto
    api_protocol: http
  github.com:
    user: nagi
    token: tok-nagi
`)

	if got := apiScheme("code.ledyba.org"); got != "http" {
		t.Errorf("apiScheme(code.ledyba.org) = %q, want http", got)
	}
	if got := apiScheme("github.com"); got != "https" {
		t.Errorf("apiScheme(github.com) = %q, want https", got)
	}
	if got := apiScheme("no-such-host.example"); got != "https" {
		t.Errorf("apiScheme(no-such-host.example) = %q, want https", got)
	}
}

// config.yaml 自体が無いとき（fgj 未設定）も apiScheme は https にフォールバックする。
func TestAPISchemeWithoutConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	if got := apiScheme("code.ledyba.org"); got != "https" {
		t.Errorf("apiScheme(code.ledyba.org) = %q, want https", got)
	}
}

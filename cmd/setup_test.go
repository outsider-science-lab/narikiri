package cmd

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-github/v88/github"
	"github.com/spf13/cobra"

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

// GET /users/{username} は公開エンドポイントで、App の JWT を付けるとむしろ 401 になる（https://code.ledyba.org/outsider-science-lab/narikiri/issues/4）。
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
// loadFgjHost がそれを読むようにホームディレクトリを差し替える。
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
	setHome(t, home)
}

// setHome は os.UserHomeDir の返す場所を差し替える。Windows では HOME ではなく
// USERPROFILE が使われる。
func setHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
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
	setHome(t, t.TempDir())

	if got := apiScheme("code.ledyba.org"); got != "https" {
		t.Errorf("apiScheme(code.ledyba.org) = %q, want https", got)
	}
}

// setupForgejoTestEnv は setupForgejo を httptest サーバーに対して実行する環境を整える。
// flagHost をサーバーのアドレスに差し替え、fgj config に api_protocol: http を書き、
// 認証情報は環境変数で渡してプロンプトを避ける。
func setupForgejoTestEnv(t *testing.T, handler http.HandlerFunc) *config.Character {
	t.Helper()
	// NewClient はバージョン確認で GET /api/v1/version を叩く（SDK のハンドシェイク）ので、
	// 各テストの handler が /api/v1/version に応答する必要がある。
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	saved := flagHost
	t.Cleanup(func() { flagHost = saved })
	flagHost = strings.TrimPrefix(server.URL, "http://")

	savedEmail := setupEmail
	t.Cleanup(func() { setupEmail = savedEmail })
	setupEmail = "koto@example.com"

	// ホストキーは 127.0.0.1:PORT 形式（コロンを含む）なので %q で引用する。
	writeFgjConfig(t, fmt.Sprintf("hosts:\n  %q:\n    api_protocol: http\n", flagHost))
	t.Setenv("NARIKIRI_ADMIN_TOKEN", "admin-tok")
	t.Setenv("NARIKIRI_ADMIN_LOGIN", "ledyba")
	t.Setenv("NARIKIRI_ADMIN_PASSWORD", "s3cret-pass")

	return &config.Character{Name: "koto"}
}

// CreateAccessToken が 401 を返したとき、Forgejo がエラーメッセージに含めて返す
// パスワードがそのまま出力されないことを固定化する（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）。
func TestSetupForgejoToken401HidesPassword(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":1,"login":"koto"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/users/koto/tokens":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"user's password is invalid [uid: 1, name: ledyba]\naccess token does not exist [sha: s3cret-pass]\ntask with token \"s3cret-pass\": resource does not exist"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"11.0.4"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	err := setupForgejo(noopCmd(t), c)
	if err == nil {
		t.Fatal("setupForgejo() = nil, want 401")
	}
	got := err.Error()
	if strings.Contains(got, "s3cret-pass") {
		t.Errorf("エラーメッセージにパスワードが漏れた: %q", got)
	}
	for _, want := range []string{"token を発行できない", "NARIKIRI_ADMIN_LOGIN", "NARIKIRI_ADMIN_PASSWORD"} {
		if !strings.Contains(got, want) {
			t.Errorf("エラーメッセージ %q に %q が無い", got, want)
		}
	}
}

// AdminCreateUser が 401 を返したとき、エラーメッセージに admin token が漏れないことを
// 固定化する（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）。
func TestSetupForgejoAdminCreate401HidesToken(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"user does not exist"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"access token does not exist [sha: admin-tok]\ntask with token \"admin-tok\": resource does not exist"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"11.0.4"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	err := setupForgejo(noopCmd(t), c)
	if err == nil {
		t.Fatal("setupForgejo() = nil, want 401")
	}
	got := err.Error()
	if strings.Contains(got, "admin-tok") {
		t.Errorf("エラーメッセージに token が漏れた: %q", got)
	}
	for _, want := range []string{"bot アカウントを作れない", "NARIKIRI_ADMIN_TOKEN"} {
		if !strings.Contains(got, want) {
			t.Errorf("エラーメッセージ %q に %q が無い", got, want)
		}
	}
}

// 401 以外の失敗は従来どおり SDK のメッセージを包んで返す。
func TestSetupForgejoNon401KeepsCause(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":1,"login":"koto"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/users/koto/tokens":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"11.0.4"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	err := setupForgejo(noopCmd(t), c)
	if err == nil {
		t.Fatal("setupForgejo() = nil, want error")
	}
	if got := err.Error(); !strings.Contains(got, "boom") {
		t.Errorf("非 401 のエラーが包まれていない: %q", got)
	}
}

// パスワードを間違えると、NewClient のバージョン確認（GET /version）が 401 を返し、
// Forgejo はそのメッセージに入力したパスワードをそのまま含める（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25 の実機再現）。
// setupForgejo のエラーメッセージにパスワードが漏れないことを固定化する。
func TestSetupForgejoNewClientBasicAuth401HidesPassword(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
			if strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"user's password is invalid [uid: 1, name: ledyba]\naccess token does not exist [sha: s3cret-pass]\ntask with token \"s3cret-pass\": resource does not exist"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"11.0.4"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":1,"login":"koto"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	err := setupForgejo(noopCmd(t), c)
	if err == nil {
		t.Fatal("setupForgejo() = nil, want error")
	}
	got := err.Error()
	if strings.Contains(got, "s3cret-pass") {
		t.Errorf("エラーメッセージにパスワードが漏れた: %q", got)
	}
	for _, want := range []string{"token を発行できない", "NARIKIRI_ADMIN_LOGIN", "NARIKIRI_ADMIN_PASSWORD"} {
		if !strings.Contains(got, want) {
			t.Errorf("エラーメッセージ %q に %q が無い", got, want)
		}
	}
}

// admin の token が無効なときも、NewClient のバージョン確認の 401 メッセージに
// token が含まれて漏れる（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）。漏れないことを固定化する。
func TestSetupForgejoAdminNewClient401HidesToken(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"access token does not exist [sha: admin-tok]\ntask with token \"admin-tok\": resource does not exist"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	err := setupForgejo(noopCmd(t), c)
	if err == nil {
		t.Fatal("setupForgejo() = nil, want error")
	}
	got := err.Error()
	if strings.Contains(got, "admin-tok") {
		t.Errorf("エラーメッセージに token が漏れた: %q", got)
	}
	for _, want := range []string{"Forgejo に接続できないか", "NARIKIRI_ADMIN_TOKEN"} {
		if !strings.Contains(got, want) {
			t.Errorf("エラーメッセージ %q に %q が無い", got, want)
		}
	}
}

// noopCmd は出力を捨てる cobra.Command を作る（setupForgejo が進捗を書く先）。
func noopCmd(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	return cmd
}

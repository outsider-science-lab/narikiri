package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// loadFgjHost は fgj の設定ファイルから token / api_protocol を読む。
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

	token, protocol, err := loadFgjHost("code.ledyba.org")
	if err != nil {
		t.Fatalf("loadFgjHost() error = %v", err)
	}
	if token != "tok-koto" || protocol != "http" {
		t.Errorf("loadFgjHost() = (%q, %q), want (tok-koto, http)", token, protocol)
	}

	token, protocol, err = loadFgjHost("github.com")
	if err != nil {
		t.Fatalf("loadFgjHost() error = %v", err)
	}
	if token != "tok-nagi" || protocol != "" {
		t.Errorf("loadFgjHost() = (%q, %q), want (tok-nagi, \"\")", token, protocol)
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

// botPassword は、setupForgejoTestEnv のサーバーが最後に受け取った、bot の新しいパスワード。
var botPassword string

// setupForgejoTestEnv は setupForgejo を httptest サーバーに対して実行する環境を整える。
// flagHost をサーバーのアドレスに差し替え、fgj config に api_protocol: http を書き、
// admin の token は環境変数で渡す。bot のパスワードの変更にはサーバーが応える。
func setupForgejoTestEnv(t *testing.T, handler http.HandlerFunc) *config.Character {
	t.Helper()
	// NewClient はバージョン確認で GET /api/v1/version を叩く（SDK のハンドシェイク）ので、
	// 各テストの handler が /api/v1/version に応答する必要がある。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Path == "/api/v1/admin/users/koto" {
			var req struct{ Password string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			botPassword = req.Password
			_, _ = w.Write([]byte(`{"id":1,"login":"koto","email":"koto@example.com"}`))
			return
		}
		handler(w, r)
	}))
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

	return &config.Character{Name: "koto"}
}

// CreateAccessToken が 401 を返したとき、Forgejo がエラーメッセージに含めて返す
// パスワードがそのまま出力されないことを固定化する（https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）。
func TestSetupForgejoToken401HidesPassword(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":1,"login":"koto","email":"koto@example.com"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/users/koto/tokens":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(strings.ReplaceAll(`{"message":"user's password is invalid [uid: 1, name: ledyba]\naccess token does not exist [sha: s3cret-pass]\ntask with token \"s3cret-pass\": resource does not exist"}`, "s3cret-pass", botPassword)))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"11.0.4"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	password, _, err := setupForgejo(noopCmd(t), c)
	// 変えた後の失敗なので、--show-password で出せるように返す。
	if password == "" || password != botPassword {
		t.Error("変えたパスワードを返していない")
	}
	if err == nil {
		t.Fatal("setupForgejo() = nil, want 401")
	}
	got := err.Error()
	if botPassword == "" || strings.Contains(got, botPassword) {
		t.Errorf("エラーメッセージにパスワードが漏れた: %q", got)
	}
	for _, want := range []string{"token を発行できない", "二要素認証"} {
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

	_, _, err := setupForgejo(noopCmd(t), c)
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
			_, _ = w.Write([]byte(`{"id":1,"login":"koto","email":"koto@example.com"}`))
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

	_, _, err := setupForgejo(noopCmd(t), c)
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
				_, _ = w.Write([]byte(strings.ReplaceAll(`{"message":"user's password is invalid [uid: 1, name: ledyba]\naccess token does not exist [sha: s3cret-pass]\ntask with token \"s3cret-pass\": resource does not exist"}`, "s3cret-pass", botPassword)))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"11.0.4"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":1,"login":"koto","email":"koto@example.com"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
	c := setupForgejoTestEnv(t, handler)

	_, _, err := setupForgejo(noopCmd(t), c)
	if err == nil {
		t.Fatal("setupForgejo() = nil, want error")
	}
	got := err.Error()
	if botPassword == "" || strings.Contains(got, botPassword) {
		t.Errorf("エラーメッセージにパスワードが漏れた: %q", got)
	}
	for _, want := range []string{"token を発行できない", "二要素認証"} {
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

	_, _, err := setupForgejo(noopCmd(t), c)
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

// 発行済みの token があっても、setup をやり直せる。Forgejo は同じ名前の token の発行を 400 で断る。
//
// 新しい token を設定ファイルに書いてから、置き換えた token だけを消す。順が逆だと、途中で失敗したときに
// 使える token が無くなる。ほかの token は、別の PC の設定で使っているかもしれないので残す。
func TestSetupForgejoReissue(t *testing.T) {
	type token struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Sha1      string `json:"sha1,omitempty"`
		LastEight string `json:"token_last_eight"`
	}
	const oldToken, newToken = "0000000000000000000000000000000011111111", "0000000000000000000000000000000033333333"

	tests := []struct {
		testName     string
		configured   string // 設定ファイルにある token
		oldLogin     string // その token のアカウント
		deleteStatus int
		wantDeleted  []string
		wantOutput   string
	}{
		{"設定にある token を消す", oldToken, "koto", http.StatusNoContent, []string{"/api/v1/users/koto/tokens/1"}, "前の token を消した"},
		{"--login を変えたら、残った場所を知らせる", oldToken, "old-koto", http.StatusNoContent, nil, "old-koto のアカウントに残っている"},
		{"設定に無ければ、何も消さない", "", "", http.StatusNoContent, nil, "token を発行した"},
		{"設定の token がフォージに無ければ、何も消さない", "0000000000000000000000000000000099999999", "koto", http.StatusNoContent, nil, "見つからない"},
		{"消せなくても、新しい token は残る", oldToken, "koto", http.StatusInternalServerError, []string{"/api/v1/users/koto/tokens/1"}, "前の token を消せない"},
	}

	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			savedPath := configPath
			t.Cleanup(func() { configPath = savedPath })
			configPath = filepath.Join(t.TempDir(), "narikiri", "config.yaml")
			t.Setenv("XDG_CACHE_HOME", t.TempDir())

			tokens := []token{
				{ID: 1, Name: "narikiri", LastEight: "11111111"},
				{ID: 2, Name: "another-pc", LastEight: "22222222"},
			}
			savedToken := func() string {
				cfg, err := config.Load(configPath)
				if err != nil {
					t.Errorf("設定を読めない: %v", err)
					return ""
				}
				return cfg.Characters["koto"].Forges[flagHost].Token
			}
			var deleted []string
			setupForgejoTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				const tokensPath = "/api/v1/users/koto/tokens"
				if strings.HasPrefix(r.URL.Path, tokensPath) {
					if user, pass, _ := r.BasicAuth(); user != "koto" || pass != botPassword {
						t.Errorf("%s %s: bot 自身のパスワードで認証していない", r.Method, r.URL.Path)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
					_, _ = w.Write([]byte(`{"version":"17.0.4"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
					_, _ = w.Write([]byte(`{"id":1,"login":"koto","email":"koto@example.com"}`))
				case r.Method == http.MethodGet && r.URL.Path == tokensPath:
					_ = json.NewEncoder(w).Encode(tokens)
				case r.Method == http.MethodPost && r.URL.Path == tokensPath:
					var req struct {
						Name string `json:"name"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					for _, tok := range tokens {
						if tok.Name == req.Name {
							w.WriteHeader(http.StatusBadRequest)
							_, _ = w.Write([]byte(`{"message":"access token name has been used already"}`))
							return
						}
					}
					tok := token{ID: 3, Name: req.Name, LastEight: "33333333"}
					tokens = append(tokens, tok)
					tok.Sha1 = newToken
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(tok)
				case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, tokensPath+"/"):
					if got := savedToken(); got != newToken {
						t.Errorf("消す時点で、設定の token = %q, want %q", got, newToken)
					}
					deleted = append(deleted, r.URL.Path)
					w.WriteHeader(tt.deleteStatus)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			if tt.configured != "" {
				cfg := &config.Config{Characters: map[string]*config.Character{"koto": {
					Name:   "koto",
					Forges: map[string]*config.Forge{flagHost: {Kind: config.KindForgejo, Login: tt.oldLogin, UserID: 1, Email: "koto@example.com", Token: tt.configured}},
				}}}
				if err := cfg.Save(configPath); err != nil {
					t.Fatal(err)
				}
			}

			var out bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(&out)
			if err := setupCmd.RunE(cmd, []string{"koto"}); err != nil {
				t.Fatalf("setup = %v", err)
			}
			if got := savedToken(); got != newToken {
				t.Errorf("設定の token = %q, want %q", got, newToken)
			}
			if !slices.Equal(deleted, tt.wantDeleted) {
				t.Errorf("消した token = %v, want %v", deleted, tt.wantDeleted)
			}
			if !strings.Contains(out.String(), tt.wantOutput) {
				t.Errorf("出力 %q に %q が無い", out.String(), tt.wantOutput)
			}
		})
	}
}

// アカウントを使えないときは、パスワードの変更も、アカウントの作成もしない。
func TestSetupForgejoRefusesAccount(t *testing.T) {
	tests := []struct {
		testName string
		status   int
		body     string
		want     string
	}{
		{"管理者のアカウント", http.StatusOK, `{"id":1,"login":"koto","email":"koto@example.com","is_admin":true}`, "管理者のアカウント"},
		{"--email と違うアドレスのアカウント", http.StatusOK, `{"id":1,"login":"koto","email":"human@example.com"}`, "human@example.com"},
		{"有無を調べられない", http.StatusForbidden, `{"message":"token does not have at least one of required scope(s): [read:user]"}`, "read:user"},
	}
	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			botPassword = ""
			c := setupForgejoTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/version":
					_, _ = w.Write([]byte(`{"version":"17.0.4"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/users/koto":
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte(tt.body))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
			})
			_, _, err := setupForgejo(noopCmd(t), c)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("setupForgejo() = %v, want %q を含むエラー", err, tt.want)
			}
			if botPassword != "" {
				t.Error("パスワードを変えた")
			}
		})
	}
}

// パスワードは、代替画面の中だけに出す。
func TestShowPassword(t *testing.T) {
	var out bytes.Buffer
	showPassword(strings.NewReader("\n"), &out, "koto", "s3cret-pass")
	got := out.String()
	enter, pass, leave := strings.Index(got, "\x1b[?1049h"), strings.Index(got, "s3cret-pass"), strings.Index(got, "\x1b[?1049l")
	if enter < 0 || pass < enter || leave < pass {
		t.Errorf("showPassword() の出力 = %q", got)
	}
}

// --show-password は、端末でないと、何もしないうちに止まる。
func TestShowPasswordNeedsTerminal(t *testing.T) {
	c := exec.Command(os.Args[0], "--config", filepath.Join(t.TempDir(), "config.yaml"),
		"setup", "koto", "--host", "forgejo.invalid", "--email", "koto@example.com", "--show-password")
	c.Env = append(os.Environ(), asNarikiri+"=1")
	out, err := c.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "対話的な端末で実行する") {
		t.Errorf("setup --show-password = %v\n%s", err, out)
	}
}

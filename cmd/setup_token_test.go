package cmd

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

func setConfigPath(t *testing.T) {
	t.Helper()
	saved := configPath
	t.Cleanup(func() { configPath = saved })
	configPath = filepath.Join(t.TempDir(), "narikiri", "config.yaml")
}

func adminPath(t *testing.T) string {
	t.Helper()
	path, err := config.AdminPath(configPath)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// 環境変数、保存した token の順に使う。fgj の設定にある token は、どちらも無くても使わない。
func TestHumanToken(t *testing.T) {
	const host = "code.ledyba.org"
	tests := []struct {
		testName, env, saved string
		wantToken            string
		wantSource           string // エラーなら、エラーに載る文
	}{
		{"両方あれば環境変数", "env-tok", "saved-tok", "env-tok", adminTokenEnv},
		{"環境変数だけ", "env-tok", "", "env-tok", adminTokenEnv},
		{"保存した token だけ", "", "saved-tok", "saved-tok", "admin_config.yaml"},
		{"どちらも無い", "", "", "", "narikiri setup token --host code.ledyba.org"},
	}
	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			setConfigPath(t)
			writeFgjConfig(t, "hosts:\n  code.ledyba.org:\n    token: fgj-tok\n")
			t.Setenv(adminTokenEnv, tt.env)
			if tt.saved != "" {
				if err := config.SaveAdminToken(adminPath(t), host, tt.saved); err != nil {
					t.Fatal(err)
				}
			}

			token, source, err := humanToken(host)
			if err != nil {
				source = err.Error()
			}
			if (err != nil) != (tt.wantToken == "") || token != tt.wantToken || !strings.Contains(source, tt.wantSource) {
				t.Errorf("humanToken() = (%q, %q, %v), want (%q, %q)", token, source, err, tt.wantToken, tt.wantSource)
			}
		})
	}
}

// 使えることを確かめた token だけを保存する。使えなければ、エラーに token を漏らさず、何も書かない。
func TestSetupToken(t *testing.T) {
	tests := []struct {
		testName, input         string
		versionStatus           int
		userStatus, adminStatus int
		wantErr                 string
	}{
		{"使える token", "admin-tok\n", 200, 200, 200, ""},
		{"末尾の改行が無い", "admin-tok", 200, 200, 200, ""},
		{"空", "\n", 200, 200, 200, "token が空"},
		{"無効な token", "admin-tok\n", 401, 401, 401, "token が無効"},
		{"read:user が無い", "admin-tok\n", 200, 403, 200, "read:user"},
		{"管理者でないか、admin のスコープが無い", "admin-tok\n", 200, 200, 403, "write:admin"},
		{"サーバーの失敗を、スコープのせいにしない", "admin-tok\n", 200, 500, 200, "応答が 500"},
	}
	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			setConfigPath(t)
			setupForgejoTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				status, body := 0, ""
				switch r.URL.Path {
				case "/api/v1/version":
					status, body = tt.versionStatus, `{"version":"17.0.4"}`
				case "/api/v1/user":
					status, body = tt.userStatus, `{"id":1,"login":"nagi"}`
				case "/api/v1/admin/users":
					status, body = tt.adminStatus, `[]`
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if status != http.StatusOK {
					body = `{"message":"access token does not exist [sha: admin-tok]"}`
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			})

			var out bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetIn(strings.NewReader(tt.input))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			err := setupTokenCmd.RunE(cmd, nil)

			path := adminPath(t)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), "admin-tok") {
					t.Errorf("setup token = %v, want %q を含み token を含まないエラー", err, tt.wantErr)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("使えない token なのに %s を書いた", path)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := config.LoadAdminToken(path, flagHost); err != nil || got != "admin-tok" {
				t.Errorf("保存した token = (%q, %v)", got, err)
			}
			if strings.Contains(out.String(), "admin-tok") {
				t.Errorf("出力に token が漏れた: %q", out.String())
			}
		})
	}
}

// 保存した token が使えなかったときは、環境変数ではなく、保存した場所をエラーに書く。
func TestSetupForgejoNamesSavedToken(t *testing.T) {
	setConfigPath(t)
	c := setupForgejoTestEnv(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	t.Setenv(adminTokenEnv, "")
	if err := config.SaveAdminToken(adminPath(t), flagHost, "admin-tok"); err != nil {
		t.Fatal(err)
	}
	_, _, err := setupForgejo(noopCmd(t), c)
	if err == nil || !strings.Contains(err.Error(), "admin_config.yaml") || strings.Contains(err.Error(), adminTokenEnv) {
		t.Errorf("setupForgejo() = %v, want admin_config.yaml を指すエラー", err)
	}
}

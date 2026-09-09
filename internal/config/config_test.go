package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func newTestConfig() *Config {
	return &Config{Characters: map[string]*Character{
		"koto": {
			FallbackIdentity: Identity{Name: "koto[bot]", Email: "42+koto[bot]@users.noreply.github.com"},
			Forges: map[string]*Forge{
				"code.ledyba.org": {
					Kind:  KindForgejo,
					Login: "koto",
					Email: "koto@example.com",
					Token: "pat-xxxx",
				},
			},
		},
	}}
}

// 設定ファイルにはトークンと秘密鍵が入るので、他のユーザーから読めてはいけない。
func TestSavePermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narikiri", "config.yaml")
	if err := newTestConfig().Save(path); err != nil {
		t.Fatal(err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("config.yaml のパーミッションが %o、want 600", perm)
	}

	// 書き戻しでも緩まない（既に 0644 で置かれていた設定を含む）。
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := newTestConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	fi, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("書き戻した config.yaml のパーミッションが %o、want 600", perm)
	}
}

// 秘密鍵は `|` のリテラルブロックで出す。引用符付きの1行スカラーになると、
// \n が並んだ読めない行になり、手で直せなくなる。
func TestSavePrivateKeyIsLiteralBlock(t *testing.T) {
	pem := "-----BEGIN RSA PRIVATE KEY-----\r\nabcd\r\n-----END RSA PRIVATE KEY-----\r\n\r\n"

	cfg := newTestConfig()
	cfg.Characters["koto"].Forges["github.com"] = &Forge{
		Kind:       KindGitHubApp,
		AppID:      1,
		Slug:       "koto",
		BotUserID:  42,
		PrivateKey: NormalizePEM(pem),
	}

	buf, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(buf), "private_key: |\n") {
		t.Errorf("private_key がリテラルブロックになっていない:\n%s", buf)
	}
}

// 読めなかった設定を空と見なして書き戻すと、このファイルにしか無い秘密が消える。
func TestLoadOrEmptyKeepsBrokenFile(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "missing.yaml")
	cfg, err := LoadOrEmpty(path)
	if err != nil {
		t.Fatalf("設定ファイルがまだ無いときは空の Config を返す: %v", err)
	}
	if len(cfg.Characters) != 0 {
		t.Errorf("空でない Config が返った: %v", cfg.Characters)
	}

	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(broken, []byte("characters: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrEmpty(broken); err == nil {
		t.Error("壊れた設定ファイルをエラーにしなかった")
	}
}

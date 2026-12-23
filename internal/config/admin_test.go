package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/secretfile"
)

func TestAdminTokenRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narikiri", "admin_config.yaml")

	// まだ無いファイルからは空が返る。
	if tok, err := LoadAdminToken(path, "code.ledyba.org"); err != nil || tok != "" {
		t.Fatalf("LoadAdminToken(無いファイル) = (%q, %v), want (\"\", nil)", tok, err)
	}

	if err := SaveAdminToken(path, "code.ledyba.org", "tok-a"); err != nil {
		t.Fatalf("SaveAdminToken() error = %v", err)
	}
	if err := SaveAdminToken(path, "code.rinn.ledyba.org", "tok-b"); err != nil {
		t.Fatalf("SaveAdminToken(2 つ目) error = %v", err)
	}

	if err := secretfile.Check(path); err != nil {
		t.Errorf("SaveAdminToken が書いたファイルの Check が失敗した: %v", err)
	}

	for host, want := range map[string]string{"code.ledyba.org": "tok-a", "code.rinn.ledyba.org": "tok-b", "codeberg.org": ""} {
		got, err := LoadAdminToken(path, host)
		if err != nil || got != want {
			t.Errorf("LoadAdminToken(%s) = (%q, %v), want (%q, nil)", host, got, err, want)
		}
	}
}

func TestAdminPathIsNextToConfig(t *testing.T) {
	got, err := AdminPath(filepath.Join("some", "dir", "config.yaml"))
	want := filepath.Join("some", "dir", "admin_config.yaml")
	if err != nil || got != want {
		t.Errorf("AdminPath() = (%q, %v), want %q", got, err, want)
	}

	if got, err := AdminPath(""); err == nil {
		t.Errorf("AdminPath(\"\") = %q, want エラー", got)
	}
}

// 読めないファイルを空と見なして書き戻すと、そこにしか無い token を消してしまう。
func TestSaveAdminTokenKeepsUnreadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin_config.yaml")
	if err := secretfile.Write(path, []byte("admin_tokens: [\n")); err != nil {
		t.Fatal(err)
	}
	if err := SaveAdminToken(path, "code.ledyba.org", "tok"); err == nil {
		t.Fatal("壊れた admin_config.yaml に保存できてしまった")
	}
	buf, err := os.ReadFile(path)
	if err != nil || string(buf) != "admin_tokens: [\n" {
		t.Errorf("壊れたファイルが書き換わった: %q, %v", buf, err)
	}
}

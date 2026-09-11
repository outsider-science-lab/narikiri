package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/outsider-science-lab/narikiri/internal/secretfile"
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

// 設定ファイルにはトークンと秘密鍵が入るので、緩いディレクトリに置かれても
// 他のユーザーから読めてはいけない。テスト自身が緩めを効かせられているかを、
// 素の os.WriteFile で置いた対照ファイルで担保してから見る。
func TestSaveInLooseDirectory(t *testing.T) {
	dir := looseDir(t)

	control := filepath.Join(dir, "control.yaml")
	writeLoose(t, control)
	if err := secretfile.Check(control); err == nil {
		t.Fatal("対照ファイルの Check が通ってしまった（緩めが効いていない）")
	}

	path := filepath.Join(dir, "config.yaml")
	if err := newTestConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := secretfile.Check(path); err != nil {
		t.Errorf("Save した config.yaml の Check が失敗した: %v", err)
	}

	// 書き戻しでも緩まない（既に緩い状態で置かれていた設定を含む。git pull が
	// 継承 ACL で作り直した config.yaml を setup が上書きする状況に相当）。
	// os.Rename が明示 DACL を保ったまま上書きすることの確認でもある。
	writeLoose(t, path)
	if err := newTestConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := secretfile.Check(path); err != nil {
		t.Errorf("書き戻した config.yaml の Check が失敗した: %v", err)
	}

	// 書いた直後に同じプロセスから読める（保護が自分自身を締め出していない）。
	if _, err := Load(path); err != nil {
		t.Errorf("Save した直後に Load できない: %v", err)
	}
}

// 検査に落ちても setup（LoadOrEmpty）は止まらず、警告して読み進む。
// ここで止めると、緩い設定を setup で直すことすらできなくなる。
func TestLoadOrEmptyWarnsOnInsecureAndContinues(t *testing.T) {
	dir := looseDir(t)
	path := filepath.Join(dir, "config.yaml")

	buf, err := yaml.Marshal(newTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	loosenPerm(t, path)

	if err := secretfile.Check(path); err == nil {
		t.Fatal("前提が崩れている: 緩い config.yaml の Check が通ってしまった")
	}

	cfg, err := LoadOrEmpty(path)
	if err != nil {
		t.Fatalf("検査エラーで止まった（警告して読み進むはず）: %v", err)
	}
	if len(cfg.Characters) == 0 {
		t.Error("空の Config が返った（検査エラーで中身を捨てている）")
	}
}

// looseDir は t.TempDir() の下に、所有者以外からもアクセスできるディレクトリを作る。
func looseDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// S-1-1-0 は Everyone の well-known SID。/grant（/grant:r ではない）で
		// 既存の ACL に足す。/grant:r だと SetNamedSecurityInfo 相当の置き換えになり、
		// テスト自身を締め出しかねない。
		out, err := exec.Command("icacls", dir, "/grant", "*S-1-1-0:(OI)(CI)(R)").CombinedOutput()
		if err != nil {
			t.Fatalf("icacls: %v\n%s", err, out)
		}
	}
	return dir
}

// writeLoose は path に、所有者以外からも読めるファイルを素の os.WriteFile で置く。
func writeLoose(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	loosenPerm(t, path)
}

// loosenPerm は path のパーミッションを緩める。looseDir の継承 ACL だけに頼ると
// Windows 側は常に「継承された ACE」しか持たない対照ファイルになり、
// icacls /grant で明示的に足された ACE を Save の書き戻しが締め直せるかを
// 確かめられない。S-1-1-0 は Everyone の well-known SID。
func loosenPerm(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("icacls", path, "/grant", "*S-1-1-0:(R)").CombinedOutput()
		if err != nil {
			t.Fatalf("icacls: %v\n%s", err, out)
		}
		return
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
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

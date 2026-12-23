package cmd

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

// narikiri は、テストのバイナリを narikiri として dir で起動し、終了コードと標準エラー出力を返す。
func narikiri(t *testing.T, dir string, env []string, args ...string) (int, string) {
	t.Helper()
	c := exec.Command(os.Args[0], append([]string{"--config", configPath}, args...)...)
	c.Dir = dir
	c.Env = append(append(os.Environ(), asNarikiri+"=1"), env...)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), stderr.String()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, stderr.String()
}

// writeExecutable は、実行できる形式ではない中身のファイルを、実行権を付けて dir に作る。
func writeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("not a program\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// run の終了コードは、コマンドのもの、narikiri 自身の失敗、起動できない、見つからないを区別する。
func TestRunExitCode(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	ambiguous := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	gitIn(t, ambiguous, "remote", "rename", "origin", "other")
	files := t.TempDir()
	bad := writeExecutable(t, files, "bad.exe")
	fgj := writeExecutable(t, files, "fgj.exe") // 起動する前に止まるので、本物でなくてよい

	exit := func(code string) []string {
		return []string{"run", "koto", "--", "git", "-c", "alias.x=!exit " + code, "x"}
	}
	tests := []struct {
		name string
		dir  string
		args []string
		want int
	}{
		{"コマンドの 0", repo, exit("0"), 0},
		{"コマンドの 1", repo, exit("1"), 1},
		{"コマンドの 3", repo, exit("3"), 3},
		{"コマンドの 128", repo, exit("128"), 128},

		{"未設定のキャラクター", repo, []string{"run", "nobody", "--", "git", "--version"}, 125},
		{"引数不足", repo, []string{"run", "koto"}, 125},
		{"知らないフラグ", repo, []string{"run", "--bogus", "koto", "--", "git", "--version"}, 125},
		{"設定が読めない", repo, []string{"--config", filepath.Join(files, "no-such.yaml"), "run", "koto", "--", "git", "--version"}, 125},
		{"--repo の形が違う", repo, []string{"run", "--repo", "owner", "koto", "--", "git", "--version"}, 125},
		{"--repo だけでホストを決められない", ambiguous, []string{"run", "--repo", "owner/repo", "koto", "--", "git", "--version"}, 125},
		{"ホストのずれ", repo, []string{"run", "--host", "code.ledyba.org", "--repo", "owner/repo", "koto", "--", fgj, "--hostname", "example.invalid"}, 125},

		{"origin が無く、ほかの remote だけがある", ambiguous, []string{"run", "koto", "--", "git", "--version"}, 0},

		{"名前のコマンドが無い", repo, []string{"run", "koto", "--", "narikiri-no-such-command"}, 127},
		{"パスのコマンドが無い", repo, []string{"run", "koto", "--", filepath.Join(files, "no-such")}, 127},
		{"パスの拡張子のあるコマンドが無い", repo, []string{"run", "koto", "--", filepath.Join(files, "no-such.exe")}, 127},

		{"実行できる形式でない", repo, []string{"run", "koto", "--", bad}, 126},

		{"ほかのサブコマンドの失敗", repo, []string{"resolve", "nobody"}, 1},
		{"ほかのサブコマンドの引数不足", repo, []string{"resolve"}, 1},
		{"知らないサブコマンド", repo, []string{"no-such-subcommand"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, stderr := narikiri(t, tt.dir, nil, tt.args...)
			if got != tt.want {
				t.Errorf("終了コード = %d, want %d\n%s", got, tt.want, stderr)
			}
		})
	}
}

func init() {
	testPrograms["test-exec"] = func(args []string) {
		os.Exit(exitCode(runCmd, execCommand(args[0], args, os.Environ())))
	}
}

// 126 は、起動の失敗だけに付く。付けるのは execCommand で、呼ぶ側は、起動した後の失敗と見分けられない。
func TestExecCommandCannotRun(t *testing.T) {
	bad := writeExecutable(t, t.TempDir(), "bad.exe")
	c := exec.CommandContext(t.Context(), os.Args[0], "test-exec", bad)
	out, err := c.CombinedOutput()
	if got := c.ProcessState.ExitCode(); got != exitCannotRun {
		t.Errorf("終了コード = %d, want %d（%v）\n%s", got, exitCannotRun, err, out)
	}
}

// カレントディレクトリの実行ファイル（exec.ErrDot）は、見つかったが起動しないので 126。
func TestRunExitCodeCurrentDirectory(t *testing.T) {
	writeRunConfig(t)
	dir := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	writeExecutable(t, dir, "narikiri-dot.exe")
	path := "PATH=." + string(os.PathListSeparator) + os.Getenv("PATH")

	got, stderr := narikiri(t, dir, []string{path}, "run", "koto", "--", "narikiri-dot.exe")
	if got != 126 || !strings.Contains(stderr, exec.ErrDot.Error()) {
		t.Errorf("終了コード = %d, want 126\n%s", got, stderr)
	}
}

// コマンドが見つからなければ、トークンを取りに行かずに終わる。
func TestRunNotFoundSkipsToken(t *testing.T) {
	writeRunConfig(t)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	// 秘密鍵が壊れているので、トークンを取りに行くと、通信する前に失敗して警告が出る。
	cfg.Characters["koto"].Forges["github.com"] = &config.Forge{
		Kind: config.KindGitHubApp, AppID: 1, Slug: "koto", BotUserID: 42, PrivateKey: "broken",
	}
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	repo := initRepo(t, "https://github.com/owner/repo.git")

	code, stderr := narikiri(t, repo, nil, "run", "koto", "--", "git", "--version")
	if code != 0 || !strings.Contains(stderr, "警告") {
		t.Fatalf("前提: トークンを取りに行くと警告が出る。終了コード = %d\n%s", code, stderr)
	}
	code, stderr = narikiri(t, repo, nil, "run", "koto", "--", "narikiri-no-such-command")
	if code != 127 || strings.Contains(stderr, "警告") {
		t.Errorf("終了コード = %d, want 127（警告なし）\n%s", code, stderr)
	}
}

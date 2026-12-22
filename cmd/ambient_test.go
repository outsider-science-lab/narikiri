package cmd

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/forge"
)

// readmeBlockEnv は、README の「付け忘れを止める」に載せた環境変数を読む。
// 載せた値がそのまま効くことを確かめるため、テストにも同じものを使う。
func readmeBlockEnv(t *testing.T) map[string]string {
	t.Helper()
	buf, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(strings.ReplaceAll(string(buf), "\r\n", "\n"), "```json\n")
	src, _, closed := strings.Cut(rest, "```")
	if !ok || !closed {
		t.Fatal("README に json の設定例が無い")
	}
	env := map[string]string{}
	if err := json.Unmarshal([]byte(src), &env); err != nil {
		t.Fatal(err)
	}
	return env
}

// Codex 用の設定例は、Claude Code 用と同じ値にする。
func TestReadmeCodexEnvMatches(t *testing.T) {
	buf, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(strings.ReplaceAll(string(buf), "\r\n", "\n"), "```toml\n[shell_environment_policy.set]\n")
	src, _, closed := strings.Cut(rest, "```")
	if !ok || !closed {
		t.Fatal("README に toml の設定例が無い")
	}
	got := map[string]string{}
	for line := range strings.Lines(src) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " = ")
		// ここで使う範囲では、TOML の基本文字列と JSON の文字列は同じ書き方になる。
		var s string
		if err := json.Unmarshal([]byte(value), &s); err != nil {
			t.Fatalf("%q を読めない: %v", line, err)
		}
		got[name] = s
	}
	if want := readmeBlockEnv(t); !maps.Equal(got, want) {
		t.Errorf("Codex 用の値 = %q, want %q", got, want)
	}
}

// 塞いだ環境では、人間の名義と認証が手元に揃っていても、付け忘れた操作はそれを使わずに止まる。
// narikiri run を付ければ、キャラクターのものに置き換わる。
func TestAmbientBlock(t *testing.T) {
	blockEnv := readmeBlockEnv(t) // カレントディレクトリを移す前に読む
	for _, name := range []string{"GH_TOKEN", "GH_ENTERPRISE_TOKEN", "FGJ_TOKEN"} {
		if blockEnv[name] != forge.BlockedToken {
			t.Errorf("README の %s = %q, want %q", name, blockEnv[name], forge.BlockedToken)
		}
	}
	writeRunConfig(t)
	t.Chdir(initRepo(t, "https://code.ledyba.org/owner/repo.git"))

	srv := newAuthServer(t)
	setHumanCredentials(t, srv.URL)
	gitconfig := os.Getenv("GIT_CONFIG_GLOBAL")
	f, err := os.OpenFile(gitconfig, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("[user]\n\tname = human\n\temail = human@example.com\n" +
		"[core]\n\tsshCommand = echo human-ssh >&2; false #\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	git := func(environ []string, args ...string) (string, error) {
		t.Helper()
		c := exec.CommandContext(t.Context(), "git", args...)
		c.Env = environ
		out, err := c.CombinedOutput()
		return string(out), err
	}
	commit := []string{"commit", "-q", "--allow-empty", "-m", "test"}
	ssh := []string{"ls-remote", "ssh://git@example.invalid/owner/repo.git"}
	https := []string{"ls-remote", srv.URL + "/owner/repo.git"}
	const guide = "narikiri run キャラクター -- git"

	// 前提: 塞がなければ、人間の名義と認証が使われる。
	if out, err := git(os.Environ(), commit...); err != nil {
		t.Fatalf("前提が崩れている。コミットできない: %v: %s", err, out)
	}
	if out, _ := git(os.Environ(), ssh...); !strings.Contains(out, "human-ssh") {
		t.Fatalf("前提が崩れている。人間の ssh が呼ばれない: %s", out)
	}

	blocked := mergeEnv(os.Environ(), blockEnv)
	srv.take()
	for _, args := range [][]string{
		commit,
		append([]string{"-c", "user.name=x"}, commit...),
		append(slices.Clone(commit), "--author=A <a@example.com>"), // committer だけでも止まる
		ssh,
		https,
	} {
		out, err := git(blocked, args...)
		if err == nil || !strings.Contains(out, guide) || strings.Contains(out, "human") {
			t.Errorf("git %v が、案内を出して止まっていない: err = %v, 出力 = %s", args, err, out)
		}
	}
	if got := srv.take(); len(got) != 0 {
		t.Errorf("塞いだのに資格情報が送られた: %v", got)
	}
	if out, err := git(blocked, "status", "--porcelain"); err != nil {
		t.Errorf("名義も認証も使わない操作が止まった: %v: %s", err, out)
	}

	// ここからは narikiri run を付けたとき。本体を起動して、親の環境の扱いまで含めて見る。
	run := func(args ...string) (string, error) {
		t.Helper()
		c := exec.CommandContext(t.Context(), os.Args[0],
			append([]string{"--config", configPath, "run", "koto", "--", "git"}, args...)...)
		c.Env = blocked
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := run(commit...); err != nil {
		t.Errorf("narikiri run を付けてもコミットできない: %v: %s", err, out)
	}
	if out, _ := git(blocked, "log", "-1", "--format=%an <%ae> %cn <%ce>"); strings.TrimSpace(out) != "koto <koto@example.com> koto <koto@example.com>" {
		t.Errorf("名義 = %q, want koto", out)
	}
	if out, _ := run(ssh...); strings.Contains(out, guide) || !strings.Contains(out, "human-ssh") {
		t.Errorf("narikiri run を付けても ssh が塞がれたまま: %s", out)
	}

	// 宛先のトークンが無い narikiri run は ssh を塞ぐ。その中から使える宛先を指せば、塞ぎは外れる。
	narikiri := []string{os.Args[0], "--config", configPath, "run", "koto"}
	outer := append(slices.Clone(narikiri), "--host", "unknown.example", "--repo", "owner/repo", "--")
	for _, tt := range []struct {
		name  string
		args  []string
		human bool
	}{
		{"外側だけ", append(slices.Clone(outer), append([]string{"git"}, ssh...)...), false},
		{"入れ子", append(slices.Clone(outer), append(append(slices.Clone(narikiri), "--", "git"), ssh...)...), true},
	} {
		c := exec.CommandContext(t.Context(), tt.args[0], tt.args[1:]...)
		out, _ := c.CombinedOutput()
		if strings.Contains(string(out), "human-ssh") != tt.human {
			t.Errorf("%s: 手元の ssh が使われたか = %v, want %v: %s", tt.name, !tt.human, tt.human, out)
		}
	}
}

// 取り除くのは narikiri が入れた塞ぎだけで、利用者が自分で設定した値には触らない。
func TestDropBlockedSSH(t *testing.T) {
	blocked := "GIT_SSH_COMMAND=" + readmeBlockEnv(t)["GIT_SSH_COMMAND"]
	tests := []struct {
		name     string
		in, want []string
	}{
		{"narikiri の塞ぎは取り除く", []string{"A=1", blocked, "GIT_SSH_VARIANT=ssh", "B=2"}, []string{"A=1", "B=2"}},
		{"利用者の設定は残す", []string{"GIT_SSH_COMMAND=ssh -i key", "GIT_SSH_VARIANT=ssh"}, []string{"GIT_SSH_COMMAND=ssh -i key", "GIT_SSH_VARIANT=ssh"}},
		{"設定が無ければ何もしない", []string{"GIT_SSH_VARIANT=plink"}, []string{"GIT_SSH_VARIANT=plink"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dropBlockedSSH(tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("dropBlockedSSH() = %q, want %q", got, tt.want)
			}
		})
	}
}

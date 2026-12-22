//go:build windows

package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func init() {
	testPrograms["test-args"] = func(args []string) {
		for _, a := range args {
			os.Stdout.WriteString(a + "\x00")
		}
	}
}

// gitBashes は、Git Bash の bash の本体と、それを呼び直すだけの入口のパスを返す。無ければテストを飛ばす。
// PATH の bash は、WSL のものかもしれない。
func gitBashes(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(strings.TrimSpace(string(out)), "..", "..", "..")
	var found []string
	for _, dir := range []string{`usr\bin`, "bin"} {
		path := filepath.Join(root, dir, "bash.exe")
		if _, err := os.Stat(path); err == nil {
			found = append(found, path)
		}
	}
	if len(found) == 0 {
		t.Skipf("Git Bash が %s に無い", root)
	}
	return found
}

// runOutput は、テストのバイナリを narikiri として dir で起動し、koto で argv を実行した標準出力を返す。
func runOutput(t *testing.T, dir string, argv ...string) string {
	t.Helper()
	c := exec.CommandContext(t.Context(), os.Args[0], append([]string{"--config", configPath, "run", "koto", "--"}, argv...)...)
	c.Dir = dir
	c.Env = append(os.Environ(), asNarikiri+"=1")
	c.Stderr = os.Stderr
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%q: %v", argv, err)
	}
	return string(out)
}

// 引数は、コマンドラインの読み方が違う Git Bash のプログラムにも、git や Go のプログラムにも、そのまま届く。
func TestRunPassesArguments(t *testing.T) {
	t.Setenv("MSYS", "")
	writeRunConfig(t)
	dir := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	for _, name := range []string{"a.md", "b.md"} { // * と @ は、ファイルとその中身が無いと展開されない
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x y\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{
		"*.md", "?.md", "[ab].md", `a"b`, `a\"b`, "it's", "{a,b}", "~", `a\`, "", "a b",
		"件名\n\n本文", "a\r\nb", "@a.md", `\(a\)`, `*\`, `a b\`, `\\"*`, `C:\a\*.md`, "a\tb", "$HOME", "%PATH%", "^&|<>()",
		// MSYS のプログラムは、囲んだ中の \\ を 1 つに縮める。C: や \\ホスト\ で始まるものは、読み方が違う。
		`\\[0-9]`, `a\\b@`, `a\\b c`, `a\\\b c`, `a\\\\b*`, `\\\\\ x`, `a b\\`, `a\\\\"b`, `\\'`, `s/\\ /\\\\/`,
		`\\localhost\nosuch\*.md`, `\\localhost\nosuch\x(1)`, `\\localhost\\nosuch\\a b\\`,
		`C:\\a b`, `c:\\\a\\*.md`, `C:\a\\`, `C: \\`, `C:\\"x y"\\z`, `"C:\\a"`,
	}

	check := func(name string, got []string) {
		t.Helper()
		if !slices.Equal(got, args) {
			t.Errorf("%s に届いた引数が違う\n got: %q\nwant: %q", name, got, args)
		}
	}
	fields := func(out string) []string { return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") }

	check("Go", fields(runOutput(t, dir, append([]string{os.Args[0], "test-args"}, args...)...)))

	quoted := ""
	for _, a := range args {
		quoted += " '" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	if got := runOutput(t, dir, append([]string{"git", "rev-parse", "--sq-quote"}, args...)...); got != quoted+"\n" {
		t.Errorf("git に届いた引数が違う\n got: %q\nwant: %q", got, quoted+"\n")
	}

	for _, bash := range gitBashes(t) {
		check(bash, fields(runOutput(t, dir, append([]string{bash, "-c", `printf '%s\0' "$@"`, "_"}, args...)...)))
	}
}

// bash のほかの MSYS のプログラムにも、正規表現の \\ が縮まずに届く。
func TestRunPassesBackslashesToGrep(t *testing.T) {
	t.Setenv("MSYS", "")
	writeRunConfig(t)
	dir := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	grep := filepath.Join(filepath.Dir(gitBashes(t)[0]), "grep.exe")
	if _, err := os.Stat(grep); err != nil {
		t.Skip(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lines"), []byte("[0-9]\n\\5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runOutput(t, dir, grep, `\\[0-9]`, "lines"); got != "\\5\n" {
		t.Errorf("grep の出力 = %q, want %q", got, "\\5\n")
	}
}

// コマンドラインを自分の規則で読む相手には、Go の既定の形のまま渡す。囲むと、引用符が出力に出る。
func TestRunKeepsCommandLineForCmd(t *testing.T) {
	writeRunConfig(t)
	dir := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	args := []string{"*.md", "{x}", "a@b", "it's", "~", `a"b`, "a b", ""}

	for _, name := range []string{"echo.cmd", "echo.bat"} {
		script := filepath.Join(dir, name)
		if err := os.WriteFile(script, []byte("@echo %*\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		want, err := exec.Command(script, args...).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := runOutput(t, dir, append([]string{script}, args...)...); got != string(want) {
			t.Errorf("%s の出力 = %q, want %q", name, got, want)
		}
	}
	if got := runOutput(t, dir, "cmd", "/c", "echo", "a@b", "{x}"); got != "a@b {x}\r\n" {
		t.Errorf("cmd /c echo の出力 = %q", got)
	}
}

// MSYS=noglob では、MSYS のプログラムが " を取り除くだけになり、\\ の読み方も変わる。Go の既定の形なら、\\ はそのまま届く。
func TestCommandLineNoglob(t *testing.T) {
	args := []string{"x", `a\\b c`}
	for msys, want := range map[string]string{
		"":                          `x "a\\"\\"b c"`,
		"winsymlinks:native":        `x "a\\"\\"b c"`,
		"noglob":                    "",
		"winsymlinks:native noglob": "",
	} {
		t.Setenv("MSYS", msys)
		if got := commandLine(`C:\Git\usr\bin\bash.exe`, args); got != want {
			t.Errorf("MSYS=%q: commandLine() = %q, want %q", msys, got, want)
		}
	}
}

func TestCommandLine(t *testing.T) {
	t.Setenv("MSYS", "")
	tests := []struct{ path, want string }{
		{`C:\Git\usr\bin\bash.exe`, `x "*" a "a b" "a\"b\\"`},
		{`C:\bin\wslview.exe`, `x "*" a "a b" "a\"b\\"`},
		{`C:\Windows\System32\cmd.exe`, ""},
		{`C:\Windows\system32\CMD.EXE`, ""},
		{`C:\Windows\System32\wsl.exe`, ""},
		{`C:\Windows\System32\bash.exe`, ""},
		{`c:\windows\sysnative\BASH.EXE`, ""},
		{`C:/Users/x/AppData/Local/Microsoft/WindowsApps/bash.exe`, ""},
		{`C:\Windows\System32\OpenSSH\bash.exe`, `x "*" a "a b" "a\"b\\"`},
		{`C:\Windows\System32\find.exe`, `x "*" a "a b" "a\"b\\"`},
		{`C:\npm\npm.cmd`, ""},
		{`C:\npm\NPM.CMD`, ""},
		{`C:\bin\x.bat`, ""},
	}
	for _, tt := range tests {
		if got := commandLine(tt.path, []string{"x", "*", "a", "a b", `a"b\`}); got != tt.want {
			t.Errorf("commandLine(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

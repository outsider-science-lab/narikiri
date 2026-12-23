//go:build windows

package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func init() {
	testPrograms["test-args"] = func(args []string) {
		for _, a := range args {
			os.Stdout.WriteString(a + "\x00")
		}
	}

	// 残っても、いつかは終わるようにしておく。
	const life = time.Minute

	// 子を起動し、自分と子の PID を書き出す。標準入力から 1 行届くか、閉じたら、渡された終了コードで終わる。
	testPrograms["test-parent"] = func(args []string) {
		time.AfterFunc(life, func() { os.Exit(1) })
		c := exec.Command(os.Args[0], "test-sleep")
		if err := c.Start(); err != nil {
			panic(err)
		}
		fmt.Println(os.Getpid(), c.Process.Pid)
		bufio.NewReader(os.Stdin).ReadString('\n')
		code, _ := strconv.Atoi(args[0])
		os.Exit(code)
	}
	testPrograms["test-sleep"] = func([]string) { time.Sleep(life) }

	// test-parent を起動し、動き始めたら、そのハンドルを閉じる。終了コードを読めなくなる。
	testPrograms["test-exec-lost"] = func([]string) {
		time.AfterFunc(life, func() { os.Exit(1) })
		stdin, hold, err := os.Pipe()
		if err != nil {
			panic(err)
		}
		lines, stdout, err := os.Pipe()
		if err != nil {
			panic(err)
		}
		out := os.Stdout
		os.Stdin, os.Stdout = stdin, stdout
		go func() {
			line, _ := bufio.NewReader(lines).ReadString('\n')
			var pid uint32
			fmt.Sscan(line, &pid)
			fmt.Fprint(out, line)
			for h := windows.Handle(4); h < 0x10000; h += 4 {
				if got, err := windows.GetProcessId(h); err == nil && got == pid {
					windows.CloseHandle(h)
				}
			}
			hold.Close() // test-parent を終わらせる
		}()
		err = execCommand(os.Args[0], []string{os.Args[0], "test-parent", "0"}, os.Environ())
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitCode(runCmd, err))
	}

	// 割り込みを受けても、標準入力から 1 行届くまで終わらない。
	testPrograms["test-interrupt"] = func([]string) {
		time.AfterFunc(life, func() { os.Exit(1) })
		interrupted := make(chan os.Signal, 1)
		signal.Notify(interrupted, os.Interrupt)
		fmt.Println("ready")
		<-interrupted
		fmt.Println("interrupted")
		bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(42)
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
		`\(a`, `\)a`, `\{a`, `\}a`, "a\rb", "a\nb", // どの文字も、1 つだけで囲む理由になる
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

	for _, name := range []string{"echo.cmd", "echo.bat", "echo.bat "} {
		script := filepath.Join(dir, name)
		if err := os.WriteFile(strings.TrimSpace(script), []byte("@echo %*\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		want, err := exec.Command(script, args...).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := runOutput(t, dir, append([]string{script}, args...)...); got != string(want) {
			t.Errorf("%q の出力 = %q, want %q", name, got, want)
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

// MSYS のプログラムは、argv[0] の ' も引用符と読む。囲まないと、後ろの引数をすべて飲み込む。
func TestRunFromDirectoryWithApostrophe(t *testing.T) {
	t.Setenv("MSYS", "")
	writeRunConfig(t)
	dir := filepath.Join(t.TempDir(), "it's")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Dir(gitBashes(t)[0])
	for _, name := range []string{"printf.exe", "msys-2.0.dll", "msys-intl-8.dll", "msys-iconv-2.dll"} {
		buf, err := os.ReadFile(filepath.Join(bin, name))
		if err != nil {
			t.Skip(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), buf, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	if got := runOutput(t, repo, filepath.Join(dir, "printf.exe"), "[%s]", "a b", "it's"); got != "[a b][it's]" {
		t.Errorf("printf の出力 = %q, want %q", got, "[a b][it's]")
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
		{`C:\bin\x.bat `, ""},
		{`C:\bin\x.bat.`, ""},
	}
	for _, tt := range tests {
		if got := commandLine(tt.path, []string{"x", "*", "a", "a b", `a"b\`}); got != tt.want {
			t.Errorf("commandLine(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

// running は、起動したままの narikiri。
type running struct {
	*exec.Cmd
	stdin io.WriteCloser
	lines chan string
}

// startRun は、テストのバイナリを narikiri として dir で起動し、koto で argv を実行する。テストの終わりに止める。
func startRun(t *testing.T, dir string, flags uint32, argv ...string) *running {
	t.Helper()
	c := exec.Command(os.Args[0], append([]string{"--config", configPath, "run", "koto", "--"}, argv...)...)
	c.Dir = dir
	c.Env = append(os.Environ(), asNarikiri+"=1")
	c.Stderr = os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	stdin, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		c.Process.Kill()
		c.Wait()
	})

	lines := make(chan string, 10)
	go func() {
		defer close(lines)
		for s := bufio.NewScanner(stdout); s.Scan(); {
			lines <- s.Text()
		}
	}()
	return &running{c, stdin, lines}
}

// line は、コマンドが標準出力に書いた次の行を返す。
func (r *running) line(t *testing.T) string {
	t.Helper()
	select {
	case s, ok := <-r.lines:
		if !ok {
			t.Fatal("コマンドの標準出力が、途中で閉じた")
		}
		return s
	case <-time.After(30 * time.Second):
		t.Fatal("コマンドの出力が、30 秒待っても来ない")
	}
	return ""
}

// finish は、コマンドに 1 行送って終わらせ、narikiri の終了コードを返す。
func (r *running) finish(t *testing.T) uint32 {
	t.Helper()
	if _, err := io.WriteString(r.stdin, "\n"); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	return r.ProcessState.Sys().(syscall.WaitStatus).ExitCode
}

// openProcesses は、test-parent が書き出した PID のプロセスを、その順に開く。テストの終わりに、残っていれば止める。
func openProcesses(t *testing.T, pids string) []windows.Handle {
	t.Helper()
	var handles []windows.Handle
	for _, field := range strings.Fields(pids) {
		pid, err := strconv.ParseUint(field, 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
		if err != nil {
			t.Fatalf("PID %d を開けない: %v", pid, err)
		}
		t.Cleanup(func() {
			windows.TerminateProcess(h, 1)
			exits(h, 10*time.Second)
			windows.CloseHandle(h)
		})
		handles = append(handles, h)
	}
	return handles
}

// exits は、プロセス h が timeout までに終わるかを返す。
func exits(h windows.Handle, timeout time.Duration) bool {
	event, err := windows.WaitForSingleObject(h, uint32(timeout.Milliseconds()))
	return err == nil && event == windows.WAIT_OBJECT_0
}

// nestedRun は、argv を narikiri run の中の narikiri run で実行する形にする。
func nestedRun(argv ...string) []string {
	return append([]string{os.Args[0], "--config", configPath, "run", "koto", "--"}, argv...)
}

// narikiri だけを強制終了しても、中のコマンドとその子が残らない。
func TestRunKillEndsCommand(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	parent := []string{os.Args[0], "test-parent", "0"}
	tests := map[string][]string{
		"コマンドを直接": parent,
		"入れ子":     nestedRun(parent...),
	}
	for i, bash := range gitBashes(t) {
		// MSYS のプロセスは、許されていれば、起動するものを自分からジョブの外に出す。
		tests[fmt.Sprintf("Git Bash から %d", i)] = []string{bash, "-c", `"$@"; exit`, "_", filepath.ToSlash(os.Args[0]), "test-parent", "0"}
	}
	for name, argv := range tests {
		t.Run(name, func(t *testing.T) {
			r := startRun(t, repo, 0, argv...)
			processes := openProcesses(t, r.line(t))
			if err := r.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			for i, h := range processes {
				if !exits(h, 10*time.Second) {
					t.Errorf("narikiri を強制終了しても、%sが残っている", []string{"コマンド", "コマンドの子"}[i])
				}
			}
		})
	}
}

// コマンドが自分で終わったときは、git の fsmonitor のように、コマンドが残したプロセスを止めない。
func TestRunLeavesDaemon(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	for _, tt := range []struct {
		name string
		argv []string
		want uint32
	}{
		{"終了コード 0", []string{os.Args[0], "test-parent", "0"}, 0},
		{"終了コード 3", []string{os.Args[0], "test-parent", "3"}, 3},
		{"入れ子", nestedRun(os.Args[0], "test-parent", "3"), 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := startRun(t, repo, 0, tt.argv...)
			daemon := openProcesses(t, r.line(t))[1]
			if got := r.finish(t); got != tt.want {
				t.Errorf("終了コード = %d, want %d", got, tt.want)
			}
			if exits(daemon, time.Second) {
				t.Error("コマンドが残したプロセスが、narikiri と一緒に終わった")
			}
		})
	}
}

// needConsole は、割り込みを送れるコンソールが無ければ、テストを飛ばす。
func needConsole(t *testing.T) {
	t.Helper()
	console, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("コンソールが無いので、割り込みを送れない: %v", err)
	}
	console.Close()
}

// interrupt は、CREATE_NEW_PROCESS_GROUP で起動した r のグループにだけ、割り込みを送る。r が生きているうちに呼ぶ。
// 新しいグループには Ctrl+C を送れないので、Ctrl+Break にする。Go は、どちらも os.Interrupt にする。
func (r *running) interrupt(t *testing.T) {
	t.Helper()
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(r.Process.Pid)); err != nil {
		t.Fatal(err)
	}
}

// 起動した後の失敗は 125 にする。126 だと、使う側は「コマンドは実行されていない」と読む。
func TestExecCommandLosesProcess(t *testing.T) {
	c := exec.CommandContext(t.Context(), os.Args[0], "test-exec-lost")
	c.Stderr = os.Stderr
	pids, err := c.Output()
	if len(strings.Fields(string(pids))) != 2 {
		t.Fatalf("前提: コマンドが動き始めてから、ハンドルを失う。出力 = %q（%v）", pids, err)
	}
	openProcesses(t, strings.Fields(string(pids))[1]) // 残った子を、テストの終わりに止める
	if got := c.ProcessState.ExitCode(); got != exitNarikiri {
		t.Errorf("終了コード = %d, want %d", got, exitNarikiri)
	}
}

// シグナルで終わった Git Bash のコマンドの終了コードは、Git Bash から直接呼んだときと同じになる。
func TestRunSignaledExitCode(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	bash := gitBashes(t)[0]
	for script, want := range map[string]int{"kill -INT $$; sleep 1": 130, "kill -TERM $$; sleep 1": 143, "exit 42": 42} {
		if got, stderr := narikiri(t, repo, nil, "run", "koto", "--", bash, "-c", script); got != want {
			t.Errorf("%s: 終了コード = %#x, want %d\n%s", script, got, want, stderr)
		}
	}
}

func TestShellExitCode(t *testing.T) {
	for code, want := range map[int]int{
		0x100: 129, 0x200: 130, 0xf00: 143, 0x7f00: 255, 0x8b00: 139,
		0: 0, 1: 1, 42: 42, 255: 255, 0x201: 0x201, 0x8000: 0x8000, 0x10200: 0x10200, 0xC000013A: 0xC000013A,
	} {
		if got := shellExitCode(code); got != want {
			t.Errorf("shellExitCode(%#x) = %#x, want %#x", code, got, want)
		}
	}
}

// 割り込みでは、narikiri は先に終わらず、コマンドの終了を待って、その終了コードを返す。
func TestRunWaitsForInterruptedCommand(t *testing.T) {
	needConsole(t)
	writeRunConfig(t)
	r := startRun(t, initRepo(t, "https://code.ledyba.org/owner/repo.git"), windows.CREATE_NEW_PROCESS_GROUP, os.Args[0], "test-interrupt")
	if got := r.line(t); got != "ready" {
		t.Fatalf("コマンドの出力 = %q, want ready", got)
	}
	r.interrupt(t)
	if got := r.line(t); got != "interrupted" {
		t.Fatalf("コマンドの出力 = %q, want interrupted", got)
	}
	if got := r.finish(t); got != 42 {
		t.Errorf("終了コード = %#x, want 42", got)
	}
}

// コマンドを起動する前の、トークンの取得を待つ間は、割り込みで narikiri がふつうに終わる。
func TestRunInterruptWhileWaitingForToken(t *testing.T) {
	needConsole(t)
	writeRunConfig(t)
	addGitHubApp(t)
	proxy, conns := newSilentProxy(t) // 接続を 10 秒で切る。それより先に終わることを見る
	for name, value := range map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": ""} {
		t.Setenv(name, value)
	}
	gh := writeExecutable(t, t.TempDir(), "gh.exe") // 起動する前に終わるので、本物でなくてよい

	r := startRun(t, initRepo(t, "https://github.com/owner/repo.git"), windows.CREATE_NEW_PROCESS_GROUP, gh, "pr", "list")
	for deadline := time.Now().Add(9 * time.Second); conns.Load() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("トークンを取りに行かない")
		}
	}
	r.interrupt(t)
	done := make(chan struct{})
	go func() { r.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("割り込みを受けても、トークンの取得を待ち続けている")
	}
	if got := uint32(r.ProcessState.ExitCode()); got != uint32(windows.STATUS_CONTROL_C_EXIT) {
		t.Errorf("終了コード = %#x, want %#x", got, uint32(windows.STATUS_CONTROL_C_EXIT))
	}
}

//go:build windows

package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows の syscall.Exec はスタブで EWINDOWS を返すだけなので、プロセス置換ができない。
// 子プロセスとして起動して終了を待ち、Unix 版のように置き換わったのと同じに見えるようにする。
// 引数はそのまま届け、narikiri が終わればコマンドも終わらせ、終了コードはコマンドのものを返す。
func execCommand(path string, args []string, environ []string) error {
	err := runCommand(path, args, environ)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		os.Exit(shellExitCode(ee.ExitCode()))
	}
	return err
}

// shellExitCode は、シグナルで終わった MSYS のプログラムの終了コードを、シェルの $? と同じ 128 + 番号にする。
// ほかの終了コードは変えない。
//
// MSYS のプログラムは、Windows の親には、シグナルの番号を 256 倍して返す（SIGINT なら 0x200）。
// コアダンプを書いたときは、さらに 0x8000 が付く。
// Git Bash は下の 8 ビットしか見ないので、そのまま返すと成功に見え、&& の後ろへ進む。
func shellExitCode(code int) int {
	if signal := code >> 8 & 0x7F; signal != 0 && 0 < code && code <= 0xFF00 && code&0xFF == 0 {
		return 128 + signal
	}
	return code
}

// runCommand は、コマンドを起動して終了を待つ。defer を飛ばさないよう、この中では os.Exit を呼ばない。
func runCommand(path string, args []string, environ []string) error {
	c := exec.Command(path, args[1:]...)
	c.Args = args // argv[0] を保つ
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: commandLine(path, args)}
	c.Env = environ
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr

	release, err := killTogether()
	if err != nil {
		fmt.Fprintf(os.Stderr, "narikiri: 警告: %v。narikiri だけを強制終了すると、コマンドが残る\n", err)
	} else {
		defer release()
	}

	// Ctrl+C などは、同じコンソールのコマンドにも直接届く。narikiri は受け取るだけにして、コマンドの終了を待つ。
	// 登録は、起動の直前にする。早いと、トークンの取得を待つ間に Ctrl+C で止められなくなる。
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)

	// 126 は「コマンドは実行されていない」と読むので、起動した後の失敗には付けない。
	if err := c.Start(); err != nil {
		return &codedError{exitCannotRun, err}
	}
	return c.Wait()
}

// killTogether は、narikiri 自身をジョブオブジェクトに入れ、narikiri がどう終わっても、
// この後に起動したプロセスが、孫も含めてすべて終わるようにする。
//
// コマンドが自分で終わったら、release で外す。外さないと、git の fsmonitor のような、コマンドが残した常駐プロセスまで止まる。
//
// ジョブから抜けることは許さない（JOB_OBJECT_LIMIT_BREAKAWAY_OK を付けない）。
// 許すと、MSYS のプロセスが起動するものは自分から抜け、強制終了で残る。
func killTogether() (release func(), err error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("ジョブオブジェクトを作れない: %w", err)
	}
	if err := setJobLimits(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("ジョブオブジェクトを設定できない: %w", err)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("ジョブオブジェクトに入れない: %w", err)
	}
	// ハンドルは閉じない。制限を外す前に閉じると、narikiri 自身も終わる。
	return func() { setJobLimits(job, 0) }, nil
}

func setJobLimits(job windows.Handle, flags uint32) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = flags
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

// commandLine は、args を 1 本のコマンドラインにする。Go の既定の形でよければ、空を返す。
//
// Windows では、コマンドラインを引数に分けるのは受け取る側で、Git Bash などの MSYS のプログラムは、
// 囲まれていない * や ~ を展開し、' を引用符と読み、\( の \ を落とす。Go の既定の形が囲むのは、空白とタブを含む引数だけなので、
// そういう文字を含む引数も囲む。C の実行時ライブラリの規則で読む相手（git、Go、Python など）には、同じものが届く。
//
// 引数の分け方が独自の相手は、囲むと引用符まで受け取るので、既定の形のままにする。
func commandLine(path string, args []string) string {
	path = strings.TrimRight(path, ". ") // Windows は、名前の末尾の . と空白を無いものとして扱う
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		return ""
	}
	switch commandName([]string{path}) {
	case "cmd", "wsl":
		return ""
	case "bash":
		// WSL の入口の bash.exe。引数を Linux のシェルにもう一度読ませる。Git Bash の bash.exe とは、置き場で見分ける。
		switch strings.ToLower(filepath.Base(filepath.Dir(path))) {
		case "system32", "sysnative", "windowsapps":
			return ""
		}
	}
	// MSYS のプログラムが " を取り除くだけになり、quoteArg の書き方では \ が増える。
	if slices.Contains(strings.Fields(os.Getenv("MSYS")), "noglob") {
		return ""
	}

	argv0 := syscall.EscapeArg(args[0])
	if strings.Contains(args[0], "'") {
		// MSYS のプログラムは、argv[0] の ' も引用符と読む。argv[0] の " は、どの相手も取り除くだけで、
		// ファイルの名前には入らないので、\ を書き換えずに囲む。
		argv0 = `"` + args[0] + `"`
	}
	line := []string{argv0}
	for _, a := range args[1:] {
		line = append(line, quoteArg(a))
	}
	return strings.Join(line, " ")
}

// quoteArg は、空白、改行、MSYS のプログラムが特別に読む文字のどれかを含む引数を " で囲む。
// ~ と @ は先頭にあるときだけで、@ で始まるとファイルの中身に置き換わる。改行は引数の区切りになる。
//
// \ の書き方は、C の実行時ライブラリの規則に、次の 2 つを足す。
//   - MSYS のプログラムは、囲んだ中の \\ を 1 つに縮める。" の前の \\ は、どちらの読み方でも 1 つなので、
//     並んだ \ は、1 つごとに " で囲みを閉じるか開き直して書く（a\\b c は "a\\"\\"b c"）。
//   - C: で始まる引数だけは、閉じている間の \\ が 2 つと読まれる。最初の 1 文字を囲みの外に出して、
//     C: で始まると見えないようにする（C:\\a b は C":\\"\\"a b"）。
func quoteArg(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\r\n*?[{}()'\"") && a[0] != '~' && a[0] != '@' {
		return a
	}
	var b strings.Builder
	if strings.Contains(a, `\\`) && hasDrive(a) {
		b.WriteByte(a[0])
		a = a[1:]
	}
	b.WriteByte('"')
	for a != "" {
		rest := strings.TrimLeft(a, `\`)
		n := len(a) - len(rest)
		switch {
		case rest == "": // すぐ後に、閉じる " が来る
			b.WriteString(strings.Repeat(`\\`, n))
		case rest[0] == '"':
			b.WriteString(strings.Repeat(`\\`, n) + `\"`)
			rest = rest[1:]
		default:
			// 偶数回なので、終わると囲みの中に戻っている。
			b.WriteString(strings.Repeat(`\\"`, n/2*2) + strings.Repeat(`\`, n%2) + rest[:1])
			rest = rest[1:]
		}
		a = rest
	}
	b.WriteByte('"')
	return b.String()
}

// hasDrive は、a が C: のようなドライブ文字で始まるかを返す。
func hasDrive(a string) bool {
	return len(a) > 1 && a[1] == ':' && ('a' <= a[0]|0x20 && a[0]|0x20 <= 'z')
}

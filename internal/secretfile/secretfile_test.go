package secretfile

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// Write が作ったファイルは、所有者以外から触れない。
func TestCheckOK(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.txt")
	if err := Write(path, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := Check(path); err != nil {
		t.Errorf("Write で作ったファイルの Check が失敗した: %v", err)
	}
}

// 所有者以外から読める（Windows では Everyone に許可 ACE がある）ファイルは
// Check が拾う。テスト自身が緩めを効かせられているかを、素の os.WriteFile で
// 確認してから見る。
func TestCheckDetectsLoosePermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	loosen(t, path)

	if err := Check(path); err == nil {
		t.Error("緩いファイルの Check が通ってしまった")
	}
}

// Check が案内する icacls コマンドをそのまま実行すると、実際に直る（Windows 専用）。
// loosen が付ける明示的な ACE は /inheritance:r や /grant:r では消えないので、
// それも含めて外れることを見る。
func TestCheckFixCommandActuallyFixes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("icacls コマンドの検証は Windows 専用")
	}
	path := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	loosen(t, path)

	err := Check(path)
	if err == nil {
		t.Fatal("緩いファイルの Check が通ってしまった")
	}
	runFixCommands(t, err, path)
	if err := Check(path); err != nil {
		t.Errorf("案内どおり直したはずなのに Check がまだ失敗する: %v", err)
	}
}

// MkdirAll が作ったディレクトリの中に置いたファイルも、継承 ACL で保護される。
func TestMkdirAllThenWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "secret.txt")
	if err := Write(path, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := Check(path); err != nil {
		t.Errorf("MkdirAll の下に Write したファイルの Check が失敗した: %v", err)
	}
}

// MkdirAll は同じパスに対する並行呼び出しに耐える（os.MkdirAll と同じ冪等性）。
// tokencache.Put が narikiri run の並行実行から同じキャッシュディレクトリへ
// 到達しうるので、初回作成のタイミングが重なる。Windows では os.Stat と
// windows.CreateDirectory の間にレースがあり、これを塞がずに退行させたことが
// あった（8並行で7本が ERROR_ALREADY_EXISTS で失敗した）。
func TestMkdirAllConcurrent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = MkdirAll(dir)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent MkdirAll[%d] => %v", i, err)
		}
	}
	if err := Check(dir); err != nil {
		t.Errorf("並行に作られたディレクトリの Check が失敗した: %v", err)
	}
}

// 緩さが親ディレクトリからの継承 ACE によるものなら、案内にディレクトリ側も
// 締める必要がある旨が乗る（ファイルだけ直しても次の同期で戻るため）。
func TestCheckMentionsDirectoryWhenInherited(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("継承 ACE の検証は Windows 専用")
	}
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	// S-1-1-0 は Everyone の well-known SID。(OI)(CI) で中のファイルにも継承させる。
	out, err := exec.Command("icacls", dir, "/grant", "*S-1-1-0:(OI)(CI)(R)").CombinedOutput()
	if err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}

	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}

	err = Check(path)
	if err == nil {
		t.Fatal("継承で緩いファイルの Check が通ってしまった")
	}
	if !strings.Contains(err.Error(), "親ディレクトリから継承") {
		t.Errorf("継承 ACE なのにディレクトリ側を締める案内が乗っていない: %v", err)
	}
	if !strings.Contains(err.Error(), `icacls "`+dir+`"`) {
		t.Errorf("ディレクトリを直す icacls コマンドが見当たらない: %v", err)
	}
}

// runFixCommands は、Check のエラーが案内する icacls のうち path を直すものを、
// 上から順に 1 行ずつそのまま実行する（Windows 専用）。親ディレクトリを直すものは、
// path にそのディレクトリを渡したときだけ実行する。
func runFixCommands(t *testing.T, checkErr error, path string) {
	t.Helper()
	ran := false
	for _, cmd := range strings.Split(checkErr.Error(), "\n") {
		if !strings.HasPrefix(cmd, `icacls "`+path+`"`) {
			continue
		}
		ran = true
		// cmd.exe /C に渡すと、Go の exec が引数中の `"` をリテラルとしてエスケープして
		// しまい、icacls 側の引用符が壊れる。PowerShell の -Command はスクリプト文字列を
		// そのまま渡せるので、案内文をそのまま実行できる。
		if out, err := exec.Command("powershell", "-NoProfile", "-Command", cmd).CombinedOutput(); err != nil {
			t.Fatalf("案内された icacls コマンドが失敗した: %v\ncmd: %s\n%s", err, cmd, out)
		}
	}
	if !ran {
		t.Fatalf("%s を直す icacls コマンドが見当たらない: %v", path, checkErr)
	}
}

// loosen は path を、所有者以外からも読める状態にする（テスト専用）。
func loosen(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		// S-1-1-0 は Everyone の well-known SID。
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

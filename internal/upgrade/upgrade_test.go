package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeBin は TestMain でビルドしたダミーバイナリ。-v 付きで実行すると
// "narikiri version v9.9.9-test" を出力する（内部実装は testdata/fakebin）。
// noFlagBin は -v を持たないリリースの代わり（testdata/fakebin-noflag）。
var fakeBin, noFlagBin []byte

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "narikiri-upgrade-test-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	build := func(pkg, name string) ([]byte, error) {
		bin := filepath.Join(dir, name+exeExt())
		out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("%s のビルドに失敗: %v\n%s", name, err, out)
		}
		return os.ReadFile(bin)
	}
	if fakeBin, err = build("./testdata/fakebin", "fakebin"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if noFlagBin, err = build("./testdata/fakebin-noflag", "fakebin-noflag"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func exeExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// newReleaseServer は、GitHub と同じく releases/latest を最新リリースのページへ
// 転送し、assets の各資産を配る
// httptest サーバーを立てる。hit が非 nil なら資産リクエストの回数を数える。
func newReleaseServer(t *testing.T, tag string, assets map[string][]byte, hit *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	page := "/" + ownerRepo + "/releases/tag/" + tag
	mux.Handle("/"+ownerRepo+"/releases/latest", http.RedirectHandler(page, http.StatusFound))
	mux.HandleFunc(page, func(w http.ResponseWriter, r *http.Request) {})
	for name, data := range assets {
		name, data := name, data
		path := "/" + ownerRepo + "/releases/download/" + tag + "/" + name
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if hit != nil {
				hit.Add(1)
			}
			w.Write(data)
		})
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestFetchLatest(t *testing.T) {
	const tag = "v1.2.3"
	ts := newReleaseServer(t, tag, nil, nil)

	got, err := FetchLatest(context.Background(), ts.Client(), ts.URL)
	if err != nil {
		t.Fatalf("FetchLatest() error = %v", err)
	}
	if got != tag {
		t.Errorf("FetchLatest() = %q, want %q", got, tag)
	}
}

// 失敗時のエラーには HTTP ステータスが入る。
func TestFetchLatestHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)

	_, err := FetchLatest(context.Background(), ts.Client(), ts.URL)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("FetchLatest() error = %v, HTTP ステータス入りのエラーがほしい", err)
	}
}

// リリースが1つも無いと、GitHub はリリース一覧へ転送する。
func TestFetchLatestNoRelease(t *testing.T) {
	list := "/" + ownerRepo + "/releases"
	mux := http.NewServeMux()
	mux.Handle(list+"/latest", http.RedirectHandler(list, http.StatusFound))
	mux.HandleFunc(list, func(w http.ResponseWriter, r *http.Request) {})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	_, err := FetchLatest(context.Background(), ts.Client(), ts.URL)
	if err == nil || !strings.Contains(err.Error(), "見つかりません") {
		t.Errorf("FetchLatest() error = %v, リリースが無い旨のエラーがほしい", err)
	}
}

func TestDownloadAndVerifySHA256(t *testing.T) {
	const tag = "v1.2.3"
	asset := assetName(tag)
	bin := []byte("fake binary content")
	sum := sha256.Sum256(bin)
	assets := map[string][]byte{
		asset:        bin,
		"SHA256SUMS": []byte(fmt.Sprintf("%x  %s\n", sum, asset)),
	}
	ts := newReleaseServer(t, tag, assets, nil)

	client := ts.Client()
	got, err := Download(context.Background(), client, ts.URL, tag, asset)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if !bytes.Equal(got, bin) {
		t.Errorf("Download() = %q, want %q", got, bin)
	}

	sums, err := Download(context.Background(), client, ts.URL, tag, "SHA256SUMS")
	if err != nil {
		t.Fatalf("SHA256SUMS の Download() error = %v", err)
	}
	if err := VerifySHA256(asset, got, sums); err != nil {
		t.Errorf("VerifySHA256() error = %v", err)
	}

	// 1 バイト改ざんすると検出される。
	tampered := append([]byte(nil), bin...)
	tampered[0] ^= 0xff
	if err := VerifySHA256(asset, tampered, sums); err == nil {
		t.Error("改ざんしたバイナリが VerifySHA256 を通った")
	}
}

// 資産が無い（404）ときは「配布されていません」のエラーになる。
func TestDownloadNotFound(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(ts.Close)

	_, err := Download(context.Background(), ts.Client(), ts.URL, "v1.2.3", "narikiri-v1.2.3-linux-amd64")
	if err == nil || !strings.Contains(err.Error(), "配布されていません") {
		t.Errorf("Download() error = %v, 配布されていない旨のエラーがほしい", err)
	}
}

func TestVerifySHA256MissingLine(t *testing.T) {
	sums := []byte(fmt.Sprintf("%x  narikiri-v1.2.3-darwin-arm64\n", sha256.Sum256([]byte("x"))))
	if err := VerifySHA256("narikiri-v1.2.3-linux-amd64", []byte("x"), sums); err == nil {
		t.Error("行が無い SHA256SUMS でエラーになるはず")
	}
}

func TestPreVerify(t *testing.T) {
	write := func(t *testing.T, data []byte) string {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "bin-*"+exeExt())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := f.Chmod(0o755); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return f.Name()
	}

	t.Run("出力にタグが含まれていれば通す", func(t *testing.T) {
		verified, err := PreVerify(write(t, fakeBin), "v9.9.9-test")
		if err != nil || !verified {
			t.Errorf("PreVerify() = (%v, %v), want (true, nil)", verified, err)
		}
	})
	t.Run("出力にタグが無ければエラー", func(t *testing.T) {
		if _, err := PreVerify(write(t, fakeBin), "v1.0.0"); err == nil {
			t.Error("タグが出力に無いのに PreVerify が通った")
		}
	})
	t.Run("-v を持たないバイナリは未検証としてスキップ", func(t *testing.T) {
		verified, err := PreVerify(write(t, noFlagBin), "v9.9.9-test")
		if err != nil || verified {
			t.Errorf("PreVerify() = (%v, %v), want (false, nil)", verified, err)
		}
	})
}

// 実行中バイナリがすでに最新なら、資産のダウンロードをせずスキップする。
func TestRunSkipsWhenLatest(t *testing.T) {
	const tag = "v1.2.3"
	var hit atomic.Int32
	ts := newReleaseServer(t, tag, nil, &hit)

	result, err := Run(Options{CurrentVersion: tag, BaseURL: ts.URL})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.Skipped || result.Version != tag {
		t.Errorf("result = %+v, Skipped = true / Version = %q がほしい", result, tag)
	}
	if hit.Load() != 0 {
		t.Errorf("資産へのリクエストが %d 回あった。スキップ時はダウンロードしないはず", hit.Load())
	}
}

// swap は target を newBinary の中身で置き換える。ソースは動かさない。
// Windows では「実行中でない exe」に対する置き換えとして、.new / .old の
// rename パターンがそのまま通ることも確認できる。
func TestSwap(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "narikiri")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	newBin := filepath.Join(dir, "new")
	if err := os.WriteFile(newBin, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := swap(target, newBin); err != nil {
		t.Fatalf("swap() error = %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("target の中身 = %q, want %q", got, "new")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("target のモード = %v, want 0755", info.Mode().Perm())
		}
	}
	if _, err := os.Stat(newBin); err != nil {
		t.Errorf("newBinary が消えている: %v", err)
	}
}

// dev ビルドは --force なしではネットワークに触れず止まり、force ありなら
// 最後まで進む。
func TestRunDevBuild(t *testing.T) {
	if _, err := Run(Options{CurrentVersion: "dev"}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("dev を force なしで Run() = %v, --force を促すエラーがほしい", err)
	}

	const tag = "v9.9.9-test"
	sum := sha256.Sum256(fakeBin)
	assets := map[string][]byte{
		assetName(tag): fakeBin,
		"SHA256SUMS":   []byte(fmt.Sprintf("%x  %s\n", sum, assetName(tag))),
	}
	ts := newReleaseServer(t, tag, assets, nil)

	dir := t.TempDir()
	target := filepath.Join(dir, "narikiri")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Run(Options{Target: target, CurrentVersion: "dev", Force: true, BaseURL: ts.URL})
	if err != nil {
		t.Fatalf("dev + force の Run() error = %v", err)
	}
	if result.Version != tag || result.Skipped {
		t.Errorf("result = %+v, Version = %q / Skipped = false がほしい", result, tag)
	}
}

// 最新取得 → ダウンロード → SHA256 照合 → -v 事前検証 → swap まで、
// 実バイナリ（testdata/fakebin）を実行して一通り通す。
func TestRunEndToEnd(t *testing.T) {
	const tag = "v9.9.9-test"
	sum := sha256.Sum256(fakeBin)
	assets := map[string][]byte{
		assetName(tag): fakeBin,
		"SHA256SUMS":   []byte(fmt.Sprintf("%x  %s\n", sum, assetName(tag))),
	}
	var hit atomic.Int32
	ts := newReleaseServer(t, tag, assets, &hit)

	dir := t.TempDir()
	target := filepath.Join(dir, "narikiri")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Run(Options{
		Target:         target,
		CurrentVersion: "v0.0.0-selftest",
		BaseURL:        ts.URL,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Skipped {
		t.Error("Skipped = true, want false")
	}
	if result.Version != tag {
		t.Errorf("Version = %q, want %q", result.Version, tag)
	}
	if hit.Load() != 2 {
		t.Errorf("資産へのリクエスト数 = %d, want 2（バイナリ + SHA256SUMS）", hit.Load())
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, fakeBin) {
		t.Error("置き換え後の target がダウンロードしたバイナリと一致しない")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("target のモード = %v, want 0755", info.Mode().Perm())
		}
	}
}

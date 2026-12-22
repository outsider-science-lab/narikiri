// Package upgrade は narikiri selfupgrade（自分自身を最新リリースへ更新する）
// の本体を実装する。
package upgrade

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/version"
)

const (
	// defaultBaseURL はリリースの配布ホスト。リリース配布は無認証で取得できる。
	defaultBaseURL = "https://github.com"
	ownerRepo      = "outsider-science-lab/narikiri"
)

// Result は Run の結果。
type Result struct {
	Version string // 最新リリースのタグ名
	Skipped bool   // すでに最新のため何も置き換えていない
}

// Options は Run の引数。
type Options struct {
	// Target は置き換え対象の実行ファイルのパス（os.Executable() の結果）。
	Target string
	// Force は開発ビルド（dev）でもリリース版で上書きしてよいか。
	Force bool

	// 以下はテストから注入するためのもの。ゼロ値なら既定値が使われる。
	BaseURL        string // リリースの配布ホストの URL
	CurrentVersion string // 実行中バイナリのバージョン
}

// Run は最新リリースをダウンロード・検証し、実行中のバイナリを置き換える。
func Run(opts Options) (*Result, error) {
	current := opts.CurrentVersion
	if current == "" {
		current = version.Version
	}
	base := opts.BaseURL
	if base == "" {
		base = defaultBaseURL
	}

	// 開発ビルド（go run / ソースからの go install）をリリース版で
	// 黙って上書きしない。明示的な --force だけが上書きを許す。
	if current == "dev" && !opts.Force {
		return nil, fmt.Errorf("このバイナリは開発ビルド（dev）です。リリース版で上書きするには --force を付けてください")
	}

	client := &http.Client{Timeout: 30 * time.Second}
	ctx := context.Background()

	tag, err := FetchLatest(ctx, client, base)
	if err != nil {
		return nil, err
	}
	if current != "dev" && current == tag {
		return &Result{Version: tag, Skipped: true}, nil
	}

	asset := assetName(tag)
	bin, err := Download(ctx, client, base, tag, asset)
	if err != nil {
		return nil, err
	}
	sums, err := Download(ctx, client, base, tag, "SHA256SUMS")
	if err != nil {
		return nil, err
	}
	if err := VerifySHA256(asset, bin, sums); err != nil {
		return nil, err
	}

	// 一時ファイルは target と同じディレクトリに置く。noexec マウントの
	// /tmp で -v 事前検証が動かないのを避けるためと、swap が同一ファイル
	// システム内の操作だけで済むようにするため。
	tmp, err := writeTempBinary(bin, filepath.Dir(opts.Target))
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)

	if _, err := PreVerify(tmp, tag); err != nil {
		return nil, err
	}
	if err := swap(opts.Target, tmp); err != nil {
		return nil, err
	}
	return &Result{Version: tag}, nil
}

// FetchLatest は最新リリースのタグ名を返す。
//
// GitHub の /releases/latest は /releases/tag/<tag> へ転送されるので、転送先の
// URL からタグ名を読む。API（api.github.com）を使わないのは、無認証だと IP ごとに
// 1時間60回までで、共有の回線や CI では他の利用者の分だけで使い切られうるため。
func FetchLatest(ctx context.Context, client *http.Client, baseURL string) (string, error) {
	resp, err := get(ctx, client, baseURL+"/"+ownerRepo+"/releases/latest")
	if err != nil {
		return "", fmt.Errorf("最新リリースの確認に失敗: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("最新リリースの確認に失敗（HTTP %d）", resp.StatusCode)
	}
	// resp.Request は転送をたどった最後のリクエスト。リリースが1つも無いときは
	// /releases へ転送される。
	path := resp.Request.URL.Path
	_, tag, ok := strings.Cut(path, "/releases/tag/")
	if !ok || tag == "" {
		return "", fmt.Errorf("最新リリースが見つかりません（転送先 %s）", path)
	}
	return tag, nil
}

// Download はリリース資産を取得する。資産が無い（404）ときはこの
// プラットフォーム向けに配布されていない旨のエラーを返す。
func Download(ctx context.Context, client *http.Client, baseURL, tag, asset string) ([]byte, error) {
	url := baseURL + "/" + ownerRepo + "/releases/download/" + tag + "/" + asset
	resp, err := get(ctx, client, url)
	if err != nil {
		return nil, fmt.Errorf("%s のダウンロードに失敗: %w", asset, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("このプラットフォーム向けのバイナリは配布されていません: %s", asset)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s のダウンロードに失敗（HTTP %d）", asset, resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%s のダウンロードに失敗: %w", asset, err)
	}
	return data, nil
}

// VerifySHA256 は SHA256SUMS の内容から asset の行を探し、data の sha256 と
// 照合する。行が無い・一致しないときはエラー。
func VerifySHA256(asset string, data, sums []byte) error {
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[1] == asset {
			want = f[0]
			break
		}
	}
	if want == "" {
		return fmt.Errorf("SHA256SUMS に %s の行がありません", asset)
	}
	got := fmt.Sprintf("%x", sha256.Sum256(data))
	if got != want {
		return fmt.Errorf("%s の SHA256 が一致しません（期待 %s、実際 %s）", asset, want, got)
	}
	return nil
}

// PreVerify はダウンロードしたバイナリを -v 付きで実行し、出力に tag が
// 含まれることを確認する。リリースビルドでは Version が -X で埋め込まれて
// いるので、-v の出力にタグ名が現れる（scripts/release.sh がネイティブ
// バイナリに対して行う確認と同じ）。
//
// -v を持たないリリースバイナリは実行では確認できないので、verified=false
// でエラーなしに返す。その場合の整合性は SHA256 照合が保証する。
func PreVerify(binPath, tag string) (verified bool, err error) {
	out, err := exec.Command(binPath, "-v").CombinedOutput()
	if err != nil {
		s := string(out)
		// cobra の未知フラグのエラーは、-v 自体が無い（バージョン表示の
		// 入っていないリリース）ことを意味する。それ以外の実行失敗は
		// エラーとして扱う。
		if strings.Contains(s, "unknown shorthand flag") || strings.Contains(s, "unknown flag") {
			return false, nil
		}
		return false, fmt.Errorf("ダウンロードしたバイナリの実行に失敗（-v）: %w: %s", err, strings.TrimSpace(s))
	}
	if !strings.Contains(string(out), tag) {
		return false, fmt.Errorf("ダウンロードしたバイナリの -v 出力にバージョン %s が含まれていません: %s",
			tag, strings.TrimSpace(string(out)))
	}
	return true, nil
}

// assetName は tag に対応するこのプラットフォームの資産名を返す。
func assetName(tag string) string {
	name := fmt.Sprintf("narikiri-%s-%s-%s", tag, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// writeTempBinary はダウンロードしたバイナリを dir 内の一時ファイルに
// 書き出してパスを返す。Windows で実行するには拡張子 .exe が要るので、
// パターンに .exe を含めておく。
func writeTempBinary(data []byte, dir string) (string, error) {
	f, err := os.CreateTemp(dir, "narikiri-upgrade-*.exe")
	if err != nil {
		return "", fmt.Errorf("一時ファイルの作成に失敗: %w", err)
	}
	path := f.Name()
	fail := func(err error) (string, error) {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		return fail(fmt.Errorf("一時ファイルへの書き込みに失敗: %w", err))
	}
	if err := f.Chmod(0o755); err != nil {
		return fail(fmt.Errorf("一時ファイルの実行権限の設定に失敗: %w", err))
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", fmt.Errorf("一時ファイルへの書き込みに失敗: %w", err)
	}
	return path, nil
}

// get は GET リクエストを送る。リリース配布は無認証で取得できるので、
// ヘッダは何も付けない。
func get(ctx context.Context, client *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

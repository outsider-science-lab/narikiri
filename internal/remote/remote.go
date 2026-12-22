// Package remote は git の origin URL から「どのフォージの、どの owner/repo か」を割り出す。
package remote

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// Target は origin から読み取れた宛先。
// フォージとして解釈できなかった場合は Host が空になる。
type Target struct {
	Host  string // 例 "github.com", "code.ledyba.org"。フォージでなければ空
	Owner string
	Repo  string
}

// IsForge は、この宛先がフォージ上のリポジトリとして解決できたかを返す。
func (t Target) IsForge() bool { return t.Host != "" && t.Owner != "" }

// ErrNoRepository は、git がリポジトリを開けず、origin を読めなかったことを表す。
var ErrNoRepository = errors.New("git リポジトリを開けない")

// FromGit は origin の URL を読んで解析する。
//
// 見るのはカレントディレクトリのリポジトリ。gitOpts に git のグローバルオプション（"-C", <path> など）を
// 渡すと、それが指すリポジトリを見る。パスの解釈は git 自身に任せる。
// linked worktree や submodule の中でも、git 自身がそこの設定を解決するので追加の処理は要らない。
//
// remote が1つも無いリポジトリ（git init しただけ、など）では、空の Target と空の URL を返す。
// git リポジトリの外では ErrNoRepository を返す。続けられるかどうかは呼び出し側が決める。
// origin は無いが他の remote があるリポジトリでは、それ以外のエラーにする。
// gh は origin 以外の remote（upstream など）からも宛先を拾うので、そこをフォージ無しとして
// 通すと、宛先があるのに認証だけが塞がれた状態で gh が動いてしまう。
func FromGit(gitOpts ...string) (Target, string, error) {
	git := func(args ...string) ([]byte, error) {
		return exec.Command("git", slices.Concat(gitOpts, args)...).Output()
	}

	out, err := git("remote", "get-url", "origin")
	// git remote get-url は、その名前の remote が無いと終了コード 2 を返す（git-remote(1)）。
	// リポジトリの外では 128 なので区別できる。
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
		remotes, err := git("remote")
		if err != nil {
			return Target{}, "", fmt.Errorf("remote の一覧を読めない: %w", err)
		}
		if names := strings.Fields(string(remotes)); len(names) > 0 {
			return Target{}, "", fmt.Errorf("origin が無く、他の remote（%s）がある。宛先を判定できないので --repo / --host を渡す",
				strings.Join(names, ", "))
		}
		return Target{}, "", nil
	}
	if exitErr != nil && exitErr.ExitCode() == 128 {
		return Target{}, "", fmt.Errorf("%w: %s", ErrNoRepository, strings.TrimSpace(string(exitErr.Stderr)))
	}
	if err != nil {
		return Target{}, "", fmt.Errorf("origin の URL を読めない: %w", err)
	}
	url := strings.TrimSpace(string(out))
	return Parse(url), url, nil
}

// Parse は origin URL を解析する。フォージとして解釈できない形なら空の Target を返す。
// エラーにしないのは、「フォージ無し」が正常な状態だから（例 backup:/srv/git/outsider-science-lab/narikiri）。
func Parse(url string) Target {
	s := url

	switch {
	case strings.Contains(s, "://"):
		// scheme 付き: https://host/owner/repo, ssh://git@host:2222/owner/repo
		i := strings.Index(s, "://")
		s = s[i+3:]
		if at := strings.LastIndex(hostPart(s), "@"); at >= 0 {
			s = s[at+1:]
		}
		host, path, ok := strings.Cut(s, "/")
		if !ok {
			return Target{}
		}
		return build(stripPort(host), path)

	case strings.Contains(s, ":"):
		// scp 風: git@host:owner/repo.git / backup:/srv/git/outsider-science-lab/narikiri
		hostish, path, _ := strings.Cut(s, ":")
		if at := strings.LastIndex(hostish, "@"); at >= 0 {
			hostish = hostish[at+1:]
		}
		// 絶対パスは owner/repo ではなくファイルシステム上の場所を指している。
		if strings.HasPrefix(path, "/") {
			return Target{}
		}
		return build(hostish, path)
	}

	// ローカルパスなど
	return Target{}
}

// FromCredential は、git が credential helper に渡す host と path から宛先を割り出す。
// owner/repo の形でなければ、Parse と同じく空の Target を返す。
//
// URL は .gitmodules など、利用者が書いたとは限らない所からも来て、%5C のような表記は git が戻してある。
// owner はトークンを選ぶキーになるので、フォージが名前に許す文字だけを通す。
func FromCredential(host, path string) Target {
	h := credentialHost.FindStringSubmatch(host)
	p := credentialPath.FindStringSubmatch(path)
	if h == nil || p == nil {
		return Target{}
	}
	return build(h[1], p[1])
}

var (
	credentialHost = regexp.MustCompile(`^([A-Za-z0-9.-]+)(?::[0-9]+)?$`)
	// Git LFS は owner/repo.git の後ろに /info/lfs を付けることがある。
	credentialPath = regexp.MustCompile(`^([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)(?:/info/lfs(?:/.*)?|/)?$`)
)

// hostPart は最初の "/" までを返す。scheme を剥がした直後の userinfo@host:port を切り出すのに使う。
func hostPart(s string) string {
	if i := strings.Index(s, "/"); i >= 0 {
		return s[:i]
	}
	return s
}

func stripPort(host string) string {
	if i := strings.LastIndex(host, ":"); i >= 0 {
		return host[:i]
	}
	return host
}

// build は host とパス部分から Target を組み立てる。
// owner/repo ちょうど2階層でなければフォージ扱いしない（推測しない）。
func build(host, path string) Target {
	path = strings.TrimPrefix(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.TrimSuffix(path, "/")
	if host == "" || path == "" {
		return Target{}
	}
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Target{}
	}
	return Target{Host: host, Owner: parts[0], Repo: parts[1]}
}

package cmd

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/forge"
)

// addGitHubApp は、writeRunConfig が用意したキャラクター koto に、鍵として読める秘密鍵の GitHub App を足す。
func addGitHubApp(t *testing.T) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	addForges(t, map[string]*config.Forge{"github.com": {
		Kind: config.KindGitHubApp, AppID: 1, Slug: "koto", BotUserID: 42,
		PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
	}})
}

// newSilentProxy は、接続を受け付けるだけで返事をしないプロキシの URL と、受けた接続の数を返す。
// 期限の無い待ちでテストが終わらなくならないよう、40 秒たった接続は切る。
func newSilentProxy(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var conns atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			time.AfterFunc(40*time.Second, func() { c.Close() })
		}
	}()
	return "http://" + l.Addr().String(), &conns
}

// GitHub に届かなくても、手元の操作は数秒で、名義の付いた状態で実行される。続けて呼んでも待たない。
//
// Go はプロキシの環境変数を 1 回しか読まないので、子プロセスで確かめる。
func TestRunDoesNotWaitForUnreachableGitHub(t *testing.T) {
	writeRunConfig(t)
	addGitHubApp(t)
	repo := initRepo(t, "https://github.com/owner/repo.git")
	proxy, conns := newSilentProxy(t)
	// 空の NO_PROXY は無いものとして扱われ、no_proxy が読まれる。
	env := []string{"HTTPS_PROXY=" + proxy, "https_proxy=" + proxy, "NO_PROXY=", "no_proxy="}

	// 期限の 5 秒に、計算機が忙しいときの起動の遅れを見込む。2 回目に待たないことは、接続が無いことで分かる。
	const limit = 20 * time.Second
	for _, tt := range []struct {
		name  string
		conns int32
	}{
		{"1 回目", 1},
		{"2 回目", 0},
	} {
		conns.Store(0)
		start := time.Now()
		code, stderr := narikiri(t, repo, env, "run", "koto", "--", "git", "-c", "alias.x=!git var GIT_AUTHOR_IDENT >&2", "x")
		if took := time.Since(start); took > limit {
			t.Errorf("%s: %v かかった, want %v 以内", tt.name, took, limit)
		}
		if code != 0 || !strings.Contains(stderr, "koto[bot] <42+koto[bot]@users.noreply.github.com>") {
			t.Errorf("%s: 終了コード = %d, want 0 と bot の名義\n%s", tt.name, code, stderr)
		}
		if got := conns.Load(); got != tt.conns {
			t.Errorf("%s: プロキシへの接続 = %d 回, want %d 回", tt.name, got, tt.conns)
		}
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// App が無いと覚えていても、gh を直接実行するときは問い合わせる。中で gh を呼ぶだけのコマンドは問い合わせない。
func TestRunEnvAsksAgainOnlyForGH(t *testing.T) {
	writeRunConfig(t)
	addGitHubApp(t)
	t.Chdir(initRepo(t, "https://github.com/owner/repo.git"))

	requests := 0
	old := http.DefaultTransport
	http.DefaultTransport = roundTripper(func(req *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"message": "Not Found"}`)), Request: req}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })

	// 問い合わせた回だけ、直し方の全文を 2 行で出す。続けて呼んだときは、次の一手だけの 1 行にする。
	for _, tt := range []struct {
		argv []string
		want int
	}{
		{[]string{"git", "status"}, 3},
		{[]string{"git", "status"}, 0},
		{[]string{"bash", "-c", "gh pr list"}, 0},
		{[]string{"gh", "pr", "list"}, 3},
		{[]string{filepath.Join("bin", "GH.exe"), "pr", "list"}, 3},
	} {
		requests = 0
		var warn bytes.Buffer
		env, err := runEnv("koto", tt.argv, &warn)
		if err != nil {
			t.Fatal(err)
		}
		if requests != tt.want {
			t.Errorf("%q: 問い合わせ = %d 回, want %d 回", tt.argv, requests, tt.want)
		}
		if env["GH_TOKEN"] != forge.BlockedToken {
			t.Errorf("%q: GH_TOKEN = %q", tt.argv, env["GH_TOKEN"])
		}
		lines, wants := 2, []string{"最長 10 分", "他人の owner なら、手元の操作には影響が無い", "`gh` など、この宛先のトークンを使う操作は失敗する"}
		if tt.want == 0 {
			lines, wants = 1, []string{"narikiri: 警告: 名義だけを付けて実行し、`gh` の認証は塞ぐ。", "前に確かめた"}
		}
		for _, want := range append(wants, "自分の owner なら https://github.com/apps/koto/installations/new で入れ、`narikiri run koto -- gh --version` を 1 回実行する") {
			if !strings.Contains(warn.String(), want) {
				t.Errorf("%q: 警告に %q が無い: %s", tt.argv, want, warn.String())
			}
		}
		if got := strings.Count(warn.String(), "\n"); got != lines {
			t.Errorf("%q: 警告 = %d 行, want %d 行: %s", tt.argv, got, lines, warn.String())
		}
	}
}

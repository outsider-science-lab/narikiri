package cmd

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/forge"
	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// setTargetFlags は、--host と --repo を渡した状態にする。
func setTargetFlags(t *testing.T, host, repo string) {
	t.Helper()
	flagHost, flagRepo = host, repo
	t.Cleanup(func() { flagHost, flagRepo = "", "" })
}

// setGitHubTokens は、koto に GitHub App を足し、owners のトークン ghs-<owner> をキャッシュに置く。
// ほかの owner のトークンの問い合わせは respond が受け、その回数を数える。
func setGitHubTokens(t *testing.T, respond roundTripper, owners ...string) *int {
	t.Helper()
	addGitHubApp(t)
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range owners {
		if err := cache.Put("koto", "github.com", owner, "ghs-"+owner, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	requests := new(int)
	old := http.DefaultTransport
	http.DefaultTransport = roundTripper(func(req *http.Request) (*http.Response, error) {
		*requests++
		return respond(req)
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	return requests
}

// noApp は、どの owner にも App が無いと答える GitHub。
func noApp(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"message":"Not Found"}`)), Request: req}, nil
}

// unreachable は、つながらない GitHub。
func unreachable(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }

// gh / fgj の引数から宛先を読む。はっきり書かれていないものは推測しない。
func TestTargetFromArgv(t *testing.T) {
	forgejo := remote.Target{Host: "code.ledyba.org"} // fgj はホストだけを読む
	github := remote.Target{Host: "github.com", Owner: "owner", Repo: "repo"}
	other := remote.Target{Host: "git.example.com", Owner: "owner", Repo: "repo"}
	none := remote.Target{}
	tests := []struct {
		argv string
		want remote.Target
	}{
		{"fgj pr list -R code.ledyba.org/owner/repo", forgejo},
		{"fgj.exe pr list -Rcode.ledyba.org/owner/repo", forgejo},
		{"fgj pr list -R=code.ledyba.org/owner/repo", forgejo},
		{"fgj pr close 1 -dR code.ledyba.org/owner/repo", forgejo},
		{"fgj pr list --repo=code.ledyba.org/owner/repo", forgejo},
		{"fgj -R code.ledyba.org/owner/repo pr list", forgejo},
		{"fgj pr list --repo code.ledyba.org/owner/repo", forgejo},
		{"fgj pr list -R owner/repo --hostname code.ledyba.org", forgejo},
		{"fgj --hostname=code.ledyba.org pr list -R owner/repo", forgejo},
		{"fgj pr list -R other/x -R code.ledyba.org/owner/repo", forgejo}, // 後に書いたものが効く
		{"fgj pr list --hostname CODE.ledyba.org/", forgejo},
		{"fgj api repos/owner/repo --hostname code.ledyba.org", forgejo},
		{"fgj api -X GET https://code.ledyba.org/api/v1/user", forgejo},
		{"fgj pr list --hostname git.example.com -R code.ledyba.org/owner/repo", forgejo},
		{"fgj pr list -R code.ledyba.org:3000/owner/repo", remote.Target{Host: "code.ledyba.org:3000"}}, // ポートが違えば別のサーバー

		{"gh pr list -R owner/repo", github},
		{"gh pr list -Rowner/repo", github},
		{"gh -R owner/repo pr list", github},
		{"gh pr list -R github.com/owner/repo", github},
		{"gh pr list -R GitHub.com/owner/repo", github},
		{"gh pr list -R https://github.com/owner/repo.git", github},
		{"gh pr list -R git@github.com:owner/repo", github},
		{"gh pr list -R www.github.com/owner/repo", github},
		{"gh repo clone https://www.github.com/owner/repo", github},
		{"gh pr list -R git.example.com/owner/repo", other},
		{"gh api repos/owner/repo", github},
		{"gh api /repos/owner/repo/pulls?state=all", github},
		{"gh api repos/owner/repo?x=a/b", github},
		{"gh api --input - repos/owner/repo/issues", github},
		{"gh api -X POST --paginate repos/owner/repo/issues", github},
		{"gh api repos/owner/repo --hostname git.example.com", other},
		{"gh repo view owner/repo --json name", github},
		{"gh repo clone owner/repo dir/sub", github},
		{"gh repo clone https://github.com/owner/repo", github},
		{"gh repo clone owner/repo -- --depth 1", github},

		{"fgj pr list -R owner/repo", none}, // どのホストか書かれていない
		{"fgj repo view owner/repo", none},
		{"fgj api repos/owner/repo", none},
		{"fgj pr list -R", none},
		{"fgj pr list --hostname", none},
		{"fgj pr list --hostname=", none},
		{"fgj pr list -R repo", none},
		{"fgj pr list -R code.ledyba.org/../repo?x", none},
		{"fgj pr list -R https://code.ledyba.org/owner/repo", none},
		{"fgj api https://user@code.ledyba.org/api/v1/user", none},
		{"fgj pr list -- -R code.ledyba.org/owner/repo", none},
		{"fgj issue create -t api -b https://git.example.com/owner/repo", none},
		{"fgj", none},

		{"gh pr create -bRelease/notes", none}, // -b の値
		{"gh api user --input repos/x/y", none},
		{"gh api repos/{owner}/{repo}/pulls", none},
		{"gh api repos/owner", none},
		{"gh api user --hostname git.example.com", none}, // owner が分からない
		{"gh repo read-file a/b", none},
		{"gh repo view --json a/b", none},
		{"gh repo view -ta/b", none},
		{"gh repo fork owner/repo", none},
		{"gh pr view https://github.com/owner/repo/pull/1", none},
		{"gh issue create -t api -b repos/owner/repo", none},
		{"gh pr list -- -R owner/repo", none},
		{"gh", none},

		{"git diff -R code.ledyba.org/owner/repo", none},
		{"make -R code.ledyba.org/owner/repo", none},
		{"env gh -R owner/repo pr list", none},
	}
	for _, tt := range tests {
		t.Run(tt.argv, func(t *testing.T) {
			if got := targetFromArgv(strings.Fields(tt.argv)); got != tt.want {
				t.Errorf("targetFromArgv() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// 空白を含む値の書き出しが -R や --hostname に見えても、本文を宛先と取り違えず、先に読めた宛先も消さない。
func TestTargetFromArgvSkipsText(t *testing.T) {
	github := remote.Target{Host: "github.com", Owner: "owner", Repo: "repo"}
	forgejo := remote.Target{Host: "code.ledyba.org"}
	for _, tt := range []struct {
		argv []string
		want remote.Target
	}{
		{[]string{"gh", "-R", "owner/repo", "issue", "create", "-b", "-R を直す"}, github},
		{[]string{"gh", "issue", "create", "-b", "-R を a/b に"}, remote.Target{}},
		{[]string{"fgj", "-R", "code.ledyba.org/owner/repo", "issue", "create", "-b", "-R を a/b/c に"}, forgejo},
		{[]string{"fgj", "issue", "create", "-b", "-R を a/b/c に"}, remote.Target{}},
		{[]string{"fgj", "issue", "create", "-b", "--hostname=x を直す"}, remote.Target{}},
	} {
		if got := targetFromArgv(tt.argv); got != tt.want {
			t.Errorf("targetFromArgv(%q) = %+v, want %+v", tt.argv, got, tt.want)
		}
	}
}

// 宛先は、--host / --repo、コマンドに書いた宛先、origin の順に、最初に決まったものを使う。
func TestRunEnvTargetOrder(t *testing.T) {
	const github, forgejo, plain = "https://github.com/o1/repo.git", "https://code.ledyba.org/owner/repo.git", "backup:/srv/git/x"
	tests := []struct {
		name       string
		origin     string // 空ならリポジトリの外
		host, repo string
		argv       string
		gh, fgj    string
		email      string
	}{
		{"origin", github, "", "", "gh pr list", "ghs-o1", "", "42+koto[bot]@users.noreply.github.com"},
		{"同じホストの別の owner", github, "", "", "gh pr list -R o2/repo", "ghs-o2", "", "42+koto[bot]@users.noreply.github.com"},
		{"--host と --repo が勝つ", github, "github.com", "o3/repo", "gh pr list -R o2/repo", "ghs-o3", "", "42+koto[bot]@users.noreply.github.com"},
		{"--repo だけでも勝つ", github, "", "o3/repo", "gh pr list -R o2/repo", "ghs-o3", "", "42+koto[bot]@users.noreply.github.com"},
		{"コマンドの宛先は git には効かない", github, "", "", "git diff -R o2/repo", "ghs-o1", "", "42+koto[bot]@users.noreply.github.com"},

		{"Forgejo の中の gh -R", forgejo, "", "", "gh release list -R o2/repo", "ghs-o2", "", "42+koto[bot]@users.noreply.github.com"},
		{"GitHub の中の fgj -R", github, "", "", "fgj issue list -R code.ledyba.org/owner/repo", "", "pat-dummy", "koto@example.com"},
		{"GitHub の中の、ホストの無い fgj -R", github, "", "", "fgj issue list -R owner/repo", "ghs-o1", "", "42+koto[bot]@users.noreply.github.com"},
		{"Forgejo の中の、ホストの無い fgj -R", forgejo, "", "", "fgj issue list -R owner/other", "", "pat-dummy", "koto@example.com"},
		{"フォージでない origin の中の gh -R", plain, "", "", "gh pr list -R o2/repo", "ghs-o2", "", "42+koto[bot]@users.noreply.github.com"},

		{"外で fgj api --hostname", "", "", "", "fgj api repos/owner/repo --hostname code.ledyba.org", "", "pat-dummy", "koto@example.com"},
		{"外で --host だけ", "", "code.ledyba.org", "", "fgj api user", "", "pat-dummy", "koto@example.com"},
		{"外で gh api", "", "", "", "gh api repos/o2/repo/pulls", "ghs-o2", "", "42+koto[bot]@users.noreply.github.com"},
		{"外で gh repo view", "", "", "", "gh repo view o2/repo", "ghs-o2", "", "42+koto[bot]@users.noreply.github.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeRunConfig(t)
			requests := setGitHubTokens(t, noApp, "o1", "o2", "o3")
			dir := t.TempDir()
			t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
			if tt.origin != "" {
				dir = initRepo(t, tt.origin)
			}
			t.Chdir(dir)
			setTargetFlags(t, tt.host, tt.repo)

			var warn bytes.Buffer
			env, err := runEnv("koto", strings.Fields(tt.argv), &warn)
			if err != nil {
				t.Fatal(err)
			}
			for k, want := range map[string]string{"GH_TOKEN": tt.gh, "FGJ_TOKEN": tt.fgj} {
				if want == "" {
					want = forge.BlockedToken
				}
				if env[k] != want {
					t.Errorf("%s = %q, want %q", k, env[k], want)
				}
			}
			if env["GIT_AUTHOR_EMAIL"] != tt.email {
				t.Errorf("名義 = %q, want %q", env["GIT_AUTHOR_EMAIL"], tt.email)
			}
			if *requests != 0 || warn.Len() != 0 {
				t.Errorf("問い合わせ = %d 回、警告 = %q", *requests, warn.String())
			}
		})
	}
}

// ホストの違う fgj には、どちらのホストのトークンも渡らない。
func TestRunEnvKeepsTokenFromOtherServer(t *testing.T) {
	writeRunConfig(t)
	t.Chdir(initRepo(t, "https://code.ledyba.org/owner/repo.git"))
	for _, argv := range []string{
		"fgj pr list -R code.ledyba.org:3000/owner/repo",
		"fgj api http://code.ledyba.org:8080/api/v1/user",
		"fgj pr list -R git.example.com/owner/repo --hostname code.ledyba.org",
	} {
		env, err := runEnv("koto", strings.Fields(argv), &bytes.Buffer{})
		if err == nil && env["FGJ_TOKEN"] != forge.BlockedToken {
			t.Errorf("%s: FGJ_TOKEN = %q", argv, env["FGJ_TOKEN"])
		}
	}
}

// コマンドに書いた owner に App が無ければ、公開の情報を読めるよう、同じホストの origin のトークンで実行して知らせる。
func TestRunEnvFallsBackToOrigin(t *testing.T) {
	const github = "https://github.com/o1/repo.git"
	const readHint = "公開の情報を読むだけなら、`narikiri run` に --host github.com --repo <App のある owner>/<repo> を付ける"
	tests := []struct {
		name       string
		origin     string
		host, repo string
		argv       string
		respond    roundTripper
		want       string
		warn       string
		noWarn     string
	}{
		{"origin のトークンに戻す", github, "", "", "gh api repos/cli/cli", noApp,
			"ghs-o1", "cli に App が無いので、origin（o1）のトークンで実行する", "警告"},
		{"届かないときは戻さない", github, "", "", "gh api repos/cli/cli", unreachable,
			forge.BlockedToken, "GitHub から返事が無い", "origin（o1）"},
		{"--repo を渡したときは戻さない", github, "", "cli/cli", "gh pr list", noApp,
			forge.BlockedToken, "cli に App がインストールされていない", readHint},
		{"origin が別のホストなら戻さない", "https://code.ledyba.org/o1/repo.git", "", "", "gh api repos/cli/cli", noApp,
			forge.BlockedToken, readHint, "origin（o1）"},
		{"origin も同じ owner なら戻さない", "https://github.com/CLI/other.git", "", "", "gh api repos/cli/cli", noApp,
			forge.BlockedToken, readHint, "origin（CLI）"},
		{"origin の owner にも App が無い", "https://github.com/o9/repo.git", "", "", "gh api repos/cli/cli", noApp,
			forge.BlockedToken, "cli に App が無いので、`gh` の認証は塞ぐ", "origin（o9）"},
		{"戻せないときは、効かない案内をしない", "https://code.ledyba.org/o1/repo.git", "", "", "gh api repos/cli/cli", noApp,
			forge.BlockedToken, "https://github.com/apps/koto/installations/new で入れて、同じコマンドをやり直す", "gh --version"},
		{"origin だけで決めたとき", "https://github.com/o9/repo.git", "", "", "gh pr list", noApp,
			forge.BlockedToken, "o9 に App がインストールされていない", readHint},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeRunConfig(t)
			setGitHubTokens(t, tt.respond, "o1")
			t.Chdir(initRepo(t, tt.origin))
			setTargetFlags(t, tt.host, tt.repo)

			var warn bytes.Buffer
			env, err := runEnv("koto", strings.Fields(tt.argv), &warn)
			if err != nil {
				t.Fatal(err)
			}
			if env["GH_TOKEN"] != tt.want {
				t.Errorf("GH_TOKEN = %q, want %q", env["GH_TOKEN"], tt.want)
			}
			if !strings.Contains(warn.String(), tt.warn) || strings.Contains(warn.String(), tt.noWarn) {
				t.Errorf("警告 = %q, want %q を含み、%q を含まない", warn.String(), tt.warn, tt.noWarn)
			}
		})
	}
}

// 「App が無い」と覚えていても、いなくても、origin のトークンに戻す。
func TestEnvFromOriginAfterMark(t *testing.T) {
	writeRunConfig(t)
	setGitHubTokens(t, noApp, "o1")
	t.Chdir(initRepo(t, "https://github.com/o1/repo.git"))
	argv := []string{"gh", "api", "repos/cli/cli"}
	for i := range 2 { // 1 回目が覚え書きを残す
		var warn bytes.Buffer
		env, err := runEnv("koto", argv, &warn)
		if err != nil {
			t.Fatal(err)
		}
		if env["GH_TOKEN"] != "ghs-o1" || !strings.Contains(warn.String(), "origin（o1）のトークンで実行する") {
			t.Errorf("%d 回目: GH_TOKEN = %q、警告 = %q", i+1, env["GH_TOKEN"], warn.String())
		}
	}

	// 覚え書きから返ったエラーも、同じ型で見分けられる。
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := resolvePlan("koto", argv)
	if err != nil {
		t.Fatal(err)
	}
	_, tokenErr := plan.Env(t.Context(), cache)
	var app *forge.NoAppError
	if !forge.Remembered(tokenErr) || !errors.As(tokenErr, &app) {
		t.Fatalf("前提: 覚え書きから返る: %v", tokenErr)
	}
	if origin, env := envFromOrigin(plan, argv, cache); origin == nil || env["GH_TOKEN"] != "ghs-o1" {
		t.Errorf("覚え書きから返ったときに origin へ戻していない: %v", env["GH_TOKEN"])
	}
}

// 戻した先の origin も、gh の直接の実行なので、覚え書きを信じずに問い合わせる。
func TestRunEnvFallbackIgnoresMark(t *testing.T) {
	writeRunConfig(t)
	setGitHubTokens(t, func(req *http.Request) (*http.Response, error) {
		body := `{"message":"Not Found"}`
		status := http.StatusNotFound
		switch req.URL.Path {
		case "/repos/o1/repo/installation":
			status, body = http.StatusOK, `{"id":1}`
		case "/app/installations/1/access_tokens":
			status, body = http.StatusCreated, `{"token":"ghs-new","expires_at":"`+time.Now().Add(time.Hour).Format(time.RFC3339)+`"}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.PutMark("koto", "github.com", "o1", tokencache.Mark{Kind: tokencache.NoApp, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(initRepo(t, "https://github.com/o1/repo.git"))

	var warn bytes.Buffer
	env, err := runEnv("koto", []string{"gh", "api", "repos/cli/cli"}, &warn)
	if err != nil {
		t.Fatal(err)
	}
	if env["GH_TOKEN"] != "ghs-new" {
		t.Errorf("GH_TOKEN = %q, want 取り直した origin のもの\n%s", env["GH_TOKEN"], warn.String())
	}
}

// owner が分からなければ、GitHub のトークンを選べない。問い合わせずに塞ぎ、足りないものを知らせる。
func TestGitHubNeedsOwner(t *testing.T) {
	writeRunConfig(t)
	requests := setGitHubTokens(t, noApp)
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)
	setTargetFlags(t, "github.com", "")
	const want = "owner が分からないので、github.com のトークンを選べない（`narikiri` に --repo <owner>/<repo> も渡す）"

	var warn bytes.Buffer
	env, err := runEnv("koto", []string{"gh", "api", "user"}, &warn)
	if err != nil {
		t.Fatal(err)
	}
	if env["GH_TOKEN"] != forge.BlockedToken || *requests != 0 || !strings.Contains(warn.String(), want) {
		t.Errorf("GH_TOKEN = %q、問い合わせ = %d 回、警告 = %q", env["GH_TOKEN"], *requests, warn.String())
	}
	if out := resolveOutput(t); !strings.Contains(out, want) {
		t.Errorf("resolve が、owner が要ることを出していない: %s", out)
	}
}

// 設定の無いホストが ~/.ssh/config の別名なら、setup では直らないので、resolve も run と同じ直し方を出す。
func TestResolveUnconfiguredHost(t *testing.T) {
	writeRunConfig(t)
	t.Chdir(initRepo(t, "git@github-alias:owner/repo.git"))
	out := resolveOutput(t)
	for _, want := range []string{"narikiri setup koto --host github-alias", "フォージの別名なら、本来のホストの HTTPS の URL を使う"} {
		if !strings.Contains(out, want) {
			t.Errorf("resolve の出力に %q が無い: %s", want, out)
		}
	}
}

// resolveOutput は、いまの場所での resolve koto の出力を返す。
func resolveOutput(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	resolveCmd.SetOut(&out)
	t.Cleanup(func() { resolveCmd.SetOut(nil) })
	if err := resolveCmd.RunE(resolveCmd, []string{"koto"}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

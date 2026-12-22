package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v88/github"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// AppsTransport は App 自身（installation ではない）として API を叩く transport を作る。
// setup と installation の解決に使う。
func AppsTransport(f *config.Forge) (*ghinstallation.AppsTransport, error) {
	return ghinstallation.NewAppsTransport(http.DefaultTransport, f.AppID, []byte(f.PrivateKey))
}

// AppClient は App の JWT で認証する GitHub クライアント。
func AppClient(f *config.Forge) (*github.Client, error) {
	atr, err := AppsTransport(f)
	if err != nil {
		return nil, err
	}
	return github.NewClient(github.WithHTTPClient(&http.Client{Transport: atr}))
}

// トークンの取得を待つ長さ。最大 4 往復（インストールの問い合わせ 3 つと発行）の合計。
//
// AppsTransport と AppClient は setup も使うので、期限はそこではなく githubToken で付ける。
const (
	localWait = 5 * time.Second  // 認証が要るとは限らない実行。届かなくても、手元の操作を待たせない
	authWait  = 30 * time.Second // 認証が要る操作
)

// NoOwnerError は、owner が分からず、GitHub のトークンを選べないことを表す。
type NoOwnerError struct{ Host string }

func (e *NoOwnerError) Error() string {
	return fmt.Sprintf("owner が分からないので、%s のトークンを選べない（`narikiri` に --repo <owner>/<repo> も渡す）", e.Host)
}

// NoAppError は、owner に App がインストールされていないことを表す。
type NoAppError struct {
	Character   string
	Owner, Slug string
	At          time.Time // 覚え書きから返したときは、確かめた時刻。いま確かめたならゼロ値
}

func (e *NoAppError) Error() string {
	todo := fmt.Sprintf("自分の owner なら https://github.com/apps/%s/installations/new で入れ、%s を 1 回実行する", e.Slug, fetchCommand(e.Character))
	if !e.At.IsZero() {
		return fmt.Sprintf("%s に App がインストールされていない（%s前に確かめた）。%s", e.Owner, ago(e.At), todo)
	}
	return fmt.Sprintf("%s に App がインストールされていない。%s（しなければ、ほかのコマンドの中で使えるまで最長 %d 分）。"+
		"他人の owner なら、手元の操作には影響が無い",
		e.Owner, todo, tokencache.NoAppTTL/time.Minute)
}

// UnreachableError は、GitHub から応答が無かったことを表す。
type UnreachableError struct {
	Character string
	Reason    string    // 待った長さと、通信のエラー。覚え書きから返したときは空
	Local     bool      // localWait しか待っていない
	At        time.Time // 覚え書きから返したときは、確かめた時刻。いま確かめたならゼロ値
}

func (e *UnreachableError) Error() string {
	if !e.At.IsZero() {
		return fmt.Sprintf("GitHub から返事が無い（%s前に確かめた）。ネットワークを確かめる。回線が遅いだけなら、%s を 1 回実行する",
			ago(e.At), fetchCommand(e.Character))
	}
	msg := fmt.Sprintf("GitHub から返事が無い（%s）。ネットワークと HTTPS_PROXY を確かめる", e.Reason)
	if e.Local {
		msg += fmt.Sprintf("。回線が遅いだけなら、%s を 1 回実行すると %d 秒まで待ち、その後はほかのコマンドの中でも通る。"+
			"この後 %d 分は問い合わせない", fetchCommand(e.Character), authWait/time.Second, tokencache.UnreachableTTL/time.Minute)
	}
	return msg
}

// fetchCommand は、覚え書きを見ずにトークンを取り直させるコマンド。
// 「gh を実行する」とだけ書くと、narikiri run を付けずに、人間の認証で実行されてしまう。
func fetchCommand(character string) string {
	return "`narikiri run " + character + " -- gh --version`"
}

// Remembered は、err が、いま問い合わせた結果ではなく、覚え書きから返したものかを返す。
func Remembered(err error) bool {
	var noApp *NoAppError
	var unreachable *UnreachableError
	return errors.As(err, &noApp) && !noApp.At.IsZero() || errors.As(err, &unreachable) && !unreachable.At.IsZero()
}

// ago は、at からの経過を「3 分」のように書く。
func ago(at time.Time) string {
	age := time.Since(at)
	if age < time.Minute {
		return fmt.Sprintf("%d 秒", age/time.Second)
	}
	return fmt.Sprintf("%d 分", age/time.Minute)
}

// findInstallation は owner（と分かっていれば repo）からインストールを引く。
//
// インストール ID を設定ファイルに持たないのは、App を新しい org に入れるたびに
// 手で書き足す羽目になり、書き忘れが静かな失敗になるため。owner から引けば
// 設定を触らずに新しい org へ広がる。
func findInstallation(ctx context.Context, cl *github.Client, slug, owner, repo string) (int64, error) {
	finds := []func() (*github.Installation, *github.Response, error){
		func() (*github.Installation, *github.Response, error) {
			return cl.Apps.GetOrganizationInstallation(ctx, owner)
		},
		func() (*github.Installation, *github.Response, error) { return cl.Apps.GetUserInstallation(ctx, owner) },
	}
	if repo != "" {
		finds = slices.Insert(finds, 0, func() (*github.Installation, *github.Response, error) {
			return cl.Apps.GetRepositoryInstallation(ctx, owner, repo)
		})
	}

	var failed error
	for _, find := range finds {
		inst, res, err := find()
		if err == nil {
			return inst.GetID(), nil
		}
		// 届かなければ、残りも届かない。続けると、その分だけ待たせる。
		if ctx.Err() != nil || res == nil && isSendError(err) {
			return 0, &UnreachableError{Reason: err.Error()}
		}
		if res == nil {
			failed = err // 要求を組み立てられず、送っていない
		} else if !isNotInstalled(err) {
			failed = fmt.Errorf("%w%s", err, failureHint(res.StatusCode, err))
		}
	}
	// 1 つでも調べられなかったものがあれば、入っていないとは言い切れない。
	if failed != nil {
		return 0, fmt.Errorf("%s に App がインストールされているか調べられない: %w", owner, failed)
	}
	return 0, &NoAppError{Owner: owner, Slug: slug}
}

// isSendError は、go-github が応答なしで返した err が、要求を送ってからの失敗かを返す。
// 送る前の、URL を組み立てられない失敗（Op が parse のものなど）は含めない。
func isSendError(err error) bool {
	var urlErr *url.Error
	return errors.As(err, &urlErr) && urlErr.Op != "parse"
}

// isNotInstalled は、err が、App が入っていないときの GitHub の応答かを返す。
// 404 は、app_id の App そのものが無いときや、途中のプロキシのエラーページでも返る。
func isNotInstalled(err error) bool {
	var res *github.ErrorResponse
	return errors.As(err, &res) && res.Response.StatusCode == http.StatusNotFound && res.Message == "Not Found"
}

// failureHint は、GitHub の応答だけでは分からない直し方を返す。
func failureHint(status int, err error) string {
	var res *github.ErrorResponse
	if errors.As(err, &res) && res.Message == "Integration not found" {
		return "。app_id の App が GitHub に無い。`narikiri setup` に、正しい --app-id と --private-key を渡し直す"
	}
	switch status {
	case http.StatusUnauthorized:
		return "。app_id と秘密鍵が合っていないか、この PC の時計がずれている。" +
			"時計が合っていれば、`narikiri setup` に --app-id と --private-key を渡し直す"
	case http.StatusForbidden, http.StatusTooManyRequests:
		return "。問い合わせの回数の制限か、App が止められている。" +
			"時間をおいても直らなければ、GitHub で App の状態を確かめる"
	}
	return ""
}

// githubToken は、キャッシュにあるトークンか、新しく発行したものを返す。needsToken の意味は Plan.NeedsToken と同じ。
//
// App が無いことと、応答が無かったことは、短い間覚えておき、呼ぶたびに問い合わせて待たせないようにする。
// ほかの失敗は、ふつうは長く待たないので覚えない。
func githubToken(ctx context.Context, p *Plan, cache *tokencache.Cache, needsToken bool) (string, error) {
	character, host, owner := p.Character.Name, p.Target.Host, p.Target.Owner
	if owner == "" {
		return "", &NoOwnerError{Host: host}
	}
	tok, cacheErr := cache.Get(character, host, owner)
	if tok != "" {
		return tok, nil
	}

	wait := authWait
	if !needsToken {
		wait = localWait
		// トークンがあるのに読めないだけなら、覚え書きのほうが古い。
		if m, ok := cache.GetMark(character, host, owner); ok && cacheErr == nil {
			if m.Kind == tokencache.NoApp {
				return "", &NoAppError{Character: character, Owner: owner, Slug: p.Forge.Slug, At: m.At}
			}
			return "", &UnreachableError{Character: character, Local: true, At: m.At}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	start := time.Now()
	token, expiresAt, err := issueToken(ctx, p)

	// キャッシュは、次に速くするためだけのもの。書けなくても、いまの結果は変えない。
	// Windows では、ほかのプロセスが読んでいる間の置き換えが失敗する。
	var noApp *NoAppError
	var unreachable *UnreachableError
	switch {
	case errors.As(err, &noApp):
		noApp.Character = character
		_ = cache.PutMark(character, host, owner, tokencache.Mark{Kind: tokencache.NoApp, At: time.Now()})
	case errors.As(err, &unreachable):
		unreachable.Character = character
		unreachable.Reason = fmt.Sprintf("%.1f 秒待った: %s", time.Since(start).Seconds(), unreachable.Reason)
		unreachable.Local = !needsToken
		_ = cache.PutMark(character, host, owner, tokencache.Mark{Kind: tokencache.Unreachable, At: time.Now()})
	case err == nil && token != "":
		_ = cache.Put(character, host, owner, token, expiresAt)
	}
	return token, err
}

// issueToken は、GitHub に問い合わせて installation access token を発行する。
func issueToken(ctx context.Context, p *Plan) (token string, expiresAt time.Time, err error) {
	atr, err := AppsTransport(p.Forge)
	if err != nil {
		return "", time.Time{}, err
	}
	cl, err := github.NewClient(github.WithHTTPClient(&http.Client{Transport: atr}))
	if err != nil {
		return "", time.Time{}, err
	}

	id, err := findInstallation(ctx, cl, p.Forge.Slug, p.Target.Owner, p.Target.Repo)
	if err != nil {
		return "", time.Time{}, err
	}

	itr := ghinstallation.NewFromAppsTransport(atr, id)
	token, err = itr.Token(ctx)
	if err != nil {
		var httpErr *ghinstallation.HTTPError
		isHTTP := errors.As(err, &httpErr)
		// 本文を読む途中で期限が来たものは、HTTPError にならない。
		if ctx.Err() != nil || isHTTP && httpErr.Response == nil {
			return "", time.Time{}, &UnreachableError{Reason: err.Error()}
		}
		hint := ""
		if isHTTP {
			hint = failureHint(httpErr.Response.StatusCode, err)
		}
		return "", time.Time{}, fmt.Errorf("installation access token を取れない: %w%s", err, hint)
	}
	expiresAt, _, err = itr.Expiry()
	return token, expiresAt, err
}

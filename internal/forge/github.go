package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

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

	var notFound, failed error
	for _, find := range finds {
		inst, _, err := find()
		if err == nil {
			return inst.GetID(), nil
		}
		var res *github.ErrorResponse
		if errors.As(err, &res) && res.Response.StatusCode == http.StatusNotFound {
			notFound = err
		} else {
			failed = err
		}
	}
	// 1 つでも調べられなかったものがあれば、入っていないとは言い切れない。
	if failed != nil {
		return 0, fmt.Errorf("%s に App がインストールされているか調べられない: %w", owner, failed)
	}
	return 0, fmt.Errorf(
		"%s に App がインストールされていない（https://github.com/apps/%s/installations/new で入れる）: %w",
		owner, slug, notFound)
}

func githubToken(ctx context.Context, p *Plan, cache *tokencache.Cache) (string, error) {
	owner := p.Target.Owner
	if tok := cache.Get(p.Character.Name, p.Target.Host, owner); tok != "" {
		return tok, nil
	}

	atr, err := AppsTransport(p.Forge)
	if err != nil {
		return "", err
	}
	cl, err := github.NewClient(github.WithHTTPClient(&http.Client{Transport: atr}))
	if err != nil {
		return "", err
	}

	id, err := findInstallation(ctx, cl, p.Forge.Slug, owner, p.Target.Repo)
	if err != nil {
		return "", err
	}

	itr := ghinstallation.NewFromAppsTransport(atr, id)
	token, err := itr.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("installation access token を取れない: %w", err)
	}
	expiresAt, _, err := itr.Expiry()
	if err != nil {
		return "", err
	}
	if err := cache.Put(p.Character.Name, p.Target.Host, owner, token, expiresAt); err != nil {
		return "", err
	}
	return token, nil
}

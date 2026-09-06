package forge

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v88/github"

	"github.com/outsider-science-lab/as-character/internal/character"
	"github.com/outsider-science-lab/as-character/internal/tokencache"
)

// AppsTransport は App 自身（installation ではない）として API を叩く transport を作る。
// setup と installation の解決に使う。
func AppsTransport(c *character.Character, f *character.Forge) (*ghinstallation.AppsTransport, error) {
	pem, err := os.ReadFile(c.Path(f.PrivateKey))
	if err != nil {
		return nil, fmt.Errorf("private key を読めない: %w", err)
	}
	return ghinstallation.NewAppsTransport(http.DefaultTransport, f.AppID, pem)
}

// AppClient は App の JWT で認証する GitHub クライアント。
func AppClient(c *character.Character, f *character.Forge) (*github.Client, error) {
	atr, err := AppsTransport(c, f)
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
func findInstallation(ctx context.Context, cl *github.Client, owner, repo string) (int64, error) {
	if repo != "" {
		inst, _, err := cl.Apps.GetRepositoryInstallation(ctx, owner, repo)
		if err == nil {
			return inst.GetID(), nil
		}
	}

	if inst, _, err := cl.Apps.GetOrganizationInstallation(ctx, owner); err == nil {
		return inst.GetID(), nil
	}
	inst, _, err := cl.Apps.GetUserInstallation(ctx, owner)
	if err != nil {
		return 0, fmt.Errorf("%s に App がインストールされていない: %w", owner, err)
	}
	return inst.GetID(), nil
}

func githubToken(ctx context.Context, p *Plan, cache *tokencache.Cache) (string, error) {
	owner := p.Target.Owner
	if tok := cache.Get(p.Character.Name, p.Target.Host, owner); tok != "" {
		return tok, nil
	}

	atr, err := AppsTransport(p.Character, p.Forge)
	if err != nil {
		return "", err
	}
	cl, err := github.NewClient(github.WithHTTPClient(&http.Client{Transport: atr}))
	if err != nil {
		return "", err
	}

	id, err := findInstallation(ctx, cl, owner, p.Target.Repo)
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

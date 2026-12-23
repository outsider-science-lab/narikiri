package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	forgejo "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3"
)

// forgejoTokens は、サイトの管理者の token で、ほかのアカウントの token を扱う。
//
// /users/{username}/tokens での発行と削除は、そのアカウントか管理者のパスワードでの Basic 認証しか
// 受け付けない。Basic 認証は、サーバーの設定（ENABLE_BASIC_AUTHENTICATION）、二要素認証、パスキーの
// どれでも塞がるので使わない。/admin/users/{username}/tokens は write:admin の token で足りる。
// Forgejo v16 からあり、SDK には無い。
type forgejoTokens struct {
	base, adminToken, login string
	source                  string // adminToken の出どころ。エラーに書く
}

func (t *forgejoTokens) create() (*forgejo.AccessToken, error) {
	token := new(forgejo.AccessToken)
	err := t.do(http.MethodPost, "", forgejo.CreateAccessTokenOption{
		// 同じ名前の token があると、Forgejo は発行を断る。
		Name: "narikiri-" + time.Now().UTC().Format("20060102-150405"),
		Scopes: []forgejo.AccessTokenScope{
			forgejo.AccessTokenScopeRepositoryWrite,
			forgejo.AccessTokenScopeIssueWrite,
			forgejo.AccessTokenScopeUserRead,
		},
	}, token)
	if err != nil {
		return nil, err
	}
	if token.Token == "" {
		return nil, errors.New("Forgejo の応答に token が無い")
	}
	return token, nil
}

func (t *forgejoTokens) list() ([]*forgejo.AccessToken, error) {
	var tokens []*forgejo.AccessToken
	err := t.do(http.MethodGet, "?limit=50", nil, &tokens)
	return tokens, err
}

func (t *forgejoTokens) delete(id int64) error {
	return t.do(http.MethodDelete, fmt.Sprintf("/%d", id), nil, nil)
}

func (t *forgejoTokens) do(method, suffix string, in, out any) error {
	var body io.Reader
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx(), method, t.base+"/api/v1/admin/users/"+url.PathEscape(t.login)+"/tokens"+suffix, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+t.adminToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		// 401 のメッセージには、送った token がそのまま含まれる
		// （https://code.ledyba.org/outsider-science-lab/narikiri/issues/25）ので出さない。
		return fmt.Errorf("%s の token が無効", t.source)
	case resp.StatusCode == http.StatusNotFound:
		return errors.New("token を扱う admin API が見つからない（Forgejo v16 以降が要る）")
	case resp.StatusCode/100 != 2:
		var e struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("%s: %s（%s には write:admin スコープが要る）", resp.Status, e.Message, t.source)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("Forgejo の応答を読めない: %w", err)
	}
	return nil
}

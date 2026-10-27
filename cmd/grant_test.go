package cmd

import (
	"slices"
	"strings"
	"testing"
)

// grant は fgj api に処理を委譲する。scheme はホストごとの api_protocol を fgj が
// 自分で解決するので、narikiri 側では --hostname を渡すだけでよい（https://code.ledyba.org/outsider-science-lab/narikiri/issues/20）。
//
// FGJ_TOKEN は fgj の config.yaml に保存された token より優先されるので、
// grant の挙動は呼び出し元の環境に何が残っていようと NARIKIRI_ADMIN_TOKEN の
// 有無だけで決まる必要がある。
func TestGrantCommand(t *testing.T) {
	wantArgs := []string{"fgj", "api", "repos/outsider-science-lab/narikiri/collaborators/koto",
		"-X", "PUT", "-f", "permission=write", "--hostname", "code.ledyba.org"}

	t.Run("NARIKIRI_ADMIN_TOKEN が無ければ FGJ_TOKEN を積まず fgj 自身の token に任せる", func(t *testing.T) {
		t.Setenv(adminTokenEnv, "")
		c := grantCommand("code.ledyba.org", "outsider-science-lab", "narikiri", "koto")
		if !slices.Equal(c.Args, wantArgs) {
			t.Errorf("Args = %v, want %v", c.Args, wantArgs)
		}
		if hasFGJToken(c.Env) {
			t.Errorf("Env = %v, want FGJ_TOKEN を含まない", c.Env)
		}
	})

	t.Run("NARIKIRI_ADMIN_TOKEN があれば FGJ_TOKEN として上書きする", func(t *testing.T) {
		t.Setenv(adminTokenEnv, "admin-token")
		c := grantCommand("code.ledyba.org", "outsider-science-lab", "narikiri", "koto")
		if !slices.Equal(c.Args, wantArgs) {
			t.Errorf("Args = %v, want %v", c.Args, wantArgs)
		}
		if !slices.Contains(c.Env, "FGJ_TOKEN=admin-token") {
			t.Errorf("Env = %v, want に FGJ_TOKEN=admin-token を含む", c.Env)
		}
	})

	t.Run("NARIKIRI_ADMIN_TOKEN は無いが呼び出し元に FGJ_TOKEN が残っていれば取り除く", func(t *testing.T) {
		t.Setenv(adminTokenEnv, "")
		t.Setenv("FGJ_TOKEN", "leaked-from-caller")
		c := grantCommand("code.ledyba.org", "outsider-science-lab", "narikiri", "koto")
		if hasFGJToken(c.Env) {
			t.Errorf("Env = %v, want 呼び出し元の FGJ_TOKEN を含まない（fgj 自身の token に解決を任せる）", c.Env)
		}
	})

	t.Run("両方セットされていれば NARIKIRI_ADMIN_TOKEN が勝つ", func(t *testing.T) {
		t.Setenv(adminTokenEnv, "admin-token")
		t.Setenv("FGJ_TOKEN", "leaked-from-caller")
		c := grantCommand("code.ledyba.org", "outsider-science-lab", "narikiri", "koto")
		if !slices.Contains(c.Env, "FGJ_TOKEN=admin-token") {
			t.Errorf("Env = %v, want に FGJ_TOKEN=admin-token を含む", c.Env)
		}
		if slices.Contains(c.Env, "FGJ_TOKEN=leaked-from-caller") {
			t.Errorf("Env = %v, want 呼び出し元の FGJ_TOKEN=leaked-from-caller を含まない", c.Env)
		}
	})
}

func hasFGJToken(environ []string) bool {
	for _, e := range environ {
		if strings.HasPrefix(e, "FGJ_TOKEN=") {
			return true
		}
	}
	return false
}

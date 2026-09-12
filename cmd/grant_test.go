package cmd

import (
	"slices"
	"testing"
)

// grant は fgj api に処理を委譲する。scheme はホストごとの api_protocol を fgj が
// 自分で解決するので、narikiri 側では --hostname を渡すだけでよい（#20）。
func TestGrantCommand(t *testing.T) {
	wantArgs := []string{"fgj", "api", "repos/outsider-science-lab/narikiri/collaborators/koto",
		"-X", "PUT", "-f", "permission=write", "--hostname", "code.ledyba.org"}

	t.Run("NARIKIRI_ADMIN_TOKEN が無ければ Env を触らず fgj 自身の token に任せる", func(t *testing.T) {
		t.Setenv(adminTokenEnv, "")
		c := grantCommand("code.ledyba.org", "outsider-science-lab", "narikiri", "koto")
		if !slices.Equal(c.Args, wantArgs) {
			t.Errorf("Args = %v, want %v", c.Args, wantArgs)
		}
		if c.Env != nil {
			t.Errorf("Env = %v, want nil（親の環境をそのまま継承する）", c.Env)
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
}

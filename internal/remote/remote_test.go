package remote

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		url  string
		want Target
	}{
		// このレポジトリ群で実際に使われている形
		{"git@github.com:outsider-science-lab/narikiri.git", Target{"github.com", "outsider-science-lab", "narikiri"}},
		{"ssh://git@code.ledyba.org:2222/outsider-science-lab/narikiri.git", Target{"code.ledyba.org", "outsider-science-lab", "narikiri"}},

		{"https://github.com/owner/repo", Target{"github.com", "owner", "repo"}},
		{"https://github.com/owner/repo.git", Target{"github.com", "owner", "repo"}},
		{"https://user:pass@code.ledyba.org/owner/repo.git", Target{"code.ledyba.org", "owner", "repo"}},
		{"ssh://git@github.com/owner/repo.git", Target{"github.com", "owner", "repo"}},
		{"git@github.com:owner/repo", Target{"github.com", "owner", "repo"}},

		// フォージ無し。推測せずに空を返す
		{"backup:/srv/git/outsider-science-lab/narikiri", Target{}},
		{"/srv/git/outsider-science-lab/narikiri", Target{}},
		{"../sibling", Target{}},
		{"git@github.com:owner", Target{}},                     // repo が無い
		{"https://code.ledyba.org/owner/group/repo", Target{}}, // 2階層でない
		{"", Target{}},
	}

	for _, tt := range tests {
		got := Parse(tt.url)
		if got != tt.want {
			t.Errorf("Parse(%q) = %+v, want %+v", tt.url, got, tt.want)
		}
	}
}

func TestIsForge(t *testing.T) {
	if !Parse("git@github.com:owner/repo.git").IsForge() {
		t.Error("github の SSH URL はフォージとして解決されるべき")
	}
	if Parse("backup:/srv/git/outsider-science-lab/narikiri").IsForge() {
		t.Error("backup: の絶対パスはフォージ扱いしてはいけない")
	}
	// Forgejo のトークンはホストだけで決まる。
	if !(Target{Host: "code.ledyba.org"}).IsForge() {
		t.Error("ホストだけが分かっている宛先も、フォージとして扱うべき")
	}
}

// isolateGit は、ユーザーやシステムの git 設定がテストに混ざらないようにする。
func isolateGit(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func gitInit(t *testing.T, remotes ...string) string {
	t.Helper()
	dir := t.TempDir()
	cmds := [][]string{{"init", "-q"}}
	for _, r := range remotes {
		cmds = append(cmds, []string{"remote", "add", r, "https://github.com/owner/repo.git"})
	}
	for _, args := range cmds {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

func TestFromGitWithoutRemotes(t *testing.T) {
	isolateGit(t)
	dir := gitInit(t)

	// remote が1つも無いのは「フォージ無し」と同じ扱い。名義だけ付けて実行できるようにする。
	got, url, err := FromGit("-C", dir)
	if err != nil {
		t.Fatalf("remote が無いリポジトリでエラーにしてはいけない: %v", err)
	}
	if got != (Target{}) || url != "" {
		t.Errorf("FromGit = %+v, %q, want 空", got, url)
	}
}

func TestFromGitWithOtherRemoteOnly(t *testing.T) {
	isolateGit(t)
	dir := gitInit(t, "upstream")

	// gh は upstream からも宛先を拾うので、フォージ無しとして黙って通してはいけない。
	if got, _, err := FromGit("-C", dir); got != (Target{}) || err == nil || !strings.Contains(err.Error(), "origin が無く、ほかの remote（upstream）がある") {
		t.Errorf("origin が無く upstream があるリポジトリでは、理由を示すエラーにするべき: %+v, %v", got, err)
	}
}

func TestFromGitOutsideRepository(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", dir)
	t.Setenv("LC_ALL", "C")
	got, _, err := FromGit("-C", dir)
	if got != (Target{}) || err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("git リポジトリの外では、git の理由を添えたエラーにするべき: %+v, %v", got, err)
	}
}

func TestFromCredential(t *testing.T) {
	want := Target{Host: "code.ledyba.org", Owner: "owner", Repo: "repo"}
	tests := []struct {
		host, path string
		want       Target
	}{
		{"code.ledyba.org", "owner/repo.git", want},
		{"code.ledyba.org", "owner/repo", want},
		{"code.ledyba.org:8443", "owner/repo.git", want},
		{"code.ledyba.org", "owner/repo.git/info/lfs", want},
		{"code.ledyba.org", "owner/repo.git/", want},
		{"code.ledyba.org", "my-org/repo.name.git", Target{Host: "code.ledyba.org", Owner: "my-org", Repo: "repo.name"}},

		// owner/repo の形でないものは、Parse と同じくフォージのリポジトリと見なさない
		{"code.ledyba.org", "sub/owner/repo.git", Target{}},
		{"code.ledyba.org", "owner", Target{}},
		// URL は .gitmodules などからも来る。git は %5C などを戻してから渡してくる
		{"github.com", `..\..\other\github.com\alice/repo`, Target{}},
		{"github.com", "alice?x/repo", Target{}},
		{"code.ledyba.org:x@evil.example", "owner/repo.git", Target{}},
		{"code.ledyba.org", "", Target{}},
	}
	for _, tt := range tests {
		if got := FromCredential(tt.host, tt.path); got != tt.want {
			t.Errorf("FromCredential(%q, %q) = %+v, want %+v", tt.host, tt.path, got, tt.want)
		}
	}
}

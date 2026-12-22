package cmd

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/remote"
)

// fakeSSH は、手元の ssh の代わりに、呼ばれたことと引数を出して失敗するコマンド。
// 末尾の # は、git が後ろに足す引数を捨てる。
func fakeSSH(name string) string { return `echo "` + name + ` $*" >&2; false #` }

// commitTo は、push できるように、dir にコミットを 1 つ作る。
func commitTo(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "-c", "user.name=x", "-c", "user.email=x@example.com", "commit", "-q", "--allow-empty", "-m", "test")
}

// 手元の ssh で通るのは、フォージでない origin 自身への接続だけ。
func TestSSHGateAllowsOnlyNonForgeOrigin(t *testing.T) {
	writeRunConfig(t)
	const origin = "ssh://alice@backup.example:2222/srv/git/it's a repo!.git"
	repo := initRepo(t, origin)
	commitTo(t, repo)
	pushURLs := initRepo(t, "backup.example:/srv/git/fetch.git")
	commitTo(t, pushURLs)
	gitIn(t, pushURLs, "remote", "set-url", "--push", "origin", "push1.example:/srv/git/a.git")
	gitIn(t, pushURLs, "remote", "set-url", "--push", "--add", "origin", "push2.example:/srv/git/b.git")
	partial := initRepo(t, "backup.example:/srv/git/repo.git")
	gitIn(t, partial, "config", "remote.origin.promisor", "true")
	gitIn(t, partial, "config", "remote.origin.partialCloneFilter", "blob:none")
	forgeOrigin := initRepo(t, "git@git.example.com:owner/repo.git")
	otherOnly := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	gitIn(t, otherOnly, "remote", "add", "backup", "backup.example:/srv/git/repo.git")

	run := []string{"run", "koto", "--", "git"}
	flags := []string{"run", "--host", "code.ledyba.org", "--repo", "owner/repo", "koto", "--", "git"}
	tests := []struct {
		name string
		dir  string
		run  []string
		args []string
		want string // 手元の ssh に渡る接続先。空なら止まる
	}{
		{"origin の fetch", repo, run, []string{"fetch", "origin"}, "alice@backup.example"},
		{"origin の push", repo, run, []string{"push", "origin", "HEAD:refs/heads/x"}, "alice@backup.example"},
		{"origin と同じ URL", repo, run, []string{"ls-remote", origin}, "alice@backup.example"},
		{"--host と --repo は origin を変えない", repo, flags, []string{"ls-remote", "origin"}, "alice@backup.example"},
		{"git -C で指した先の origin", t.TempDir(), run, []string{"-C", repo, "ls-remote", "origin"}, "alice@backup.example"},
		{"pushurl への push", pushURLs, run, []string{"push", "origin", "HEAD:refs/heads/x"}, "push1.example"},
		{"2 つ目の pushurl", pushURLs, run, []string{"push", "push2.example:/srv/git/b.git", "HEAD:refs/heads/x"}, "push2.example"},
		{"pushurl のあるリポジトリの fetch", pushURLs, run, []string{"fetch", "origin"}, "backup.example"},
		{"partial clone", partial, run, []string{"ls-remote", "origin"}, "backup.example"},

		{"別のパス", repo, run, []string{"ls-remote", "ssh://alice@backup.example:2222/srv/git/other.git"}, ""},
		{"別のユーザー", repo, run, []string{"ls-remote", "ssh://bob@backup.example:2222/srv/git/it's a repo!.git"}, ""},
		{"別のポート", repo, run, []string{"ls-remote", "ssh://alice@backup.example/srv/git/it's a repo!.git"}, ""},
		{"別のホスト", repo, run, []string{"ls-remote", "ssh://alice@other.example:2222/srv/git/it's a repo!.git"}, ""},
		{"設定の無いフォージの origin", forgeOrigin, run, []string{"ls-remote", "origin"}, ""},
		{"設定の無いフォージの origin（--host と --repo）", forgeOrigin, flags, []string{"ls-remote", "origin"}, ""},
		{"origin でない remote", otherOnly, run, []string{"ls-remote", "backup"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := narikiri(t, tt.dir, []string{"GIT_SSH_COMMAND=" + fakeSSH("human-ssh")}, slices.Concat(tt.run, tt.args)...)
			if code == 0 {
				t.Fatalf("偽の ssh なのに成功した: %s", stderr)
			}
			if tt.want == "" {
				if strings.Contains(stderr, "human-ssh") || !strings.Contains(stderr, "ssh の接続を止めた") {
					t.Errorf("理由を出して止まっていない\n%s", stderr)
				}
			} else if !regexp.MustCompile(`human-ssh (-.* )?`+tt.want+` git-`).MatchString(stderr) || strings.Contains(stderr, "ssh の接続を止めた") {
				t.Errorf("手元の ssh で %s につないでいない\n%s", tt.want, stderr)
			}
		})
	}
}

// 手元の ssh がポートを受け付けない種類でも、止めるときは、git ではなく関門が理由を出す。
func TestSSHGateReasonWithSimpleVariant(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
	_, stderr := narikiri(t, repo, []string{"GIT_SSH_COMMAND=" + fakeSSH("human-ssh"), "GIT_SSH_VARIANT=simple"},
		"run", "koto", "--", "git", "ls-remote", "ssh://backup.example:2222/srv/git/repo.git")
	if strings.Contains(stderr, "human-ssh") || !strings.Contains(stderr, "ssh の接続を止めた") {
		t.Errorf("関門が理由を出して止まっていない\n%s", stderr)
	}
}

// owner/repo と読める形の origin は止まる。案内のとおりに <ホスト>:/<絶対パス> で書き直せば、手元の ssh で通る。
func TestSSHGateTwoLevelOrigin(t *testing.T) {
	writeRunConfig(t)
	for origin, want := range map[string]string{ // want は手元の ssh に渡る引数。空なら止まる
		"ssh://backup.example/srv/x":        "",
		"ssh://git@backup.example:2222/a/b": "",
		"backup.example:~/x.git":            "",
		"backup.example:srv/x":              "",

		"backup.example:/srv/x":            "backup.example git-upload-pack '/srv/x'",
		"backup.example:/home/alice/x.git": "backup.example git-upload-pack '/home/alice/x.git'",
		"git@backup.example:/x":            "git@backup.example git-upload-pack '/x'",
		"[backup.example:2222]:/srv/x":     "-p 2222 backup.example git-upload-pack '/srv/x'",
		"[git@backup.example:2222]:/srv/x": "-p 2222 git@backup.example git-upload-pack '/srv/x'",
	} {
		t.Run(origin, func(t *testing.T) {
			_, stderr := narikiri(t, initRepo(t, origin), []string{"GIT_SSH_COMMAND=" + fakeSSH("human-ssh")},
				"run", "koto", "--", "git", "ls-remote", "origin")
			if want == "" {
				if strings.Contains(stderr, "human-ssh") || !strings.Contains(stderr, "<ホスト>:/<絶対パス>") {
					t.Errorf("書き直し方を出して止まっていない\n%s", stderr)
				}
			} else if !strings.Contains(stderr, "human-ssh -o SendEnv=GIT_PROTOCOL "+want) {
				t.Errorf("%q で手元の ssh が呼ばれていない\n%s", want, stderr)
			}
		})
	}
}

// 設定のあるホストへは、git が ssh でつなごうとしても、人間の鍵で通さない。
func TestSSHGateStopsConfiguredHost(t *testing.T) {
	writeRunConfig(t)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Characters["ren"] = &config.Character{
		FallbackIdentity: config.Identity{Name: "ren", Email: "ren@example.com"},
		Forges: map[string]*config.Forge{"git.ren.example": {
			Kind: config.KindForgejo, Login: "ren", Email: "ren@example.com", Token: "pat-ren",
		}},
	}
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		origin    string
		gitconfig string // 利用者の設定
		push      bool
	}{
		{"https を ssh に戻す", "https://code.ledyba.org/owner/repo.git",
			"[url \"git@code.ledyba.org:\"]\n\tinsteadOf = https://code.ledyba.org/\n", false},
		{"narikiri の規則と同じ長さ", "ssh://git@code.ledyba.org/owner/repo.git",
			"[url \"ssh://git@code.ledyba.org:2222/\"]\n\tinsteadOf = ssh://git@code.ledyba.org/\n", false},
		{"narikiri の規則より長い", "ssh://git@code.ledyba.org/owner/repo.git",
			"[url \"ssh://git@code.ledyba.org:2222/owner/\"]\n\tinsteadOf = ssh://git@code.ledyba.org/owner/\n", false},
		{"pushInsteadOf", "https://code.ledyba.org/owner/repo.git",
			"[url \"ssh://git@code.ledyba.org:2222/\"]\n\tpushInsteadOf = https://code.ledyba.org/\n", true},
		{"フォージでない形の origin に書き換える", "x:y",
			"[url \"ssh://git@Code.Ledyba.Org.:2222/srv/git/\"]\n\tinsteadOf = x:\n", false},
		{"別のキャラクターだけが設定しているホスト", "git.ren.example:/srv/git/repo.git", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gitconfig := filepath.Join(t.TempDir(), "gitconfig")
			if err := os.WriteFile(gitconfig, []byte(tt.gitconfig), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
			repo := initRepo(t, tt.origin)
			commitTo(t, repo)
			args := []string{"ls-remote", "origin"}
			if tt.push {
				args = []string{"push", "origin", "HEAD:refs/heads/x"}
			}
			_, stderr := narikiri(t, repo, []string{"GIT_SSH_COMMAND=" + fakeSSH("human-ssh")}, slices.Concat([]string{"run", "koto", "--", "git"}, args)...)
			if strings.Contains(stderr, "human-ssh") || !strings.Contains(stderr, "ssh の接続を止めた") || !strings.Contains(stderr, `'^url\.'`) {
				t.Errorf("理由と直し方を出して止まっていない\n%s", stderr)
			}
		})
	}
}

// 通すときに使う ssh は、git と同じ順で選ぶ。種類も合わせる。
func TestSSHGateUsesUsersSSH(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "ssh://backup.example:2222/srv/git/repo.git")
	configured := initRepo(t, "ssh://backup.example:2222/srv/git/repo.git")
	gitIn(t, configured, "config", "core.sshCommand", fakeSSH("config"))
	variant := initRepo(t, "ssh://backup.example:2222/srv/git/repo.git")
	gitIn(t, variant, "config", "ssh.variant", "plink")

	plink := filepath.Join(t.TempDir(), "my tools", "plink")
	if err := os.Mkdir(filepath.Dir(plink), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plink, []byte("#!/bin/sh\necho \"plink-file $*\" >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	env, git := "GIT_SSH_COMMAND="+fakeSSH("env"), "GIT_SSH="+plink
	tests := []struct {
		name string
		dir  string
		env  []string
		opts []string
		want string
	}{
		{"GIT_SSH_COMMAND が最優先", configured, []string{env, git}, []string{"-c", "core.sshCommand=" + fakeSSH("option")}, "env -o SendEnv=GIT_PROTOCOL -p 2222 "},
		{"git -c core.sshCommand", configured, []string{git}, []string{"-c", "core.sshCommand=" + fakeSSH("option")}, "option -o SendEnv=GIT_PROTOCOL -p 2222 "},
		{"core.sshCommand", configured, []string{git}, nil, "config -o SendEnv=GIT_PROTOCOL -p 2222 "},
		{"空の GIT_SSH_COMMAND は無いのと同じ", configured, []string{"GIT_SSH_COMMAND="}, nil, "config -o SendEnv=GIT_PROTOCOL -p 2222 "},
		{"GIT_SSH", repo, []string{git}, nil, "plink-file -P 2222 "},
		{"引用付きの plink", repo, []string{`GIT_SSH_COMMAND="` + filepath.ToSlash(plink) + `" -x`}, nil, "plink-file -x -P 2222 "},
		{"GIT_SSH_VARIANT", repo, []string{env, "GIT_SSH_VARIANT=tortoiseplink"}, nil, "env -batch -P 2222 "},
		{"ssh.variant", variant, []string{env}, nil, "env -P 2222 "},
		{"GIT_SSH_VARIANT は ssh.variant より優先", variant, []string{env, "GIT_SSH_VARIANT=ssh"}, nil, "env -o SendEnv=GIT_PROTOCOL -p 2222 "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, stderr := narikiri(t, tt.dir, tt.env, slices.Concat([]string{"run", "koto", "--", "git"}, tt.opts, []string{"ls-remote", "origin"})...)
			if !strings.Contains(stderr, tt.want+"backup.example git-upload-pack '/srv/git/repo.git'") {
				t.Errorf("%q で呼ばれていない\n%s", tt.want, stderr)
			}
		})
	}
}

// 拾えないポート（submodule だけにあるもの）は止まり、示した直し方で HTTPS に行く。
func TestSSHGateSuggestionWorks(t *testing.T) {
	writeRunConfig(t)
	for name, url := range map[string]string{
		"ポート付き": "ssh://git@code.ledyba.org:2299/owner/sub.git",
		"scp 風": "alice@code.ledyba.org:owner/sub.git",
	} {
		t.Run(name, func(t *testing.T) {
			repo := initRepo(t, "https://code.ledyba.org/owner/repo.git")
			addSubmodule(t, repo, "sub", url)
			update := func(opts ...string) string {
				t.Helper()
				_, stderr := narikiri(t, repo, []string{"GIT_SSH_COMMAND=" + fakeSSH("human-ssh")},
					slices.Concat([]string{"run", "koto", "--", "git"}, opts, []string{"submodule", "update", "--init"})...)
				if strings.Contains(stderr, "human-ssh") {
					t.Errorf("手元の ssh が呼ばれた\n%s", stderr)
				}
				return stderr
			}

			stderr := update()
			m := regexp.MustCompile(`narikiri run koto -- git -c '([^']+)'`).FindStringSubmatch(stderr)
			if m == nil {
				t.Fatalf("直し方を出していない\n%s", stderr)
			}
			// つながりに行く手前で止めて、HTTPS を使おうとしたことを見る。
			if stderr := update("-c", m[1], "-c", "protocol.https.allow=never"); !strings.Contains(stderr, "transport 'https' not allowed") {
				t.Errorf("%s を渡しても HTTPS に行かない\n%s", m[1], stderr)
			}
		})
	}
}

// 判定できないときは、手元の ssh を呼ばずに止まる。
func TestSSHGateFailureStopsGit(t *testing.T) {
	writeRunConfig(t)
	repo := initRepo(t, "backup.example:/srv/git/repo.git")
	t.Chdir(repo)
	t.Setenv("GIT_SSH_COMMAND", fakeSSH("human-ssh"))
	t.Setenv(asNarikiri, "1")
	env, err := runEnv("koto", []string{"git", "fetch"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	const called = "human-ssh -o SendEnv=GIT_PROTOCOL backup.example"
	if out := failingGit(t, repo, env, "ls-remote", "origin"); !strings.Contains(out, called) {
		t.Fatalf("前提が崩れている。手元の ssh が呼ばれない: %s", out)
	}
	check := func(env map[string]string, want string) {
		t.Helper()
		// 起動できないときは、sh が GIT_SSH_COMMAND の中身も出す。呼ばれたかは、接続先が付いたかで見る。
		if out := failingGit(t, repo, env, "ls-remote", "origin"); strings.Contains(out, called) || !strings.Contains(out, want) {
			t.Errorf("%q を出して止まっていない: %s", want, out)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	missing := maps.Clone(env)
	missing["GIT_SSH_COMMAND"] = strings.Replace(env["GIT_SSH_COMMAND"], filepath.ToSlash(exe), "/no/such/narikiri", 1)
	check(missing, "/no/such/narikiri: ")

	if err := os.Remove(configPath); err != nil {
		t.Fatal(err)
	}
	check(env, "設定が無い")
}

// 入れ子でも、関門はそのつど origin を見て入れ直し、手元の ssh は最初の親のものに戻る。
func TestSSHGateNested(t *testing.T) {
	blockEnv := readmeBlockEnv(t) // カレントディレクトリを移す前に読む
	writeRunConfig(t)
	forgeRepo := initRepo(t, "ssh://git@code.ledyba.org:2222/owner/repo.git")
	backup := initRepo(t, "ssh://backup.example:2222/srv/git/repo.git")
	gitIn(t, backup, "config", "core.sshCommand", fakeSSH("config"))

	self := []string{os.Args[0], "--config", configPath, "run", "koto", "--"}
	nested := func(git ...string) []string {
		return slices.Concat([]string{"run", "koto", "--"}, self, []string{"git"}, git)
	}
	user := map[string]string{"GIT_SSH_COMMAND": fakeSSH("human-ssh"), "GIT_SSH_VARIANT": "plink"}
	stale := map[string]string{"NARIKIRI_SSH_COMMAND": fakeSSH("stale"), "NARIKIRI_SSH_VARIANT": "simple"}
	userOverStale := maps.Clone(stale)
	maps.Copy(userOverStale, user)

	tests := []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"利用者の GIT_SSH_COMMAND", user, nested("-C", backup, "ls-remote", "origin"), "human-ssh -P 2222 backup.example "},
		{"古い退避の値は使わない", userOverStale, nested("-C", backup, "ls-remote", "origin"), "human-ssh -P 2222 backup.example "},
		{"塞いだ環境", blockEnv, nested("-C", backup, "ls-remote", "origin"), "config -o SendEnv=GIT_PROTOCOL -p 2222 backup.example "},
		{"塞いだ環境（入れ子でない）", blockEnv, []string{"run", "koto", "--", "git", "-C", backup, "ls-remote", "origin"}, "config -o SendEnv=GIT_PROTOCOL -p 2222 backup.example "},
		{"内側の別の宛先は止まる", user, nested("ls-remote", "backup.example:/srv/git/repo.git"), "ssh の接続を止めた"},
		{"塞いだ環境でも、別の宛先は止まる", blockEnv, nested("ls-remote", "backup.example:/srv/git/repo.git"), "ssh の接続を止めた"},
		{"ssh の origin は、内側でも HTTPS", blockEnv,
			nested("-c", `alias.x=!echo "url=$(git ls-remote --get-url origin)" >&2`, "x"), "url=https://code.ledyba.org/owner/repo.git"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var env []string
			for k, v := range tt.env {
				env = append(env, k+"="+v)
			}
			_, stderr := narikiri(t, forgeRepo, env, tt.args...)
			if !strings.Contains(stderr, tt.want) || (!strings.Contains(tt.want, "human") && strings.Contains(stderr, "human")) || strings.Contains(stderr, "stale") {
				t.Errorf("出力に %q が無いか、使わない ssh が呼ばれた\n%s", tt.want, stderr)
			}
		})
	}
}

func TestParseSSHArgs(t *testing.T) {
	const command = "git-upload-pack '/srv/x'"
	tests := []struct {
		args       []string
		dest, port string // dest が空なら読めない
	}{
		{[]string{"host", command}, "host", ""},
		{[]string{"-o", "SendEnv=GIT_PROTOCOL", "-4", "-p", "2222", "git@host", command}, "git@host", "2222"},
		{[]string{"-oSendEnv=GIT_PROTOCOL", "-6", "host", command}, "host", ""},
		{[]string{"-batch", "-P", "2222", "host", command}, "host", "2222"},

		{[]string{"-o", "ProxyCommand=nc other 22", "host", command}, "", ""},
		{[]string{"-oProxyCommand=nc other 22", "host", command}, "", ""},
		{[]string{"-o", "HostName=other", "host", command}, "", ""},
		{[]string{"-J", "other", "host", command}, "", ""},
		{[]string{"-G", "host"}, "", ""},
		{[]string{"-p", "22", "-p", "2222", "host", command}, "", ""},
		{[]string{"--", "host", command}, "", ""},
		{[]string{"ssh://git@host:2222", command}, "", ""},
		{[]string{"host", command, "more"}, "", ""},
		{[]string{"host"}, "", ""},
		{[]string{"-p"}, "", ""},
		{nil, "", ""},
	}
	for _, tt := range tests {
		got, ok := parseSSHArgs(tt.args)
		if got.Dest != tt.dest || got.Port != tt.port || ok != (tt.dest != "") || (ok && got.command != command) {
			t.Errorf("parseSSHArgs(%q) = %+v, %t", tt.args, got, ok)
		}
	}
}

func TestSSHCallReaches(t *testing.T) {
	o := remote.SSHEndpoint{Dest: "git@host", Port: "22", Path: "/srv/it's!"}
	for command, want := range map[string]bool{
		`git-upload-pack '/srv/it'\''s'\!''`:      true,
		`sudo git-upload-pack '/srv/it'\''s'\!''`: true,
		`git-upload-pack '/srv/it'`:               false,
		`git-upload-pack '/x/srv/it'\''s'\!''`:    false,
		`git-lfs-authenticate /srv/it's! upload`:  false,
	} {
		if got := (sshCall{SSHEndpoint: remote.SSHEndpoint{Dest: "git@host", Port: "22"}, command: command}).reaches(o); got != want {
			t.Errorf("%s: reaches() = %t, want %t", command, got, want)
		}
	}
	if (sshCall{SSHEndpoint: remote.SSHEndpoint{Dest: "git@host"}, command: "x " + gitQuote(o.Path)}).reaches(o) {
		t.Error("ポートが違うのに一致とした")
	}
}

func TestSSHVariant(t *testing.T) {
	for command, want := range map[string]string{
		"ssh": "ssh", "ssh -i key": "ssh", "plink": "plink", "/usr/bin/plink -x": "plink", `C:\putty\PLINK.EXE`: "plink",
		`'C:\Program Files\PuTTY\plink.exe' -x`: "plink", `"C:/Program Files/TortoiseGit/bin/TortoisePlink.exe"`: "tortoiseplink",
		"/opt/plink/ssh": "ssh", "my-wrapper plink": "ssh", "'": "ssh",
	} {
		if got := sshVariant(command); got != want {
			t.Errorf("sshVariant(%q) = %q, want %q", command, got, want)
		}
	}
}

package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/outsider-science-lab/narikiri/internal/forge"
)

// 親の環境は、git の設定を 2 つの形で渡してくる。GIT_CONFIG_COUNT と番号付きの変数、それから、
// 親の git に渡した -c が入る GIT_CONFIG_PARAMETERS。git は後者を後に読む。
//
// どちらかが壊れていると、git はどこでも動かず、「リポジトリの外」と同じ終了コードを返す。
// 宛先を決める前に見ないと、宛先が無いと取り違える。

func brokenGitConfig(name, why string) error {
	return fmt.Errorf("親の環境の %[1]s が壊れている（%[2]s）。直すか、%[1]s を消してから実行する", name, why)
}

// parentGitConfigCount は、親の環境の GIT_CONFIG_COUNT で渡された設定の数を返す。壊れていればエラーにする。
func parentGitConfigCount() (int, error) {
	s := os.Getenv("GIT_CONFIG_COUNT")
	if s == "" {
		return 0, nil
	}
	broken := func(why string) error { return brokenGitConfig("GIT_CONFIG_COUNT", why) }
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, broken(strconv.Quote(s))
	}
	for i := range n {
		for _, prefix := range []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"} {
			// 空文字は正しい値（credential.helper のリセットなど）なので、有無だけを見る。
			name := prefix + strconv.Itoa(i)
			if _, ok := os.LookupEnv(name); !ok {
				return 0, broken(name + " が無い")
			}
		}
		name := "GIT_CONFIG_KEY_" + strconv.Itoa(i)
		if key := os.Getenv(name); !isGitConfigKey(key) {
			return 0, broken(fmt.Sprintf("%s の %q は設定の名前ではない", name, key))
		}
	}
	return n, nil
}

// checkParentGitParameters は、親の環境の GIT_CONFIG_PARAMETERS が壊れていればエラーにする。
func checkParentGitParameters() error {
	const name = "GIT_CONFIG_PARAMETERS"
	for rest := os.Getenv(name); rest != ""; {
		m := gitParameter.FindStringSubmatch(rest)
		if m == nil {
			return brokenGitConfig(name, "引用を読み取れない")
		}
		key := gitUnquoter.Replace(m[1][1 : len(m[1])-1])
		if m[2] == "" { // 'key=value' の形
			key, _, _ = strings.Cut(key, "=")
		}
		if !isGitConfigKey(key) {
			return brokenGitConfig(name, fmt.Sprintf("%q は設定の名前ではない", key))
		}
		rest = rest[len(m[0]):]
	}
	return nil
}

var (
	// gitParameter は、GIT_CONFIG_PARAMETERS の先頭の 1 件。'key=value' か、'key'='value' か、値の無い 'key'=。
	gitParameter = regexp.MustCompile(`^(` + gitQuoted + `)(=(?:` + gitQuoted + `)?)?(?:[ \t\r\n]+|$)`)
	// gitUnquoter は、外側の ' を除いた gitQuoted を元に戻す。
	gitUnquoter = strings.NewReplacer(`'\''`, "'", `'\!'`, "!")
)

// gitQuoted は、gitQuote で引用したもの。
const gitQuoted = `'[^']*'(?:\\['!]'[^']*')*`

// isGitConfigKey は、s を git が設定の名前（section.name か section.subsection.name）として読めるかを返す。
func isGitConfigKey(s string) bool {
	return gitConfigKey.MatchString(s)
}

// section が空でよいのは、subsection があるときだけ（git の do_parse_config_key と同じ）。
var gitConfigKey = regexp.MustCompile(`^(?:[A-Za-z0-9-]+|[A-Za-z0-9-]*\.[^\n]*)\.[A-Za-z][A-Za-z0-9-]*$`)

// putGitConfig は、親の n 個の設定の後ろに続く番号で、settings を env に入れる。
// git は同じ名前の設定を番号の順に読むので、credential.helper のリセットは親のヘルパーにも効く。
func putGitConfig(env map[string]string, n int, settings []forge.GitConfig) {
	for i, s := range settings {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(n+i)] = s.Key
		env["GIT_CONFIG_VALUE_"+strconv.Itoa(n+i)] = s.Value
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n + len(settings))
}

// putGitParameters は、親の環境に GIT_CONFIG_PARAMETERS があれば、その末尾にも settings を足す。
// GIT_CONFIG_COUNT より後に読まれるので、credential.helper のリセットが入っていると、narikiri のヘルパーまで消える。
// 親に無ければ作らない。
func putGitParameters(env map[string]string, settings []forge.GitConfig) {
	params := os.Getenv("GIT_CONFIG_PARAMETERS")
	if params == "" {
		return
	}
	for _, s := range settings {
		params += " " + gitQuote(s.Key+"="+s.Value)
	}
	env["GIT_CONFIG_PARAMETERS"] = params
}

// 利用者が親の環境に入れた GIT_SSH_COMMAND と GIT_SSH_VARIANT を、関門で上書きする前に控えておく変数。
const (
	savedSSHCommand = "NARIKIRI_SSH_COMMAND"
	savedSSHVariant = "NARIKIRI_SSH_VARIANT"
)

// parentSSH は、利用者が親の環境に入れた GIT_SSH_COMMAND と GIT_SSH_VARIANT を返す。無ければ空。
//
// いまの値が narikiri の入れたもの（README の「付け忘れを止める」か、外側の run の関門）なら、
// 控えてある値を使う。それ以外は、スクリプトが途中で入れ直したものも含めて、いまの値を使う。
func parentSSH() (command, variant string) {
	command = os.Getenv("GIT_SSH_COMMAND")
	if strings.HasPrefix(command, forge.BlockedSSHPrefix) || strings.HasPrefix(command, sshGatePrefix) {
		return os.Getenv(savedSSHCommand), os.Getenv(savedSSHVariant)
	}
	return command, os.Getenv("GIT_SSH_VARIANT")
}

// putSSHGate は、git の ssh を関門に通す環境変数を env に入れる。
// origins は通してよい origin の URL、gitOpts は origin を読んだリポジトリと設定を選ぶ git のオプション。
func putSSHGate(env map[string]string, name string, origins, gitOpts []string) error {
	command, variant := parentSSH()
	env[savedSSHCommand], env[savedSSHVariant] = command, variant

	if len(origins) == 0 {
		variant = "ssh" // 手元の ssh は呼ばないので、関門が読める引数で渡させる
	} else {
		command, variant = userSSH(command, variant, gitOpts)
	}
	gate, err := sshGateCommand(name, origins, command)
	if err != nil {
		return err
	}
	env["GIT_SSH_COMMAND"] = gate
	// 種類は、git が関門の名前から決めることはできないので、必ず入れる。
	env["GIT_SSH_VARIANT"] = variant
	return nil
}

// userSSH は、手元の ssh のコマンド（sh の断片）と種類を、git と同じ順で選ぶ。
// command と variant は、親の環境の GIT_SSH_COMMAND と GIT_SSH_VARIANT。
func userSSH(command, variant string, gitOpts []string) (string, string) {
	config := func(key string) string {
		out, _ := exec.Command("git", slices.Concat(gitOpts, []string{"config", "--get", key})...).Output()
		return strings.TrimRight(string(out), "\r\n")
	}
	if command == "" {
		command = config("core.sshCommand")
	}
	if command == "" {
		command = "ssh"
		if path := os.Getenv("GIT_SSH"); path != "" {
			command = shellQuote(path)
		}
	}
	if variant == "" || variant == "auto" {
		variant = config("ssh.variant")
	}
	if variant == "" || variant == "auto" {
		variant = sshVariant(command)
	}
	return command, variant
}

// sshVariant は、ssh のコマンドの名前から種類を決める。plink の仲間でなければ ssh と見なす。
func sshVariant(command string) string {
	var name string
	if q := command[:1]; q == "'" || q == `"` {
		name, _, _ = strings.Cut(command[1:], q)
	} else {
		name, _, _ = strings.Cut(command, " ")
	}
	name = strings.TrimSuffix(strings.ToLower(name[strings.LastIndexAny(name, `/\`)+1:]), ".exe")
	if name == "plink" || name == "tortoiseplink" {
		return name
	}
	return "ssh"
}

//go:build windows

package secretfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows には Unix のパーミッションビットが無い。os.Chmod は読み取り専用属性を
// on/off するだけで、実際のアクセス制御は NTFS の DACL（既定では親ディレクトリから
// 継承される）に従う。ここでは所有者・SYSTEM・Administrators だけを許可し、継承を
// 切った DACL を SDDL で組み、ファイル・ディレクトリの**作成と同時に**
// `CreateFile` / `CreateDirectory` へ渡す。作ってから後付けで締め直す方式だと、
// 緩いディレクトリでは作成直後の一瞬を他ユーザーが開いたハンドルが生き延びる
// （Windows はオープン時にアクセスを判定するため）が、作成時に渡せばその窓が無い。
//
// `icacls` の出力にある `Mandatory Label\...` は SACL 側で、ここで読むのは
// OWNER と DACL だけ。突き合わせるときは別物だと意識すること。

// fileSDDL は、SYSTEM・Administrators・所有者だけに FullControl を与え、
// 継承を切った（`D:P`）ファイル用 DACL の SDDL 文字列。
func fileSDDL(ownerSID string) string {
	return fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;%s)", ownerSID)
}

// dirSDDL は fileSDDL と同じ許可だが、`(OI)(CI)` を付けて中に作られる
// ファイル・ディレクトリにも継承させる。
func dirSDDL(ownerSID string) string {
	return fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;%s)", ownerSID)
}

// currentUserSID は、いま実行しているプロセスのユーザーの SID を返す。
func currentUserSID() (*windows.SID, error) {
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("現在のユーザーの SID が取れない: %w", err)
	}
	return tokenUser.User.Sid, nil
}

// securityAttributes は sddl から CreateFile / CreateDirectory に渡す
// SECURITY_ATTRIBUTES を組む。
func securityAttributes(sddl string) (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("DACL を組めない: %w", err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

// createTemp は dir の下に、所有者・SYSTEM・Administrators だけがアクセスできる
// 一時ファイルを作る。名前は os.CreateTemp と同様、衝突したら別名で取り直す。
func createTemp(dir string) (*os.File, error) {
	owner, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	sa, err := securityAttributes(fileSDDL(owner.String()))
	if err != nil {
		return nil, err
	}

	for i := 0; i < 10000; i++ {
		name := filepath.Join(dir, ".tmp-"+strconv.Itoa(os.Getpid())+"-"+strconv.Itoa(i))
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			p,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0, // 排他。他プロセスと共有しない
			sa,
			windows.CREATE_NEW,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			if errors.Is(err, windows.ERROR_FILE_EXISTS) {
				continue
			}
			return nil, &os.PathError{Op: "createtemp", Path: name, Err: err}
		}
		return os.NewFile(uintptr(h), name), nil
	}
	return nil, fmt.Errorf("%s: 一時ファイル名の衝突が続く", dir)
}

// createProtectedDir は path を、所有者・SYSTEM・Administrators だけがアクセスできる
// ディレクトリとして作る。中に後から作られるファイル・ディレクトリにも継承される。
func createProtectedDir(path string) error {
	owner, err := currentUserSID()
	if err != nil {
		return err
	}
	sa, err := securityAttributes(dirSDDL(owner.String()))
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(p, sa); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			// 直前の os.Stat と CreateDirectory の間に別プロセス／goroutine が
			// 先に作った。MkdirAll 冒頭の分岐と同じく「既にある要素には触れない」。
			return nil
		}
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// MkdirAll は path を、所有者だけがアクセスできる形で作る。途中の階層はあれば使い、
// 無ければ通常の os.MkdirAll で作る（narikiri が管理する場所とは限らないので、
// 保護するのは末尾の要素だけ）。既にある要素には一切触れない。
func MkdirAll(path string) error {
	fi, err := os.Stat(path)
	if err == nil {
		if !fi.IsDir() {
			return &os.PathError{Op: "mkdir", Path: path, Err: os.ErrExist}
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}

	parent := filepath.Dir(path)
	if parent != path {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	return createProtectedDir(path)
}

// allowedTrustees は、DACL に載っていてよい principal（所有者・SYSTEM・Administrators）。
// 管理者昇格で作ったファイルの所有者は BUILTIN\Administrators になるので、
// 「所有者＝自分」だけでは判定しない。
func allowedTrustees() ([]*windows.SID, error) {
	self, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, fmt.Errorf("SYSTEM の SID が組めない: %w", err)
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, fmt.Errorf("Administrators の SID が組めない: %w", err)
	}
	return []*windows.SID{self, system, admins}, nil
}

func containsSID(sids []*windows.SID, sid *windows.SID) bool {
	for _, s := range sids {
		if s.Equals(sid) {
			return true
		}
	}
	return false
}

// describeSID は SID をエラーメッセージ向けに人間可読な形にする。
// アカウント名が引けなければ SID の文字列表現だけを返す
// （app container の capability SID など、正規のアカウントに対応しないものがある）。
func describeSID(sid *windows.SID) string {
	name := make([]uint16, 256)
	nameLen := uint32(len(name))
	domain := make([]uint16, 256)
	domainLen := uint32(len(domain))
	var use uint32
	if err := windows.LookupAccountSid(nil, sid, &name[0], &nameLen, &domain[0], &domainLen, &use); err == nil {
		d := windows.UTF16ToString(domain)
		n := windows.UTF16ToString(name)
		if d != "" {
			return fmt.Sprintf("%s\\%s (%s)", d, n, sid.String())
		}
		return fmt.Sprintf("%s (%s)", n, sid.String())
	}
	return sid.String()
}

// x/sys/windows に無い ACE の型。値は MS-DTYP の ACE_HEADER による。
const (
	systemAuditACEType                = 0x02
	accessAllowedObjectACEType        = 0x05
	accessDeniedObjectACEType         = 0x06
	systemAuditObjectACEType          = 0x07
	accessAllowedCallbackACEType      = 0x09
	accessDeniedCallbackACEType       = 0x0A
	accessDeniedCallbackObjectACEType = 0x0C
	systemAuditCallbackACEType        = 0x0D
	systemAuditCallbackObjectACEType  = 0x0F
)

// Check は path の所有者・DACL を検査し、所有者・SYSTEM・Administrators 以外が
// 触れる状態なら直し方を添えてエラーにする。OpenSSH の秘密鍵検査に倣い、
// 読み取りだけを許す ACE も通さない（config.yaml は秘密鍵と同格）。
// ファイルに inherit-only（`(IO)`）の ACE が載っているのは異常なので、これも
// 除外しない。
//
// 許可し得るのに解釈しない型の ACE（object 系の許可や未知の型）があれば、安全かどうかを
// 判断できないので、これもエラーにする。
//
// GetNamedSecurityInfo 自体が失敗した場合（非 NTFS ボリュームなど）も、
// 区別せずそのままエラーを返す。
func Check(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%s の ACL を読めない: %w", path, err)
	}
	allowed, err := allowedTrustees()
	if err != nil {
		return err
	}

	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("%s の所有者を読めない: %w", path, err)
	}
	if !containsSID(allowed, owner) {
		// 所有者は DACL を書き換える権限（WRITE_DAC）を常に持つので、DACL だけ
		// 締め直しても所有者はいつでも付け直せる。直すには所有者の変更が要るが、
		// 非昇格ユーザーはそれもできない（icacls /setowner は 1307 で失敗する）。
		// この設定はすでに他人の管理下にあった可能性があるので、パーミッションを
		// 直す案内ではなく、秘密の失効を案内する。
		return fmt.Errorf(
			"%s の所有者が %s になっている（自分でも SYSTEM でも Administrators でもない）。"+
				"パーミッションを直しても直らない。この設定はすでに他人の管理下にあった"+
				"可能性があるので、中の token と秘密鍵を失効させ、"+
				"`narikiri setup` で作り直す",
			path, describeSID(owner))
	}

	// 第2戻り値は「DACL が既定値か」（defaulted）で、「有るか」ではない。
	// 有無は dacl == nil で見る。
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("%s の DACL を読めない: %w", path, err)
	}
	if dacl == nil {
		return insecureError(path, false, "所有者以外から触れる（DACL が無く、誰でもアクセスできる）")
	}
	// 見つかった許可対象外の trustee は、途中で止めず全部集めてエラーに載せる。
	// 継承された ACE（INHERITED_ACE）が混じっていたら、ファイルだけ直しても
	// 親ディレクトリの DACL がそのままなので、次に config.yaml が作り直された
	// ときに戻ることも案内する。
	var reasons []string
	var unknownTypes []string
	var inherited bool
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("%s の ACE を読めない: %w", path, err)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE, accessAllowedCallbackACEType:
			// callback 系（条件付き ACE）は、SID の後ろに条件式が付くほかは通常の許可と
			// 同じ並び。条件は評価せず、成り立ち得るものとして扱う。
		case windows.ACCESS_DENIED_ACE_TYPE, accessDeniedObjectACEType,
			accessDeniedCallbackACEType, accessDeniedCallbackObjectACEType,
			systemAuditACEType, systemAuditObjectACEType,
			systemAuditCallbackACEType, systemAuditCallbackObjectACEType:
			// 拒否と監査は、アクセスを許さない。
			continue
		default:
			// object 系の許可は SID の前に可変長の GUID が入るので、SidStart では読めない。
			// ファイルに載るのは異常なので、解釈せずに未知の型と同じく止める。
			if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
				inherited = true
			}
			if aceType := fmt.Sprintf("0x%02x", ace.Header.AceType); !slices.Contains(unknownTypes, aceType) {
				unknownTypes = append(unknownTypes, aceType)
			}
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if containsSID(allowed, sid) {
			continue
		}
		// 同じ trustee に明示的な ACE と継承された ACE の両方があると、明示のほうが
		// 先に並ぶ。継承かどうかは、重複を飛ばす前に見る。
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			inherited = true
		}
		reason := describeSID(sid)
		if ace.Header.AceType == accessAllowedCallbackACEType {
			reason += "（条件付き）"
		}
		if !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	var unknown string
	if len(unknownTypes) > 0 {
		unknown = fmt.Sprintf("解釈できない型の ACE がある: %s", strings.Join(unknownTypes, ", "))
	}
	if len(reasons) > 0 {
		problem := fmt.Sprintf("所有者以外から触れる（%s に許可 ACE がある）", strings.Join(reasons, ", "))
		if unknown != "" {
			problem += "。" + unknown
		}
		return insecureError(path, inherited, problem)
	}
	if unknown != "" {
		return insecureError(path, inherited, fmt.Sprintf("所有者以外から触れないと確かめられない（%s）", unknown))
	}
	return nil
}

// insecureError は Check の失敗を、直し方（icacls コマンド）を添えて返す。
// problem は、path の何が問題か（「所有者以外から触れる（…）」など）。
// コマンドはアカウント名ではなく SID リテラルで出す（%USERNAME% は pwsh では
// 展開されず、グループ名はロケール依存のため）。/grant:r の対象は所有者ではなく
// 現在のユーザー（self）にする。owner をそのまま使うと、所有者が
// BUILTIN\Administrators や SYSTEM のとき（管理者昇格で作った場合など）は
// 非昇格の現在のユーザーに ACE が1つも残らず、案内どおり直した瞬間に自分の
// config を読めなくなる。正常系（owner == self）では self にしても結果は同じ。
// /inheritance:r は継承された ACE しか消さず、/grant:r は列挙した trustee 自身の
// 権限しか置き換えないので、明示的に付いた ACE は先に /reset で消す。/remove:g で
// 個別に外す形にはしない。削除されたユーザーのものなど、アカウントに対応付けられない
// SID を渡すと、icacls が 1332（ERROR_NONE_MAPPED）で何も直さずに失敗するため
// （https://code.ledyba.org/outsider-science-lab/narikiri/pulls/52）。
// /reset はほかの指定と併用できないので、コマンドは 2 行に分かれる。1 行目の直後は
// 親から継承した ACL だけになるので、親のほうが緩ければ 2 行目までの間は許可が広がり、
// 所有者が自分でなく、継承でも自分に権限が付かなければ、2 行目が拒否されうる。
// inherited は、許可対象外か解釈できない ACE の中に継承された ACE が含まれていたか。含まれていれば、
// ファイルだけ直しても次の同期（git pull など）で緩さが戻るので、親ディレクトリを
// 直すコマンドも併せて案内する。ディレクトリの DACL を変えると、中のファイルが継承
// している ACE も変わる（1 行目の直後は、さらに上のディレクトリの緩さも伝わりうる）。
// ファイルを先に直して継承を切っておけば、その影響を受けない。
func insecureError(path string, inherited bool, problem string) error {
	self, err := currentUserSID()
	if err != nil {
		return fmt.Errorf("%s が%s。直し方を組めない: %w", path, problem, err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return fmt.Errorf("%s が%s。直し方を組めない: %w", path, problem, err)
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("%s が%s。直し方を組めない: %w", path, problem, err)
	}
	// perm は、付ける権限。ディレクトリでは継承の指定も含める。
	fixCommands := func(target, perm string) string {
		return fmt.Sprintf("icacls \"%[1]s\" /reset\n"+
			"icacls \"%[1]s\" /inheritance:r /grant:r \"*%[3]s:%[2]s\" \"*%[4]s:%[2]s\" \"*%[5]s:%[2]s\"",
			target, perm, system, admins, self)
	}
	msg := fmt.Sprintf("%s が%s。次の 2 行を続けて実行して直す（1 行目だけで止めると、かえって緩くなることがある）:\n%s",
		path, problem, fixCommands(path, "(F)"))
	if inherited {
		// (OI)(CI) で、中に作られるファイルへの継承を続けさせる。
		msg += "\nこれは親ディレクトリから継承された ACE なので、ディレクトリ側も締めないと" +
			"次に config.yaml が作り直されたとき（git pull など）に戻る。" +
			"続けて次の 2 行も同じように実行する:\n" +
			fixCommands(filepath.Dir(path), "(OI)(CI)(F)")
	}
	return errors.New(msg)
}

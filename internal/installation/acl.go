package installation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/user/anyconnect-split/internal/config"
)

// RestrictDirectory 把目录的 DACL 收紧到 SYSTEM、Administrators 和当前用户，
// 并设置为受保护（不再继承父目录的 ACE）。
//
// 背景（A2）：程序如果装在 Program Files 之外，data 目录默认继承父目录权限，
// 任何普通进程都能往 data/dashboard-commands 里丢命令 JSON，驱动一个以管理员
// 身份运行的进程。这里先把目录本身收紧；命名管道 IPC 是后续步骤。
func RestrictDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	sids, err := AllowedDirectorySIDs()
	if err != nil {
		return err
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(sids))
	for _, sid := range sids {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return fmt.Errorf("build directory ACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("set directory ACL on %s: %w", path, err)
	}
	return nil
}

// usersSIDString 是 BUILTIN\Users。
const usersSIDString = "S-1-5-32-545"

// InstallDirNeedsRestriction 判断安装目录是否在 Program Files 之外。
// Program Files 本身已经只允许管理员写入，不需要也不应该改动它的 ACL。
func InstallDirNeedsRestriction(installDir string, programFilesRoots []string) bool {
	abs, err := filepath.Abs(installDir)
	if err != nil {
		return true
	}
	for _, root := range programFilesRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(rootAbs, abs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		return false
	}
	return true
}

// ProgramFilesRoots 返回本机的 Program Files 目录。以 Known Folder 为准：环境
// 变量缺失时，装在 Program Files 里的目录会被误判成“需要收紧权限”。
func ProgramFilesRoots() []string {
	return config.ProgramFilesDirs()
}

// RestrictInstallDirectory 把安装目录（Program Files 之外时）收紧为：
// SYSTEM、Administrators 完全控制，Users 只读和执行；不再继承父目录权限，
// 目录所有者改为 Administrators（否则原所有者可以凭 WRITE_DAC 改回去）。
//
// 背景（SEC1/T2-11）：开机自启以最高权限运行安装目录里的 exe，配置文件里的
// 工具路径也会以管理员身份执行。目录如果普通用户可写，任何程序都能替换 exe
// 或改配置来提权。主程序以管理员身份运行，写日志和配置不受影响。
func RestrictInstallDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return fmt.Errorf("resolve SYSTEM SID: %w", err)
	}
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("resolve Administrators SID: %w", err)
	}
	usersSID, err := windows.StringToSid(usersSIDString)
	if err != nil {
		return fmt.Errorf("resolve Users SID: %w", err)
	}
	grant := func(sid *windows.SID, mask windows.ACCESS_MASK) windows.EXPLICIT_ACCESS {
		return windows.EXPLICIT_ACCESS{
			AccessPermissions: mask,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		}
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		grant(systemSID, windows.GENERIC_ALL),
		grant(adminSID, windows.GENERIC_ALL),
		grant(usersSID, windows.GENERIC_READ|windows.GENERIC_EXECUTE),
	}, nil)
	if err != nil {
		return fmt.Errorf("build install directory ACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		adminSID, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("set install directory ACL on %s: %w", path, err)
	}
	return nil
}

// AllowedDirectorySIDs 返回允许访问运行数据目录的身份：SYSTEM、Administrators、
// 当前用户。升级或换管理员账号时仍然可用，普通用户/Everyone 一律不在其中。
// 命名管道等其它需要同一套访问控制的对象复用它。
func AllowedDirectorySIDs() ([]*windows.SID, error) {
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, fmt.Errorf("resolve SYSTEM SID: %w", err)
	}
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, fmt.Errorf("resolve Administrators SID: %w", err)
	}
	userSID, err := CurrentUserSID()
	if err != nil {
		return nil, err
	}
	return []*windows.SID{systemSID, adminSID, userSID}, nil
}

// CurrentUserSID 返回当前进程令牌的用户 SID。
func CurrentUserSID() (*windows.SID, error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return nil, fmt.Errorf("open process token: %w", err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("read token user: %w", err)
	}
	return user.User.Sid, nil
}

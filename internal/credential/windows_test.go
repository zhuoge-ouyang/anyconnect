package credential

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// 使用独立的 target 名称，绝不碰程序真实保存的凭据；测试结束一定删除。
func testTarget() string {
	return fmt.Sprintf("AnyConnectSplitTunnel-unittest-%d-%d", os.Getpid(), time.Now().UnixNano())
}

func TestWriteReadOverwriteDeleteRoundTrip(t *testing.T) {
	target := testTarget()
	t.Cleanup(func() { _ = Delete(target) })

	if err := Write(target, "测试用户", "first-秘密-密码"); err != nil {
		if errors.Is(err, windows.ERROR_NO_SUCH_LOGON_SESSION) {
			t.Skip("Credential Manager unavailable in this logon session")
		}
		t.Fatal(err)
	}
	user, pass, err := Read(target)
	if err != nil || user != "测试用户" || pass != "first-秘密-密码" {
		t.Fatalf("Read() = %q, %q, %v", user, pass, err)
	}

	if err := Write(target, "other", "second"); err != nil {
		t.Fatal(err)
	}
	user, pass, err = Read(target)
	if err != nil || user != "other" || pass != "second" {
		t.Fatalf("overwrite Read() = %q, %q, %v", user, pass, err)
	}

	if err := Delete(target); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Read(target); err == nil {
		t.Fatal("Read succeeded after Delete")
	}
	if err := Delete(target); err == nil {
		t.Fatal("deleting a missing credential must report an error")
	}
}

func TestWriteRejectsEmptyPassword(t *testing.T) {
	target := testTarget()
	t.Cleanup(func() { _ = Delete(target) })
	if err := Write(target, "user", ""); err == nil {
		t.Fatal("empty password accepted")
	}
	if _, _, err := Read(target); err == nil {
		t.Fatal("rejected write still created a credential")
	}
}

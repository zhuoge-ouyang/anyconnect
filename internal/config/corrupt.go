package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// BackupCorruptConfig 把无法解析的配置文件原样复制为
// <name>.corrupt-<时间>，返回备份路径。备份是新文件（O_EXCL），不会覆盖
// 之前的备份；写完后回读校验，确保内容和原文件逐字节一致。
func BackupCorruptConfig(path string, now time.Time) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read corrupt config: %w", err)
	}
	base := path + ".corrupt-" + now.Format("20060102-150405")
	for i := 0; i < 100; i++ {
		target := base
		if i > 0 {
			target = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create config backup: %w", err)
		}
		_, writeErr := f.Write(data)
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr == nil {
			writeErr = syncErr
		}
		if writeErr == nil {
			writeErr = closeErr
		}
		if writeErr == nil {
			if copied, err := os.ReadFile(target); err != nil || string(copied) != string(data) {
				writeErr = fmt.Errorf("verify config backup %s failed", filepath.Base(target))
			}
		}
		if writeErr != nil {
			_ = os.Remove(target)
			return "", fmt.Errorf("write config backup: %w", writeErr)
		}
		return target, nil
	}
	return "", fmt.Errorf("too many config backups for %s", filepath.Base(path))
}

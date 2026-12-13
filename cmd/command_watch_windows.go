package main

import (
	"context"
	"log"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// 先监听再扫描，避免启动时或处理上一批命令时错过原子重命名。
// 每十秒重新挂接目录并补扫一次，同时覆盖目录被替换的情形。
func watchCommandFiles(ctx context.Context, dir string, consume func() error) {
	for ctx.Err() == nil {
		err := watchCommandDirectory(ctx, dir, consume)
		if err == nil {
			continue
		}
		log.Printf("Dashboard directory notifications unavailable: %v", err)
		// 目录暂不可监听时保持原有文件命令处理频率。
		retry := time.Now().Add(time.Minute)
		for ctx.Err() == nil && time.Now().Before(retry) {
			if err := consume(); err != nil {
				log.Printf("Dashboard command processing failed: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
}

func watchCommandDirectory(ctx context.Context, dir string, consume func() error) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	handle, err := windows.FindFirstChangeNotification(dir, false, windows.FILE_NOTIFY_CHANGE_FILE_NAME)
	if err != nil {
		return err
	}
	defer windows.FindCloseChangeNotification(handle)
	rearm := time.Now().Add(10 * time.Second)
	needScan := true
	for ctx.Err() == nil && time.Now().Before(rearm) {
		if needScan {
			err := consume()
			needScan = err != nil
			if err != nil {
				log.Printf("Dashboard command processing will retry: %v", err)
			}
		}
		status, err := windows.WaitForSingleObject(handle, 500)
		if err != nil {
			return err
		}
		if status == windows.WAIT_OBJECT_0 {
			if err := windows.FindNextChangeNotification(handle); err != nil {
				return err
			}
			// 合并同一批创建、改名、删除事件，避免在重命名句柄释放前读取。
			time.Sleep(10 * time.Millisecond)
			needScan = true
		}
	}
	return nil
}

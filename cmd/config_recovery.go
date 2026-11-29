package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/user/anyconnect-split/internal/config"
)

// configLoadRecovery 决定配置加载失败后怎么办（R12/T1-11）。
//
// 主程序随后一定会调用 Save（自启状态、vpncli 路径对账等），所以在用默认
// 配置继续之前，必须先把原文件备份下来；备份不成功就不能继续，否则用户的
// 节点和白名单会被默认值覆盖。返回给用户看的提示和是否必须退出。
func configLoadRecovery(loadErr error, path string, now time.Time, backup func(string, time.Time) (string, error)) (message string, mustExit bool) {
	backupPath, err := backup(path, now)
	if err != nil {
		return fmt.Sprintf("无法读取配置文件，并且备份失败，为避免覆盖你的节点和白名单，程序将退出。\n\n配置文件：%s\n读取错误：%v\n备份错误：%v", path, loadErr, err), true
	}
	if errors.Is(loadErr, config.ErrConfigCorrupt) {
		return fmt.Sprintf("配置文件格式损坏，已原样备份到：\n%s\n\n当前使用默认配置运行。修复备份文件后，可将其改回 config.yaml 并重启程序。\n\n解析错误：%v", backupPath, loadErr), false
	}
	return fmt.Sprintf("无法读取配置文件，已备份到：\n%s\n\n当前使用默认配置运行。\n\n读取错误：%v", backupPath, loadErr), false
}

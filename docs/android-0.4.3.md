# 分流守卫 Android 0.4.3

版本代码 26，支持 Android 10 及以上 ARM64 设备。沿用旧版 Android 调试签名以便覆盖安装。使用 [GitHub 发布页](https://github.com/zhuoge-ouyang/anyconnect/releases/tag/android-v0.4.3) 的 APK 和同名校验文件。

## 怎样判断其他应用有没有走 VPN

先在同一个浏览器里确认断开时的网络情况。连接后打开「设置 → 连接诊断」，检查 Android VPN 接口、DNS、路由数量和当前模式。同一个网址分别用 Android 应用和手机原生浏览器访问，并对照连接页的隧道收发量。不要分享账户、完整日志或网络地址。

- 国内直连只捕获白名单解析到的 IP 和配置的网段。子域名、不同 CDN 地址和应用内 DNS 都可能改变匹配结果。Windows 的域名后缀规则与 Android 的 IP 路由覆盖范围不同。
- VPN 优先让未命中直连名单的目标走 VPN。移除 Claude 专用项不会阻止其在该模式下使用默认 VPN。自定义规则会保留，升级后应单独检查。
- 在鸿蒙等系统的 Android 兼容环境里，请查看宿主系统的 VPN 状态。若仅容器内有效，检查该环境对宿主流量的支持。APK 使用 [Android VpnService](https://developer.android.com/reference/android/net/VpnService)，没有集成[鸿蒙原生 VPN 扩展](https://developer.huawei.com/consumer/cn/doc/HarmonyOS-Guides/net-vpnextension/)。
- 如果两边都失败，先核对目标域名及模式。域名解析失败、站点连不上和隧道收发为零要分别记录。两种模式都依赖服务端提供的可达 DNS。

## 连接流程

沿用 [0.4.2 的原生隧道和证书校验](android-0.4.2.md)。拒绝通知后仍需经过 Android VPN 授权。首次域名解析依旧要求整批成功，某条耗尽重试后取消其余待处理查询。连接后刷新保留部分成功结果及原有重试期限。

静态配置与域名分流在发布已连接前，均检查当前应用的活动网络、VPN 地址、接口、隧道 DNS 和计划内的单播路由。换表时保留旧接口，等待新接口登记，最长 15 秒。若系统仅返回底层网络或旧接口，则报告失败。该检查无法证明任意其他应用访问外网成功。Android 13 及以上的直连排除不得覆盖更宽或相同的专用隧道前缀。

## 复测

在仓库根目录运行以下命令，设备测试仅在隔离模拟器执行。

```powershell
.\android\gradlew.bat -p .\android :app:testDebugUnitTest :app:testReleaseUnitTest :app:lintDebug :app:assembleDebug :app:assembleDebugAndroidTest :app:assembleRelease
```

在隔离设备上验证旧版覆盖安装、拒绝通知、取消 VPN 授权、再次申请和连接诊断。使用已获授权的测试节点分别验证两种模式，确认引导接口切换、路由刷新和另一个应用的实际请求。覆盖 Android 10–12 的补集路由和 13 及以上的排除路由，并单独记录兼容环境及宿主系统的结果。

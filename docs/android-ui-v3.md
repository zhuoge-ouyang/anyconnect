# Android 原生界面 v3

> 连接诊断与分流更新见 [Android 0.4.3](android-0.4.3.md)。之后的性能、断连、死结修复与服务器身份核对见 [android-0.4.2.md](android-0.4.2.md)；本文只描述 v3 界面本身。

版本 `0.4.0-ui-v3`，versionCode `23`。基于用户选定的第 3 版设计，使用项目现有 Android 原生 View 实现，无新增 UI 框架或第三方依赖。

界面入口为「连接、分流规则、设置」。连接页保留暖白、深绿、青色与小幅森林石桥插画；白名单、智能选线、维护与帮助移至其他页面。

## 实现范围

- 原有 OpenConnect 连接、断开、VPN 授权、智能选线、推荐倒计时与恢复常用线路继续由 `MainActivity` 和既有服务实现。
- `GuardianUi` 负责原生布局、线路及模式确认、账户草稿、规则搜索/输入校验/添加/删除、网站组预览和维护入口。
- 所选线路/模式与活动连接状态分别保存，避免旧状态覆盖下一次连接的选择。规则页编辑另一种模式的规则不会改变当前连接模式。
- 网速来自原有 OpenConnect 累计 VPN 字节数的差值，图表去重、只记录实测样本，断开归零。不含直连流量。
- 六组网站关联域名与当前桌面目录一致；内置规则只读，新增规则及分组明确提示重连生效。
- 诊断读取本机系统网络快照；日志为本次界面收到的状态事件，不是完整持久化引擎日志。
- “IP 数据库”入口已在 0.4.1 移除：它只下载国家 IP 段，从不参与路由（桌面端已于 2026-11-06 删除同类功能）。
- 充值说明及微信二维码复用现有桌面/安卓素材。安卓后台运行入口说明前台通知、电池与系统始终开启 VPN，不提供虚构的 Windows 自启动开关。

## 验证与安装

构建与最小检查：

```powershell
& .\android\gradlew.bat -p .\android :app:testDebugUnitTest :app:lintDebug :app:assembleDebug :app:assembleDebugAndroidTest --console=plain
```

原生测试须使用本任务新建的隔离模拟器，不能对已有账号、连接或智能选线事务的设备运行状态注入测试：

```powershell
$env:ANDROID_SERIAL = '你的隔离模拟器序列号'
& .\android\gradlew.bat -p .\android :app:connectedDebugAndroidTest '-Pandroid.testInstrumentationRunnerArguments.isolatedUiDevice=true' --console=plain
```

原生测试覆盖 JNI 加载、三页导航、登录校验及取消、线路/模式确认、规则添加/删除、实测速率显示与断开清空，以及旧状态不能覆盖已选模式。测试使用模拟连接状态，不登录真实账号。

安装包在 `dist/android-v3-0.4.0/AnyConnect-Mobile-0.4.0-v3.apk`，另有 SHA-256 校验文件。保持既有 debug 证书，未创建新签名密钥，未覆盖旧 `dist/AnyConnect-Mobile.apk`。同包名、同签名且版本较低的安装可覆盖升级；不同签名不能覆盖。本包不是 Google Play 正式 release 签名产物。

## 仍需真机确认

有效账号登录、系统 VPN 授权、真实上下行流量、智能选线期间的网络恢复、DNS 动态刷新和后台驻留均需手机与实际网络验证。模拟状态测试只验证 UI 绑定，不能证明网络出口。

验收记录、原生页面截图和测试 XML 位于 `dist/android-v3-0.4.0/`，具体结果见同目录 `QA.md`。

保留既有后端限制：Android 域名路由按具体主机的解析地址工作，不能承诺桌面 sing-box 的所有子域/CDN 后缀覆盖；域名解析路径要求 Android 10/API 29（0.4.1 起 minSdk 已改为 29）。v3 界面这一轮没有改动认证、权限、路由安装或自动恢复核心逻辑。

# Design QA · Android direction 3

final result: passed

日期：2026-09-30。验收范围为本地交互原型，不包含 APK、真实 VPN、认证、系统权限与性能。

## Source and capture

- Source visual truth: `evidence/selected-direction-3.png`，853 × 1844 px，无设备外壳和系统栏。
- Source normalization: `evidence/reference-normalized.png`，保持原图比例缩小至 427 × 923 px，未拉伸。
- Implementation: `http://127.0.0.1:4183/`，Codex 内置浏览器；Pixel 10 屏幕 DOM 尺寸核验为 427 × 952 CSS px，devicePixelRatio=1，设备未缩放。
- Implementation screenshot: `evidence/home-final.png`，427 × 952 px。由 700 × 1200 浏览器截图 `home-final-full.png` 按已读取的屏幕矩形 x=137,y=124,w=427,h=952 裁切。
- State: 已连接、深圳、国内直连；1.53 MB/s 与 283 KB/s 为示例。
- Native chrome exception: 保留模板的状态栏、摄像头和 48px 安卓导航区域，实际 app viewport 为 427 × 904。源图无系统栏，因此不将系统栏导致的顶端留白与底部高度差异视为 app 视觉偏差。
- Full-view comparison: `evidence/comparison-before.png`、`evidence/comparison-final.png`，每张同时包含原图与实际浏览器截图。
- Focused comparison: `evidence/focus-status.png` 和 `evidence/focus-traffic.png`，分别检查状态字、品牌插画、数字层级与双图表。
- Three main screens: `evidence/three-screens.png`；单独证据为 `rules.png`、`settings.png`。

## Findings and comparison history

1. [P2, fixed] 首轮状态圆点过小，状态标题偏弱。
   - Evidence: `comparison-before.png`，圆点明显小于参考。
   - Fix: 主标题由 43px 调整为 47px；调整库图标自身盒模型以得到接近参考的可见圆点面积。
   - Recheck: `comparison-final.png`、`focus-status.png`。信息层级与目标一致，未挤压插画。

2. [P2, fixed] 393 × 852 的窄屏初始布局中，连接模式控件被底部导航部分遮挡。
   - Evidence: `narrow-full.png`。
   - Fix: 仅 app 自有组件按设备宽度收紧英雄区域、线路行、网速区和段间距，保留运行框架与底部导航。
   - Recheck: `narrow-after-full.png`、`narrow-comparison.png`。模式区域底边 906.06，导航顶边 916，全部控件与说明可见；main clientWidth 与 scrollWidth 均为 393，无横向溢出。

3. [P2, fixed] 二级页返回原本只跳到固定主页面，且删除后可能残留“重复规则”提示。
   - Fix: 原型内保留页面返回路径；删除时清除过时的输入提示，提交规则时同步收起键盘。
   - Recheck: 诊断 → 日志 → 返回仍为诊断，再返回到设置。规则输入后保存可恢复底部导航，支持继续添加。

4. Automation artifact, not app defect: 初期 Playwright 定位点击会滚动外层隐藏容器，导致整个设备画面位移。改用内置浏览器 AX/实际触点操作后，device-screen scrollTop=0，开关弹层和输入流程正常。未修改受保护运行框架或绕过其完整性检查。

## Required fidelity surfaces

- Fonts / typography: 使用本机 Microsoft YaHei UI / Microsoft YaHei 中文无衬线，主状态 47px、品牌 27px、网速 43px，次级文字 13–15px。与源图的中文粗体层级相符；无标题换行和数字单位碰撞。实际字形与生成图非像素相同，属于 P3 细节。
- Spacing / layout: 保留左侧连接状态、右侧小幅石桥、整行线路选择、青色主按钮、全宽浅绿网速和双列曲线、模式行与三入口导航。24px 页面边距。窄屏适配已修复，列表可滚动，固定导航不随列表移动。
- Colors / tokens: 暖白、深绿、青色、浅绿与桌面及所选图保持一致。主按钮、选中状态、错误状态清楚区分。源图微弱纸质纹理及按钮渐变未作为功能层必要效果重建，列为 P3。
- Images: 复用现有品牌图标、二维码；水彩石桥为基于选中图的独立 Image Gen 透明素材，1155 × 1362 px，实际插槽 130 × 150。所有首页图片已检查加载成功，无占位图或手写图形替代。图表由明确标注的 60 点示例数据绘制，可响应断开状态，不是截图冒充控件。
- Copy / content: 模式名称与电脑端一致；两种模式的去向文案分别解释。白名单、登录、智能选线、诊断、日志、更新、帮助入口齐全。虚拟流量和网络状态明确标记；不将 Windows 启动方式伪装成安卓可用开关。

## Browser interaction evidence

通过实际浏览器操作核验：

- 三主页面导航；线路切换确认、取消保留当前线路、确认后加载及新线路显示。
- 国内直连 / VPN 优先切换，进入规则页自动选中相应规则分类。
- 网址 `https://example.com/docs` 提取为 `example.com`；重复提示；自定义删除确认；内置只读。
- 搜索 `no-match.invalid` 显示空状态，清除搜索恢复列表。
- 登录空表单错误；演示用户名和密码输入；取消 VPN 授权后显示原因；允许后回到已连接首页。
- 断开后两个速率为 0 B/s，并显示登录 / 重新连接入口。
- 智能选线介绍、进度、推荐结果、倒计时显示、立即采用、设置中出现恢复常用线路、恢复深圳。
- 诊断详情、日志记录、错误筛选空状态、逐层返回。
- IP 数据库演示更新完成后显示“已更新 · 本次演示”。

Console: `tab.dev.logs` 查询 warning/error 返回空列表。

Build: `npm.cmd run build` 通过 TypeScript 和 Vite 构建。`npm.cmd run check:runtime` 通过，28 个受保护文件保持完整。没有运行会触及真实系统路由的测试。

## Remaining limits / P3 follow-up

- 手机真实触控、系统字体、无障碍字体放大、Android VPN 权限、后台限制和 APK 构建仍属于后续正式客户端工作。
- 复制到剪贴板、20 秒自动采用到期、智能选线取消、全部帮助页面的完整触点没有逐一实点覆盖，不作为已测试结论；相关控件已接入原型行为。
- 列表中内置域名是展示节选，规则输入只实现设计演示所需的常见域名、网址、IPv4/CIDR；不用于正式配置解析。
- 静态示例曲线、插画水彩边缘、图标笔画和浏览器截图的抗锯齿与生成图存在细微差异，不影响主要布局及交互。
- 未公开发布，没有新增网络后端、持久化、真实权限申请或认证集成。

## Implementation checklist

- [x] 所选视觉目标与现有品牌素材已落盘。
- [x] 手机运行框架完整性、构建、主要流程和两种设备宽度已验证。
- [x] P2 视觉与导航问题已修复并复验。
- [x] 原型保留本地运行，回到 Pixel 10 首页交付。
- [x] 后续 Android 功能映射与统计口径限制记录在 `DESIGN.md`。

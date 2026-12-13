using System;
using System.Collections.Generic;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    internal sealed class DashboardForm : Surface {
        internal readonly CommandWriter Commands;
        internal Dictionary<string,object> Latest;
        internal readonly Label Status,SiteLabel,Hint,QuickHint,ModeHint,SiteEntry,ConnectionSummary;
        internal readonly Button Disconnect,Reconnect,Login,QuickAdd,Rules,MeasureSites,NavRules,SyncProfiles,RunDiagnostics,Quit,Retry;
        internal readonly Label MaintenanceNotice;
        internal readonly TextBox QuickInput;
        internal readonly RadioButton Domestic,VPN;
        internal readonly CheckBox AutoStart,QuickDomestic;
        internal readonly Panel ConnectPage,SettingsPage;
        internal readonly ComboBox Sites;
        internal readonly Button SwitchSite;
        internal readonly TrafficPanel Traffic;
        internal Func<string,bool> ConfirmSite;
        internal Func<WebsitePlan,string> ConfirmWebsite;
        internal Func<bool> ConfirmQuit;
        internal Func<string,bool> ConfirmSplitMode;
        // OpenRules 打开分流规则窗口（模态）；测试里替换成计数，避免弹出真实对话框卡住。
        internal Action OpenRules;
        private bool connected;
        private Label hCommon,hLine,hMaintain,hAbout;
        private Button advancedToggle,recharge,contact;
        private bool advancedExpanded;
        private readonly List<Control> advancedSection=new List<Control>();
        private readonly HashSet<Control> advancedCaptionSet=new HashSet<Control>();
        private string pendingSite="";
        private DateTime pendingSince;
        private bool switching;
        private readonly Panel canvas,sidebar,workspace,footer,underline;
        private readonly Label brandFooter,brandTitle,brandTagline;
        private readonly Dictionary<string,Label> diagnostics=new Dictionary<string,Label>();
        private readonly string snapshot;
        private readonly Timer timer=new Timer{Interval=1000};
        private readonly ToolTip statusTip=new ToolTip();
        private bool hydrating;
        private string lastRulesRequest="";private bool rulesOpen;
        private string lastWhitelistRevision="";
        private readonly SnapshotSubscription push;
        internal DashboardForm(Dictionary<string,object> request):base("AnyConnect 分流管理台",new Size(1008,716),Json.Text(request,"asset_root")) {
            push=new SnapshotSubscription(this,ApplyPushedSnapshot);
            snapshot=Json.Text(request,"snapshot_path");Commands=new CommandWriter(Json.Text(request,"command_dir"));
            ConfirmWebsite=delegate(WebsitePlan plan){return WebsiteRules.Preview(this,AssetRoot,plan,Latest);};OpenRules=Whitelist;
            MinimumSize=new Size(900,600);
            canvas=Place(this,new Panel{BackColor=Paper},0,0,1008,716);
            sidebar=Place(canvas,new Panel{BackColor=Paper},0,0,242,716);
            Image art=LoadImage("desktop-dashboard-sidebar.png");
            sidebar.Paint+=delegate(object sender,PaintEventArgs e){double scale=Math.Max((double)sidebar.Width/art.Width,(double)sidebar.Height/art.Height);int w=(int)Math.Ceiling(art.Width*scale),h=(int)Math.Ceiling(art.Height*scale);e.Graphics.DrawImage(art,(sidebar.Width-w)/2,(sidebar.Height-h)/2,w,h);};
            Picture(sidebar,"app-brand.png",26,82,54,54);brandTitle=Label(sidebar,92,80,160,42,"分流守卫",22,true);
            brandTagline=Label(sidebar,94,121,160,24,"国内直连，按需连接",9);
            brandFooter=Label(sidebar,26,628,210,60,"更自由的连接\n始于合适的分流",10,false,Color.White);
            workspace=Place(canvas,new Panel{BackColor=Paper},280,0,690,716);
            Button(workspace,0,12,70,34,"连接",delegate{Page(false);}).BackColor=Paper;
            NavRules=Button(workspace,80,12,106,34,"分流规则",Whitelist);NavRules.BackColor=Paper;
            Button(workspace,196,12,70,34,"设置",delegate{Page(true);}).BackColor=Paper;
            foreach(var button in workspace.Controls.OfType<Button>())button.Font=UiFont(11);
            underline=Place(workspace,new Panel{BackColor=Cyan},11,50,48,2);
            ConnectPage=Place(workspace,new Panel{BackColor=Paper,AutoScroll=true},0,72,690,540);
            SettingsPage=Place(workspace,new Panel{BackColor=Paper,AutoScroll=true,Visible=false},0,72,690,540);
            Status=Label(ConnectPage,0,44,660,64,"正在读取",34,true);SiteLabel=Label(ConnectPage,0,116,660,36,"当前线路：未连接",15,false,Muted);
            Sites=Place(ConnectPage,new ComboBox{DropDownStyle=ComboBoxStyle.DropDownList,Font=UiFont(11),AccessibleName="选择 VPN 站点"},0,158,268,34);
            SwitchSite=Button(ConnectPage,276,155,112,38,"切换站点",SubmitSite);SwitchSite.BackColor=Paper;
            ConfirmSite=delegate(string name){return MessageBox.Show(this,"切换到「"+name+"」？\n确认后 VPN 将短暂断开并重新连接。取消不会影响当前连接。","切换站点",MessageBoxButtons.YesNo,MessageBoxIcon.Question,MessageBoxDefaultButton.Button2)==DialogResult.Yes;};
            ConfirmQuit=delegate{return MessageBox.Show(this,"退出将断开 VPN 并恢复系统路由。\n\n确定要退出分流守卫吗？","退出程序",MessageBoxButtons.YesNo,MessageBoxIcon.Warning,MessageBoxDefaultButton.Button2)==DialogResult.Yes;};
            ConfirmSplitMode=delegate(string mode){return MessageBox.Show(this,"切换到「"+mode+"」会断开当前连接，约 2 秒后按新规则重新连接。\n\n确定要切换吗？","切换分流模式",MessageBoxButtons.YesNo,MessageBoxIcon.Question,MessageBoxDefaultButton.Button2)==DialogResult.Yes;};
            SiteEntry=Label(ConnectPage,0,194,660,16,"",8,false,Muted);SiteEntry.AutoEllipsis=true;
            Sites.SelectedIndexChanged+=delegate{if(!hydrating){UpdateSiteEnabled();RenderSiteEntry();}};
            Disconnect=Button(ConnectPage,0,210,228,52,"断开连接",delegate{Send("disconnect");},true);
            Reconnect=Button(ConnectPage,0,210,228,52,"登录 / 重新连接",delegate{Send("reconnect");},true);
            Retry=Button(ConnectPage,238,210,146,52,"重试连接",delegate{Send("reconnect");});Retry.Visible=false;Retry.Enabled=false;
            ConnectionSummary=Label(ConnectPage,0,266,660,18,"",8,false,Muted);ConnectionSummary.AutoEllipsis=true;
            Disconnect.Font=UiFont(14,true);Reconnect.Font=UiFont(14,true);Disconnect.Visible=false;Reconnect.Enabled=false;
            Separator(ConnectPage,286);Label(ConnectPage,0,306,660,26,"连接模式",12,true);
            Domestic=Place(ConnectPage,new RadioButton{Text="国内直连",Font=UiFont(12),ForeColor=Ink,Enabled=false},0,342,140,32);
            VPN=Place(ConnectPage,new RadioButton{Text="VPN 优先",Font=UiFont(12),ForeColor=Ink,Enabled=false},144,342,140,32);
            ModeHint=Label(ConnectPage,0,382,680,42,"默认直连，仅国外白名单走 VPN。",10,false,Muted);
            Separator(ConnectPage,418);Label(ConnectPage,0,434,660,30,"为域名或 IP 指定连接方式",12,true);
            var inputHost=Place(ConnectPage,new Panel{BackColor=Color.White,BorderStyle=BorderStyle.FixedSingle},0,468,548,42);
            QuickInput=Place(inputHost,new TextBox{BorderStyle=BorderStyle.None,Font=UiFont(11),AccessibleName="网址、域名或 IP/CIDR"},10,10,524,24);Cue(QuickInput,"粘贴网址、域名或 IP/CIDR");
            QuickAdd=Button(ConnectPage,564,468,126,42,"分析添加",SubmitQuick);QuickAdd.Enabled=false;
            Rules=Button(ConnectPage,0,518,132,34,"查看全部规则",Whitelist);Rules.BackColor=Paper;
            QuickDomestic=Place(ConnectPage,new CheckBox{Text="添加到国内直连",Font=UiFont(9),ForeColor=Ink},148,518,170,34);
            QuickHint=Label(ConnectPage,0,550,680,20,"",9,false,Muted);QuickHint.AutoEllipsis=true;
            QuickInput.KeyDown+=delegate(object sender,KeyEventArgs e){if(e.KeyCode==Keys.Enter){e.SuppressKeyPress=true;if(QuickAdd.Enabled)SubmitQuick();}};
            Label(SettingsPage,0,16,660,48,"设置与诊断",23,true);
            hCommon=SectionHeader("常规");
            AutoStart=Place(SettingsPage,new CheckBox{Text="登录 Windows 时启动",ForeColor=Ink},0,104,320,30);
            Login=Button(SettingsPage,0,146,196,38,"登录 / 重新连接",delegate{Send("reconnect");});Login.Enabled=false;
            hLine=SectionHeader("线路");
            MeasureSites=Button(SettingsPage,0,232,196,38,"测速全部节点",delegate{Send("measure_sites");});

            SyncProfiles=Button(SettingsPage,0,286,196,38,"同步 Cisco 本机节点",delegate{Send("sync_profiles");});
            hMaintain=SectionHeader("维护");
            RunDiagnostics=Button(SettingsPage,0,372,196,38,"网络诊断与脱敏导出",delegate{Send("diagnostics");});
            MaintenanceNotice=Label(SettingsPage,0,420,660,34,"测速只做 TCP 握手、不断开当前连接；节点同步先预览再保存；诊断只读检查网卡、路由以及百度和 OpenAI 的 DNS / TCP 443。",9,false,Muted);MaintenanceNotice.AutoEllipsis=true;
            advancedToggle=Button(SettingsPage,0,464,176,32,"高级信息（展开）",ToggleAdvanced);advancedToggle.Font=UiFont(9);
            int advancedY=508;
            foreach(string name in new[]{"分流模式","后端模式","路由数量","IPv4 网关","IPv6 网关","IPv6 分流","最近错误","网络检查"}){
                var caption=Label(SettingsPage,0,advancedY,100,26,name,9,false,Muted);advancedCaptionSet.Add(caption);
                var value=Label(SettingsPage,120,advancedY,542,26,"读取中...",9);value.AutoEllipsis=true;
                diagnostics[name]=value;
                advancedSection.Add(caption);advancedSection.Add(value);
                advancedY+=30;
            }
            hAbout=SectionHeader("关于");
            recharge=Button(SettingsPage,0,508,126,38,"充值说明",Recharge);
            contact=Button(SettingsPage,142,508,126,38,"联系作者",Contact);
            Quit=Button(SettingsPage,0,556,128,38,"退出程序",RequestQuit);Quit.BackColor=Paper;Quit.Font=UiFont(9);
            footer=Place(workspace,new Panel{BackColor=Paper},0,628,690,80);Separator(footer,0);
            Hint=Label(footer,0,20,510,32,"正在读取连接状态…",10,false,Muted);
            Hint.Font=UiFont(9);Hint.Height=44;Hint.AutoEllipsis=true;
            var log=Button(footer,574,14,116,34,"查看日志",delegate{Send("view_log");});log.BackColor=Paper;log.Anchor=AnchorStyles.Top|AnchorStyles.Right;
            Traffic=Place(canvas,new TrafficPanel(),694,0,314,716);
            AutoStart.CheckedChanged+=delegate{if(!hydrating)Send("toggle_autostart",AutoStart.Checked);};
            Domestic.CheckedChanged+=delegate{if(!hydrating&&Domestic.Checked)RequestSplitMode(false);};
            VPN.CheckedChanged+=delegate{if(!hydrating&&VPN.Checked)RequestSplitMode(true);};
            Resize+=delegate{ResizeContent();};ResizeContent();Page(false);
            // 推送连上后状态由推送驱动；定时器仍用最新快照重绘一次，让“已连接 X 分 Y 秒”继续走。
            timer.Tick+=delegate{if(!push.Connected)RefreshState();else RefreshElapsed();SampleTraffic();};Shown+=delegate{RefreshState();SampleTraffic();timer.Start();push.Start();Activate();};FormClosed+=delegate{timer.Stop();timer.Dispose();push.Dispose();statusTip.Dispose();};
        }
        private static void Separator(Control p,int y){Place(p,new Panel{BackColor=Color.FromArgb(227,233,226)},0,y,690,1);}
        private void ResizeContent(){
            if(ApplyingDisplayScale||workspace==null||footer==null||Traffic==null)return;float dpi=DisplayScale;
            int width=Math.Max(ClientSize.Width,(int)(900*dpi)),height=Math.Max(ClientSize.Height,(int)(716*dpi));
            AutoScrollMinSize=new Size(width,height);canvas.SetBounds(AutoScrollPosition.X,AutoScrollPosition.Y,width,height);
            int sw=(int)(width*.24),rail=(int)(width*.31);
            sidebar.SetBounds(0,0,sw,height);brandFooter.Top=height-(int)(88*dpi);
            float brandSize=sw/dpi<235?18:22;if(Math.Abs(brandTitle.Font.Size-brandSize)>.1){var old=brandTitle.Font;brandTitle.Font=UiFont(brandSize,true);old.Dispose();}
            brandTitle.Width=sw-brandTitle.Left;brandTagline.Left=(int)((sw/dpi<235?26:94)*dpi);brandTagline.Width=sw-brandTagline.Left;
            brandTagline.Top=(int)((sw/dpi<235?144:121)*dpi);
            bool settings=SettingsPage.Visible;Traffic.Visible=!settings;Traffic.SetBounds(width-rail,0,rail,height);Traffic.LayoutAt(dpi);
            int right=settings?width:Traffic.Left;
            workspace.SetBounds(sw+(int)(38*dpi),0,right-sw-(int)(64*dpi),height);
            int content=Math.Max((int)(420*dpi),workspace.Height-(int)(146*dpi));
            foreach(var p in new[]{ConnectPage,SettingsPage})p.SetBounds(0,(int)(72*dpi),workspace.Width,content);
            ConnectPage.AutoScrollMinSize=new Size(0,(int)(570*dpi));
            foreach(Control c in ConnectPage.Controls)if(c is Label || (c is Panel && c.Height<=2*dpi))c.Width=Math.Max(20,ConnectPage.ClientSize.Width-c.Left);
            LayoutSettings();
            Sites.Width=Math.Max((int)(120*dpi),ConnectPage.ClientSize.Width-(int)(110*dpi));SwitchSite.Left=Sites.Right+(int)(4*dpi);SwitchSite.Width=(int)(106*dpi);
            QuickAdd.Width=(int)(92*dpi);QuickAdd.Left=ConnectPage.ClientSize.Width-QuickAdd.Width;
            QuickInput.Parent.Width=Math.Max((int)(110*dpi),QuickAdd.Left-(int)(8*dpi));QuickInput.Width=QuickInput.Parent.ClientSize.Width-(int)(20*dpi);
            footer.SetBounds(0,workspace.Height-(int)(72*dpi),workspace.Width,(int)(68*dpi));Hint.Width=Math.Max(50,footer.Width-(int)(116*dpi));
            foreach(var line in footer.Controls.OfType<Panel>())line.Width=footer.ClientSize.Width;
            Retry.Left=Disconnect.Right+(int)(8*dpi);Retry.Width=Math.Max((int)(94*dpi),ConnectPage.ClientSize.Width-Retry.Left);
            foreach(var button in new[]{Disconnect,Reconnect,QuickAdd,Retry})Round(button,(int)(8*dpi));
            sidebar.Invalidate();
        }
        protected override void LayoutForDisplay(){ResizeContent();}
        private Label SectionHeader(string text){
            var label=Label(SettingsPage,0,0,660,24,text,10,true);label.ForeColor=Ink;return label;
        }
        internal bool AdvancedExpanded{get{return advancedExpanded;}}
        internal void ToggleAdvancedSection(){ToggleAdvanced();}
        private void ToggleAdvanced(){
            advancedExpanded=!advancedExpanded;
            advancedToggle.Text=advancedExpanded?"高级信息（收起）":"高级信息（展开）";
            LayoutSettings();
        }
        // 设置页按“常规 / 线路 / 维护 / 高级信息 / 关于”分组从上往下排。
        // 高级信息默认折叠，展开后“关于”和“退出”整体下移，所以位置统一在这里算。
        private int SettingsScale(int value){return (int)(value*DisplayScale);}
        private void LayoutSettings(){
            if(SettingsPage==null||advancedToggle==null||Quit==null||hCommon==null)return;
            // 竖向滚动条出现后客户区会变窄，所以按最终宽度再排一次，
            // 否则宽标签会顶出横向滚动条。
            LayoutSettingsPass(false);
            LayoutSettingsPass(true);
        }
        private void LayoutSettingsPass(bool finalPass){
            int width=Math.Max(SettingsScale(420),SettingsPage.ClientSize.Width);
            int valueWidth=Math.Max(SettingsScale(200),width-SettingsScale(128));
            int cursor=SettingsScale(72);
            hCommon.SetBounds(0,cursor,width,SettingsScale(24));cursor+=SettingsScale(26);
            AutoStart.SetBounds(0,cursor,SettingsScale(320),SettingsScale(30));cursor+=SettingsScale(34);
            Login.SetBounds(0,cursor,SettingsScale(196),SettingsScale(38));cursor+=SettingsScale(44);
            hLine.SetBounds(0,cursor,width,SettingsScale(24));cursor+=SettingsScale(26);
            MeasureSites.SetBounds(0,cursor,SettingsScale(196),SettingsScale(38));cursor+=SettingsScale(44);
            SyncProfiles.SetBounds(0,cursor,SettingsScale(196),SettingsScale(38));cursor+=SettingsScale(44);
            hMaintain.SetBounds(0,cursor,width,SettingsScale(24));cursor+=SettingsScale(26);
            RunDiagnostics.SetBounds(0,cursor,SettingsScale(196),SettingsScale(38));cursor+=SettingsScale(42);
            MaintenanceNotice.SetBounds(0,cursor,width,SettingsScale(34));cursor+=SettingsScale(40);
            advancedToggle.SetBounds(0,cursor,SettingsScale(176),SettingsScale(32));cursor+=SettingsScale(36);
            for(int i=0;i<advancedSection.Count;i++){
                var control=advancedSection[i];
                control.Visible=advancedExpanded;
                if(!advancedExpanded)continue;
                bool caption=i%2==0;
                control.SetBounds(caption?0:SettingsScale(120),cursor,caption?SettingsScale(100):valueWidth,SettingsScale(26));
                if(!caption)cursor+=SettingsScale(30);
            }
            if(advancedExpanded)cursor+=SettingsScale(4);
            hAbout.SetBounds(0,cursor,width,SettingsScale(24));cursor+=SettingsScale(32);
            recharge.SetBounds(0,cursor,SettingsScale(126),SettingsScale(38));contact.SetBounds(SettingsScale(142),cursor,SettingsScale(126),SettingsScale(38));cursor+=SettingsScale(48);
            Quit.SetBounds(0,cursor,SettingsScale(128),SettingsScale(38));cursor+=SettingsScale(46);
            SettingsPage.AutoScrollMinSize=new Size(0,cursor);
            if(finalPass)SettingsPage.PerformLayout();
        }
        internal void Page(bool settings){SettingsPage.Visible=settings;ConnectPage.Visible=!settings;underline.Left=(int)((settings?207:11)*DisplayScale);ResizeContent();}
        internal void SampleTraffic(){if(Latest==null){Traffic.Unavailable();return;}int index;Int32.TryParse(Json.Text(Latest,"original_interface"),out index);if(index<=0)Int32.TryParse(Json.Text(Latest,"original_ipv6_interface_index"),out index);Traffic.Tick(index);}
        private void UpdateSiteEnabled(){string chosen=Convert.ToString(Sites.SelectedItem);SwitchSite.Enabled=Latest!=null&&!switching&&!Json.Flag(Latest,"connection_busy")&&Sites.Enabled&&chosen!=""&&(!Disconnect.Visible||chosen!=Json.Text(Latest,"current_site"));}
        internal void SubmitSite(){
            if(!SwitchSite.Enabled||Latest==null)return;string chosen=Convert.ToString(Sites.SelectedItem);
            if(!Json.Strings(Latest,"sites").Contains(chosen)||!ConfirmSite(chosen))return;
            Commands.Write("select_site",null,chosen);pendingSite=chosen;pendingSince=DateTime.UtcNow;switching=true;Sites.Enabled=SwitchSite.Enabled=false;
            Disconnect.Enabled=Reconnect.Enabled=false;Hint.Text="正在切换到 "+chosen+"…";
        }
        internal void Send(string action,object enabled=null,string value=null){try{Commands.Write(action,enabled,value);Hint.Text="操作已提交，等待程序处理…";}catch(Exception ex){Hint.Text="操作提交失败："+ex.Message;Hint.ForeColor=Amber;}}
        internal void RequestSplitMode(bool vpn){
            if(connected&&ConfirmSplitMode!=null&&!ConfirmSplitMode(vpn?"VPN 优先":"国内直连")){
                // 用户在确认框里点了取消：把单选按钮拨回原来的模式。
                hydrating=true;
                try{if(vpn)Domestic.Checked=true;else VPN.Checked=true;}finally{hydrating=false;}
                return;
            }
            Send("set_split_mode",null,vpn?"foreign_direct":"domestic_direct");
        }
        internal void RequestQuit(){if(ConfirmQuit!=null&&!ConfirmQuit())return;Send("quit");}
        internal void SubmitQuick(){try{
            if(Latest==null)throw new InvalidOperationException("状态不可用，暂不能添加规则。");
            if(WebsiteRules.Busy(Latest))throw new InvalidOperationException("当前操作处理中，请稍后添加。");
            var t=Target.Parse(QuickInput.Text);bool ip=t.Action=="add_foreign_cidr",domestic=QuickDomestic.Checked;string field=(domestic?"domestic_":"foreign_")+(ip?"cidrs":"domains");
            var plan=!domestic&&!ip?WebsitePlan.Create(Latest,t.Value):null;
            if(Json.Strings(Latest,field).Contains(t.Value)&&(plan==null||!plan.HasMissing(Latest))){QuickHint.Text="该目标已在白名单中。";return;}
            string action=domestic?(ip?"add_domestic_cidr":"add_domestic_domain"):t.Action;if(plan!=null){action=ConfirmWebsite(plan);if(action==null)return;}
            if(WebsiteRules.Busy(Latest))throw new InvalidOperationException("连接状态已变化，请稍后重新添加。");
            Commands.Write(action,null,t.Value);QuickHint.ForeColor=Muted;QuickHint.Text="已提交，等待保存和应用："+t.Value;QuickInput.Clear();
        }catch(Exception ex){QuickHint.ForeColor=Color.Firebrick;QuickHint.Text=ex.Message;}}
        private void Whitelist(){if(Latest==null||rulesOpen)return;rulesOpen=true;try{using(var f=new WhitelistForm(AssetRoot,Commands,Latest,delegate{return Latest;}))f.ShowDialog(this);}finally{rulesOpen=false;}}
        // 托盘“添加分流规则…”会在快照里放一个新的请求编号。只响应新编号，并且只响应
        // 最近 30 秒内的请求：刚打开的管理台不能因为很久以前的请求自己弹窗。
        private void OpenRulesIfRequested(Dictionary<string,object> state){
            string request=Json.Text(state,"open_rules_request");if(request==""||request==lastRulesRequest)return;
            lastRulesRequest=request;DateTimeOffset at;
            if(!DateTimeOffset.TryParse(Json.Text(state,"open_rules_request_at"),CultureInfo.InvariantCulture,DateTimeStyles.AssumeUniversal,out at))return;
            var age=DateTimeOffset.UtcNow-at;if(age<TimeSpan.FromSeconds(-5)||age>TimeSpan.FromSeconds(30))return;
            if(!rulesOpen&&IsHandleCreated)BeginInvoke((Action)delegate{if(!IsDisposed){Activate();OpenRules();}});
        }

        internal void Unavailable(string reason){Latest=null;Status.Text="状态不可用";ConnectionSummary.Text="连接详情未确认";Retry.Visible=false;SiteLabel.Text="当前线路：未确认";Disconnect.Visible=false;Reconnect.Visible=true;foreach(Control c in new Control[]{Sites,SwitchSite,Reconnect,Login,Rules,NavRules,Domestic,VPN,QuickAdd,QuickDomestic,AutoStart,SyncProfiles,RunDiagnostics})c.Enabled=false;Traffic.Unavailable();Hint.Text=reason;Hint.ForeColor=Amber;}
        internal void RefreshState(){try{var state=Json.Read(File.ReadAllText(snapshot));if(state==null||!ValidState(Json.Text(state,"state")))throw new InvalidDataException();Apply(state);}catch(InvalidDataException){Unavailable("状态格式无效，请查看日志。");}catch(IOException){Unavailable("状态读取失败，请查看日志。");}catch(UnauthorizedAccessException){Unavailable("无法读取状态文件，请检查权限。");}catch(ArgumentException){Unavailable("状态格式无效，请查看日志。");}catch(InvalidOperationException){Unavailable("状态格式无效，请查看日志。");}}
        // 推送来的快照和文件里的结构完全一致，校验规则也一样；无效帧直接忽略，
        // 不把界面切成“状态不可用”。
        private void ApplyPushedSnapshot(Dictionary<string,object> state){
            if(state==null||!ValidState(Json.Text(state,"state")))return;
            try{Apply(state);}catch(Exception){}
        }
        internal void Apply(Dictionary<string,object> state){
            hydrating=true;Latest=state;
            try{
                string status=Json.Text(state,"status_text"),connectionState=Json.Text(state,"state");
                if(!ValidState(connectionState))throw new InvalidDataException("连接状态无效");
                bool busy=new[]{"connecting","recovering","disconnecting"}.Contains(connectionState)||Json.Flag(state,"connection_busy");connected=connectionState=="connected"||connectionState=="degraded";
                Status.Text=connectionState=="connected"?"已连接":connectionState=="degraded"?"分流异常":connectionState=="recovering"?"正在恢复连接":connectionState=="disconnecting"?"正在断开":connectionState=="connecting"?"连接处理中":connectionState=="error"?"连接失败":"未连接";
                bool canStop=Json.Flag(state,"can_disconnect")||connectionState=="connecting"||connectionState=="recovering";
                Disconnect.Visible=connected||canStop||connectionState=="disconnecting";Reconnect.Visible=!Disconnect.Visible;Disconnect.Text=busy&&canStop?"取消并断开":"断开连接";SiteLabel.Text="当前线路："+Json.Text(state,"current_site","未连接");
                Hint.Text=status.Replace("状态：","");string code=Json.Text(state,"error_code"),action=Json.Text(state,"error_action");if(code!=""||action!="")Hint.Text+="\n"+(code!=""?"["+code+"] · ":"")+action;statusTip.SetToolTip(Hint,Hint.Text);
                Status.ForeColor=connectionState=="error"||connectionState=="degraded"?Amber:Ink;
                Hint.ForeColor=connectionState=="error"||connectionState=="degraded"?Amber:connected?Color.FromArgb(36,126,77):Muted;
                if(switching&&(busy||Json.Text(state,"current_site")==pendingSite||Json.Text(state,"last_error")!=""||DateTime.UtcNow-pendingSince>TimeSpan.FromSeconds(5))){switching=false;pendingSite="";}
                busy=busy||switching;
                string selected=Convert.ToString(Sites.SelectedItem);var names=Json.Strings(state,"sites");
                if(!names.SequenceEqual(Sites.Items.Cast<string>())){Sites.Items.Clear();Sites.Items.AddRange(names);Sites.SelectedItem=names.Contains(selected)?selected:Json.Text(state,"current_site");}
                Sites.DropDownWidth=Math.Min(Screen.FromControl(this).WorkingArea.Width/2,Math.Max(Sites.Width,names.Length==0?Sites.Width:names.Max(n=>TextRenderer.MeasureText(n,Sites.Font).Width)+32));
                if(Sites.SelectedIndex<0&&Sites.Items.Count>0)Sites.SelectedIndex=0;
                Sites.Enabled=!busy&&Sites.Items.Count>0;
                Retry.Visible=connectionState=="degraded";Retry.Enabled=!busy;
                Reconnect.Enabled=Login.Enabled=!busy;Disconnect.Enabled=connectionState!="disconnecting"&&(canStop||!busy);foreach(Control c in new Control[]{Rules,NavRules,Domestic,VPN,QuickAdd,QuickDomestic})c.Enabled=!busy;
                SyncProfiles.Enabled=!Json.Flag(state,"maintenance_busy")&&!busy;RunDiagnostics.Enabled=!Json.Flag(state,"maintenance_busy")&&!busy;
                string notice=Json.Text(state,"maintenance_message");if(notice!="")MaintenanceNotice.Text=notice;
                AutoStart.Enabled=!busy;AutoStart.Checked=Json.Flag(state,"auto_start_enabled");bool vpn=Json.Text(state,"split_mode")=="foreign_direct";Domestic.Checked=!vpn;VPN.Checked=vpn;
                ModeHint.Text=vpn?"默认通过 VPN；国内白名单保持直连。":"默认直连，仅国外白名单走 VPN。";
                diagnostics["分流模式"].Text=(Json.Flag(state,"split_tunnel_enabled")?"已启用 / ":"未启用 / ")+(vpn?"VPN 优先":"国内直连");
                diagnostics["后端模式"].Text=Json.Text(state,"backend","未连接");diagnostics["路由数量"].Text=Json.Text(state,"route_count","0");
                diagnostics["IPv4 网关"].Text=Gateway(state,"original_gateway","original_interface");diagnostics["IPv6 网关"].Text=Gateway(state,"original_ipv6_gateway","original_ipv6_interface_index");
                diagnostics["IPv6 分流"].Text=Json.Flag(state,"ipv6_split_enabled")?"已启用":"未启用";diagnostics["最近错误"].Text=Json.Text(state,"last_error")==""?"无":Json.Text(state,"last_error");
                diagnostics["网络检查"].Text=Json.Text(state,"network_health","尚未检查；进程存在不代表业务可用");
                UpdateSummary(state);
            }finally{hydrating=false;UpdateSiteEnabled();RenderSiteEntry();}
            string revision=Json.Text(state,"whitelist_revision");
            if(revision!=""&&revision!=lastWhitelistRevision){lastWhitelistRevision=revision;QuickHint.Text=Json.Text(state,"whitelist_message");QuickHint.ForeColor=Json.Text(state,"whitelist_status")=="error"?Color.Firebrick:Muted;}
            OpenRulesIfRequested(state);
        }
        // 推送已应用完整快照。时钟只更新时长与测速时间，切换或待确认的开关仍需核对。
        internal void RefreshElapsed(){
            if(Latest==null)return;
            if(switching||AutoStart.Checked!=Json.Flag(Latest,"auto_start_enabled")||VPN.Checked!=(Json.Text(Latest,"split_mode")=="foreign_direct")){
                ApplyPushedSnapshot(Latest);
                return;
            }
            UpdateSummary(Latest);
            RenderSiteEntry();
        }
        private void UpdateSummary(Dictionary<string,object> state){
            string backend=Json.Text(state,"backend","未连接");if(backend=="openconnect_tun")backend="OpenConnect + TUN";else if(backend=="cisco_static")backend="Cisco 静态路由";
            ConnectionSummary.Text=backend+" · "+ConnectionDuration(state,connected)+" · "+diagnostics["网络检查"].Text;statusTip.SetToolTip(ConnectionSummary,ConnectionSummary.Text);
        }
        private static bool ValidState(string value){return new[]{"idle","connecting","connected","degraded","recovering","disconnecting","error"}.Contains(value);}
        private void RenderSiteEntry(){
            SiteEntry.Text="";if(Latest==null)return;object raw;if(!Latest.TryGetValue("site_details",out raw))return;
            var details=raw as System.Collections.IEnumerable;if(details==null)return;string chosen=Convert.ToString(Sites.SelectedItem);
            foreach(var item in details){
                var detail=item as Dictionary<string,object>;if(detail==null||Json.Text(detail,"name")!=chosen)continue;
                var parts=new List<string>();
                long ms;
                if(Json.Flag(detail,"latency_unreachable"))parts.Add("最近测速未连通"+MeasuredAge(Json.Text(detail,"latency_measured_at")));
                else if(Int64.TryParse(Json.Text(detail,"latency_ms"),out ms)&&ms>0)parts.Add("入口握手 "+ms+" ms"+MeasuredAge(Json.Text(detail,"latency_measured_at")));
                else parts.Add("该线路还没有测速记录");
                var names=Json.Strings(detail,"same_entry_names");if(names.Length>0)parts.Add("同一服务器入口："+String.Join("、",names));
                SiteEntry.Text=String.Join(" · ",parts);statusTip.SetToolTip(SiteEntry,SiteEntry.Text);break;
            }
        }
        private static string MeasuredAge(string value){
            DateTimeOffset at;
            if(!DateTimeOffset.TryParse(value,CultureInfo.InvariantCulture,DateTimeStyles.AssumeUniversal,out at)||at.Year<2000)return "";
            var age=DateTimeOffset.UtcNow-at;if(age<TimeSpan.Zero)age=TimeSpan.Zero;
            if(age.TotalMinutes<1)return "（刚刚）";
            if(age.TotalHours<1)return "（"+(int)age.TotalMinutes+" 分钟前）";
            if(age.TotalDays<1)return "（"+(int)age.TotalHours+" 小时前）";
            return "（"+at.ToLocalTime().ToString("MM-dd")+" 测速）";
        }
        private static string ConnectionDuration(Dictionary<string,object> state,bool connected){
            if(!connected)return "未连接";DateTimeOffset started;
            if(!DateTimeOffset.TryParse(Json.Text(state,"connected_at"),CultureInfo.InvariantCulture,DateTimeStyles.AssumeUniversal,out started)||started.Year<2000)return "连接时长未记录";
            var elapsed=DateTimeOffset.UtcNow-started;if(elapsed<TimeSpan.Zero)elapsed=TimeSpan.Zero;
            return elapsed.TotalHours>=1?"已连接 "+((int)elapsed.TotalHours)+" 小时 "+elapsed.Minutes+" 分":"已连接 "+((int)elapsed.TotalMinutes)+" 分 "+elapsed.Seconds+" 秒";
        }
        private static string Gateway(Dictionary<string,object> s,string key,string index){string value=Json.Text(s,key);if(value=="")value="未检测";int i;return Int32.TryParse(Json.Text(s,index),out i)&&i>0?value+" / if "+i:value;}
    }

    internal sealed class WhitelistForm : Surface {
        internal readonly ListBox Items;
        internal readonly TextBox Input;
        internal readonly Label Notice;
        internal readonly ComboBox Scope;
        internal readonly Button AddRule,Remove;
        private readonly CommandWriter commands;
        private Dictionary<string,object> latest;
        private readonly Func<Dictionary<string,object>> readState;
        private readonly Timer timer=new Timer{Interval=500};
        private string lastRevision="";
        internal Func<WebsitePlan,string> ConfirmWebsite;
        internal WhitelistForm(string root,CommandWriter writer,Dictionary<string,object> state,Func<Dictionary<string,object>> read=null):base("管理分流白名单",new Size(620,430),root){
            commands=writer;FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;StartPosition=FormStartPosition.CenterParent;
            latest=state;readState=read;ConfirmWebsite=delegate(WebsitePlan plan){return WebsiteRules.Preview(this,AssetRoot,plan,latest);};
            Label(this,20,16,350,28,"分流白名单（域名、IP/CIDR）",14,true);
            Scope=Place(this,new ComboBox{DropDownStyle=ComboBoxStyle.DropDownList,Font=UiFont(10)},406,16,194,28);Scope.Items.AddRange(new[]{"国外目标走 VPN","国内目标直连"});Scope.SelectedIndex=0;
            Label(this,20,48,580,24,"国内名单用于 VPN 优先模式；国外名单用于国内直连模式。",9,false,Muted);
            Items=Place(this,new ListBox{Font=UiFont(10)},20,82,580,230);
            foreach(var v in Json.Strings(state,"foreign_domains"))Items.Items.Add("域名 | "+v);foreach(var v in Json.Strings(state,"foreign_cidrs"))Items.Items.Add("IP/CIDR | "+v);
            Input=Place(this,new TextBox{Font=UiFont(10)},20,328,384,30);Cue(Input,"粘贴网址、域名或 IP/CIDR，自动识别类型");
            // 域名和 IP/CIDR 共用一个“添加”：类型由 Target.Parse 自动识别，不再分两个按钮。
            AddRule=Button(this,414,326,90,34,"添加",Add);
            Input.KeyDown+=delegate(object sender,KeyEventArgs e){if(e.KeyCode==Keys.Enter){e.SuppressKeyPress=true;if(AddRule.Enabled)Add();}};
            Remove=Button(this,510,326,90,34,"删除选中",Delete);
            Notice=Label(this,20,374,445,42,"修改先提交，实际结果以管理台状态为准。",9,false,Muted);
            var close=Button(this,480,378,120,36,"完成",delegate{Close();},true);CancelButton=close;
            Scope.SelectedIndexChanged+=delegate{Apply(latest);};
            Apply(state);timer.Tick+=delegate{Apply(readState());};Shown+=delegate{if(readState!=null)timer.Start();};FormClosed+=delegate{timer.Stop();timer.Dispose();};
        }
        internal void Apply(Dictionary<string,object> state){
            latest=state;bool enabled=!WebsiteRules.Busy(state);AddRule.Enabled=Remove.Enabled=Scope.Enabled=enabled;
            if(state==null){Notice.Text="状态不可用，暂不能修改白名单。";return;}
            string selected=Convert.ToString(Items.SelectedItem);var rows=Json.Strings(state,Scope.SelectedIndex==1?"domestic_domains":"foreign_domains").Select(v=>"域名 | "+v).Concat(Json.Strings(state,Scope.SelectedIndex==1?"domestic_cidrs":"foreign_cidrs").Select(v=>"IP/CIDR | "+v)).ToArray();
            if(!rows.SequenceEqual(Items.Items.Cast<string>())){Items.Items.Clear();Items.Items.AddRange(rows);if(rows.Contains(selected))Items.SelectedItem=selected;}
            string revision=Json.Text(state,"whitelist_revision");if(revision!=""&&revision!=lastRevision){lastRevision=revision;Notice.Text=Json.Text(state,"whitelist_message");Notice.ForeColor=Json.Text(state,"whitelist_status")=="error"?Color.Firebrick:Muted;}
        }
        internal void Add(){try{
            if(WebsiteRules.Busy(latest))throw new InvalidOperationException("状态不可用或操作处理中，请稍后添加。");
            var t=Target.Parse(Input.Text);bool ip=t.Action=="add_foreign_cidr";
            bool domestic=Scope.SelectedIndex==1;string row=(ip?"IP/CIDR | ":"域名 | ")+t.Value;var plan=ip||domestic?null:WebsitePlan.Create(latest,t.Value);
            if(Items.Items.Contains(row)&&(plan==null||!plan.HasMissing(latest))){Notice.Text="该目标已在白名单中。";return;}
            string action=domestic?(ip?"add_domestic_cidr":"add_domestic_domain"):t.Action;if(plan!=null){action=ConfirmWebsite(plan);if(action==null)return;}
            if(WebsiteRules.Busy(latest))throw new InvalidOperationException("连接状态已变化，请稍后重新添加。");
            commands.Write(action,null,t.Value);Input.Clear();Notice.ForeColor=Muted;Notice.Text="操作已提交，等待保存和应用…";
        }catch(Exception ex){Notice.Text=ex.Message;}}
        internal void Delete(){if(WebsiteRules.Busy(latest)||Items.SelectedIndex<0)return;string row=Convert.ToString(Items.SelectedItem);bool domain=row.StartsWith("域名 | ");commands.Write("remove_"+(Scope.SelectedIndex==1?"domestic_":"foreign_")+(domain?"domain":"cidr"),null,row.Substring(domain?5:10));Notice.Text="删除已提交，等待保存和应用…";}
    }
}

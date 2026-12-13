using System;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Text;
using System.Windows.Forms;
using System.Runtime.InteropServices;
using System.Net.NetworkInformation;

namespace SplitTunnel.UI {
    internal static class NativeTests {
        private static int checks;
        private static void Check(bool yes,string message){checks++;if(!yes)throw new Exception(message);}
        private static void AddWebsiteCatalog(Dictionary<string,object> state){
            state["website_groups"]=Json.Read("{\"groups\":[{\"name\":\"Pinterest\",\"domains\":[{\"domain\":\"pinterest.com\",\"purpose\":\"网站与接口\"},{\"domain\":\"pinimg.com\",\"purpose\":\"图片、脚本与静态资源\"}]}]}")["groups"];
        }
        private static void WebsiteChecks(string root,string evidence,Dictionary<string,object> input,Dictionary<string,object> original){
            var state=Json.Read(Json.Codec.Serialize(original));state["foreign_domains"]=new[]{"www.pinterest.com"};state["foreign_cidrs"]=new string[0];state["connection_busy"]=false;state["status_text"]="状态：TUN 分流已启用";AddWebsiteCatalog(state);
            var plan=WebsitePlan.Create(state,"www.pinterest.com");Check(plan.Known&&plan.HasMissing(state)&&plan.Domains.Contains("pinimg.com"),"known host must offer missing website dependencies");
            Check(!WebsitePlan.Create(state,"pinterest.com.evil.example").Known&&!WebsitePlan.Create(state,"notpinterest.com").Known,"website ownership suffix boundary");
            using(var preview=new WebsitePreviewForm(root,plan,state)){preview.Show();Application.DoEvents();Check(preview.AddWebsite.Enabled&&preview.Details.Text.Contains("pinimg.com")&&preview.Details.Text.Contains("静态资源"),"website dependency preview");Render(preview,Path.Combine(evidence,"website-preview.png"));preview.AddWebsite.PerformClick();Check(preview.SelectedAction=="add_foreign_site","website choice");preview.Close();}
            using(var preview=new WebsitePreviewForm(root,WebsitePlan.Create(state,"unknown.example"),state)){preview.Show();Application.DoEvents();Check(!preview.AddWebsite.Enabled&&preview.AddHost.Enabled&&preview.Details.Text.Contains("不会自动覆盖"),"unknown host must not invent dependencies");Render(preview,Path.Combine(evidence,"website-unknown.png"));preview.AddHost.PerformClick();Check(preview.SelectedAction=="add_foreign_domain","exact host choice");preview.Close();}
            using(var preview=new WebsitePreviewForm(root,plan,state)){preview.Show();Application.DoEvents();preview.Cancel.PerformClick();Check(preview.SelectedAction==null,"cancel must not select a mutation");preview.Close();}
            File.WriteAllText((string)input["snapshot_path"],Json.Codec.Serialize(state));
            using(var form=new DashboardForm(input)){
                form.Show();Application.DoEvents();form.Apply(state);int count=Directory.GetFiles((string)input["command_dir"],"*.json").Length;
                form.ConfirmWebsite=delegate(WebsitePlan p){return null;};form.QuickInput.Text="https://www.pinterest.com/";form.SubmitQuick();Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==count,"cancel emitted website command");
                form.ConfirmWebsite=delegate(WebsitePlan p){Check(p.Known&&p.HasMissing(state),"existing host must still repair group");return "add_foreign_site";};form.SubmitQuick();Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==count+1,"website add did not emit command");
                var command=Json.Read(File.ReadAllText(Directory.GetFiles((string)input["command_dir"],"*.json").OrderBy(x=>x).Last()));Check(Json.Text(command,"action")=="add_foreign_site"&&Json.Text(command,"value")=="www.pinterest.com","website command protocol");
                state["whitelist_revision"]=1;state["whitelist_status"]="error";state["whitelist_message"]="保存失败，运行规则未更新";form.Apply(state);Check(form.QuickHint.Text.Contains("保存失败"),"save failure must be visible");
                state["whitelist_revision"]=2;state["whitelist_status"]="applied";state["whitelist_message"]="白名单已保存，TUN 规则已重新加载；网站实际访问仍需验证。";state["foreign_domains"]=new[]{"www.pinterest.com","pinterest.com","pinimg.com"};File.WriteAllText((string)input["snapshot_path"],Json.Codec.Serialize(state));form.Apply(state);Check(form.QuickHint.Text.Contains("已重新加载"),"application acknowledgement missing");Render(form,Path.Combine(evidence,"website-applied.png"));form.Close();
            }
            using(var form=new WhitelistForm(root,new CommandWriter((string)input["command_dir"]),state)){
                form.Show();Application.DoEvents();Check(form.Items.Items.Contains("域名 | pinimg.com"),"live list lacks confirmed dependency");
                state["whitelist_revision"]=3;state["whitelist_status"]="applying";form.Apply(state);Check(!form.AddRule.Enabled&&!form.Remove.Enabled,"whitelist apply interlock");
                state["whitelist_revision"]=4;state["whitelist_status"]="error";state["whitelist_message"]="白名单已保存，但运行规则刷新失败";form.Apply(state);Check(form.Notice.Text.Contains("刷新失败")&&form.Items.Items.Contains("域名 | pinimg.com"),"refresh failure must retain saved rules and explain failure");
                form.Apply(null);Check(!form.AddRule.Enabled&&!form.Remove.Enabled,"lost state must disable mutation");form.Close();
            }
        }
        [DllImport("user32.dll")] private static extern bool PrintWindow(IntPtr window,IntPtr dc,uint flags);
        [StructLayout(LayoutKind.Sequential)] private struct RegionBounds { internal int Left,Top,Right,Bottom; }
        [DllImport("user32.dll")] private static extern int GetWindowRgnBox(IntPtr window,out RegionBounds bounds);
        private static void Render(Form form,string path){form.Refresh();Application.DoEvents();using(var bitmap=new Bitmap(form.ClientSize.Width,form.ClientSize.Height)){using(var graphics=Graphics.FromImage(bitmap)){var dc=graphics.GetHdc();try{if(!PrintWindow(form.Handle,dc,1))throw new Exception("PrintWindow failed");}finally{graphics.ReleaseHdc(dc);}}bitmap.Save(path);}}
        // Isolated layout simulation: enlarge font pixels as well as control geometry without
        // changing the desktop DPI. This is not a real multi-monitor DPI-switch test.
        private static IEnumerable<Control> Descendants(Control parent){foreach(Control child in parent.Controls){yield return child;foreach(var nested in Descendants(child))yield return nested;}}
        private static void ScaleTestFonts(Control parent,float factor){
            var styles=Descendants(parent).OfType<DataGridView>().SelectMany(g=>new[]{g.DefaultCellStyle,g.ColumnHeadersDefaultCellStyle}.Concat(g.Columns.Cast<DataGridViewColumn>().SelectMany(c=>new[]{c.DefaultCellStyle,c.HeaderCell.Style}))).Where(s=>s.Font!=null).ToDictionary(s=>s,s=>s.Font);
            var fonts=Descendants(parent).ToDictionary(c=>c,c=>c.Font);foreach(var pair in fonts)pair.Key.Font=new Font(pair.Value.FontFamily,pair.Value.Size*factor,pair.Value.Style);
            foreach(var pair in styles)pair.Key.Font=new Font(pair.Value.FontFamily,pair.Value.Size*factor,pair.Value.Style);
        }
        private static void CheckReachable(Surface form,Control control,string name){
            form.ScrollControlIntoView(control);Application.DoEvents();
            var rectangle=form.RectangleToClient(control.RectangleToScreen(control.ClientRectangle));
            Check(rectangle.Left>=0&&rectangle.Top>=0&&rectangle.Right<=form.ClientSize.Width&&rectangle.Bottom<=form.ClientSize.Height,name+" cannot be reached by scrolling: "+rectangle);
        }
        private static void CheckScaledDialog(Surface form,float scale,string evidence,string name){
            using(form){
                var handle=form.Handle;foreach(var child in Descendants(form)){var childHandle=child.Handle;}
                var area=new Size(1366,728);form.ApplyDisplayScale(scale,area);form.Show();Application.DoEvents();
                using(var graphics=form.CreateGraphics())ScaleTestFonts(form,scale/(graphics.DpiX/96f));
                Check(form.Width<=area.Width&&form.Height<=area.Height,name+" exceeds working area "+scale);
                foreach(var rounded in Descendants(form).Where(c=>c.Region!=null)){RegionBounds bounds;int kind=GetWindowRgnBox(rounded.Handle,out bounds);Check(kind>0&&bounds.Right-bounds.Left>=rounded.Width-3*scale,name+" native rounded region clipped at "+scale);}
                foreach(var button in Descendants(form).OfType<Button>().Where(b=>b.Visible))CheckReachable(form,button,name+"/"+button.Text+"/"+scale);
                var traffic=form as ProcessTrafficForm;
                if(traffic!=null)Check(TextRenderer.MeasureText("1234567",traffic.Items.Columns["pid"].DefaultCellStyle.Font).Width+12*scale<traffic.Items.Columns["pid"].Width,name+" full PID clipped at "+scale);
                var remark=form as ProcessRemarkForm;
                if(remark!=null){CheckReachable(form,remark.Input,name+"/备注输入/"+scale);Check(TextRenderer.MeasureText(remark.Save.Text,remark.Save.Font).Width<remark.Save.Width,name+" save text clipped at "+scale);}
                var progress=form as ConnectionProgressForm;
                if(progress!=null){
                    foreach(var label in progress.StageLabels.Concat(new[]{progress.TitleLabel,progress.SiteLabel,progress.Detail,progress.ActivityLabel}))CheckReachable(form,label,name+"/"+label.Text+"/"+scale);
                    Check(progress.StageLabels.All(l=>TextRenderer.MeasureText(l.Text,l.Font).Width<l.Width),name+" stage text clipped at "+scale);
                    Check(TextRenderer.MeasureText(progress.Cancel.Text,progress.Cancel.Font).Width<progress.Cancel.Width&&TextRenderer.MeasureText(progress.OpenLog.Text,progress.OpenLog.Font).Width<progress.OpenLog.Width,name+" action text clipped at "+scale);
                    form.ScrollControlIntoView(progress.Cancel);Application.DoEvents();
                }
                Render(form,Path.Combine(evidence,name+"-dpi-"+(int)(scale*100)+".png"));form.Close();
            }
        }
        private static void DpiLayoutChecks(string root,string evidence){
            var state=Json.Read("{\"state\":\"connected\",\"phase\":\"connected\",\"status_text\":\"状态：TUN 分流已启用\",\"current_site\":\"隔离测试线路\",\"sites\":[\"隔离测试线路\"],\"split_mode\":\"domestic_direct\",\"foreign_domains\":[\"example.com\"],\"foreign_cidrs\":[\"203.0.113.8/32\"]}");
            File.WriteAllText(Path.Combine(evidence,"layout-state.json"),Json.Codec.Serialize(state));
            foreach(float scale in new[]{1f,1.25f,1.5f,2f}){
                var request=new Dictionary<string,object>{{"asset_root",root},{"snapshot_path",Path.Combine(evidence,"layout-state.json")},{"command_dir",Path.Combine(evidence,"layout-commands")}};
                using(var form=new DashboardForm(request)){
                    var handle=form.Handle;form.ApplyDisplayScale(scale,new Size(4096,3072));form.Show();Application.DoEvents();
                    using(var graphics=form.CreateGraphics())ScaleTestFonts(form,scale/(graphics.DpiX/96f));
                    Application.DoEvents();
                    form.Traffic.Sampler.Accept(new TrafficCounter{Id="fixture",Name="隔离网卡",Received=0,Sent=0},0);
                    form.Traffic.Sampler.Accept(new TrafficCounter{Id="fixture",Name="隔离网卡",Received=999900,Sent=2500000},1);form.Traffic.RenderSample();form.Traffic.Notice.Text="隔离缩放模拟 · 非实际流量";
                    string name="dpi-"+(int)(scale*100);
                    Render(form,Path.Combine(evidence,name+".png"));
                    Console.WriteLine(name+": site="+form.SiteLabel.Bounds+" selector="+form.Sites.Bounds+" page="+form.ConnectPage.Bounds);
                    Check(form.Traffic.Right==form.ClientSize.Width,name+" speed panel extends beyond window");
                    Check(form.Traffic.Processes.Right<=form.Traffic.ClientSize.Width,name+" process speed entry clipped");
                    Check(TextRenderer.MeasureText(form.Traffic.Processes.Text,form.Traffic.Processes.Font).Width<form.Traffic.Processes.Width,name+" process speed entry text clipped");
                    Check(form.SiteLabel.Bottom<=form.Sites.Top,name+" site label overlaps selector");
                    Check(form.Sites.Bottom<=form.Reconnect.Top,name+" selector overlaps connect button");
                    Check(form.SwitchSite.Right<=form.ConnectPage.ClientSize.Width,name+" switch button clipped");
                    Check(form.QuickInput.Parent.Right<=form.QuickAdd.Left,name+" input overlaps add button");
                    Check(TextRenderer.MeasureText(form.SwitchSite.Text,form.SwitchSite.Font).Width<form.SwitchSite.Width,name+" switch text clipped");
                    Check(TextRenderer.MeasureText(form.Reconnect.Text,form.Reconnect.Font).Height<form.Reconnect.Height,name+" connect text clipped");
                    foreach(var unit in form.Traffic.Controls.OfType<Label>().Where(l=>l.Text=="KB/s"||l.Text=="MB/s"))Check(unit.Right<=form.Traffic.ClientSize.Width,name+" speed unit clipped");
                    form.Close();
                }
                using(var form=new DashboardForm(request)){
                    var area=new Size(1366,728);var handle=form.Handle;form.ApplyDisplayScale(scale,area);form.Show();Application.DoEvents();
                    using(var graphics=form.CreateGraphics())ScaleTestFonts(form,scale/(graphics.DpiX/96f));
                    Check(form.Width<=area.Width&&form.Height<=area.Height,"scaled window exceeds working area "+scale+": "+form.Size+" min="+form.MinimumSize+" client="+form.ClientSize);
                    Check(form.Traffic.Parent.Width>=(int)(900*scale),"small screen compressed logical canvas "+scale);
                    Check(form.SwitchSite.Right<=form.ConnectPage.ClientSize.Width,"small screen clipped switch button "+scale);
                    Render(form,Path.Combine(evidence,"small-dpi-"+(int)(scale*100)+".png"));
                    form.AutoScrollPosition=new Point(form.AutoScrollMinSize.Width,form.AutoScrollMinSize.Height);Application.DoEvents();
                    Check(form.Traffic.Parent.Right<=form.ClientSize.Width,"right rail not reachable by scrolling "+scale);
                    form.Page(true);Application.DoEvents();CheckReachable(form,form.RunDiagnostics,"settings diagnostics/"+scale);CheckReachable(form,form.MeasureSites,"settings measure sites/"+scale);
                    foreach(var value in form.SettingsPage.Controls.OfType<Label>().Where(l=>l.Left>0))Check(value.Width>=200*scale,"settings diagnostic value was compressed "+scale);
                    Render(form,Path.Combine(evidence,"settings-dpi-"+(int)(scale*100)+".png"));
                    form.Close();
                }
                var login=new Dictionary<string,object>{{"asset_root",root},{"sites",new object[]{new Dictionary<string,object>{{"Name","隔离测试线路"},{"Server","https://example.invalid"}}}}};
                CheckScaledDialog(new LoginForm(login),scale,evidence,"login");
                CheckScaledDialog(new WhitelistForm(root,new CommandWriter(Path.Combine(evidence,"layout-commands")),state),scale,evidence,"whitelist");
                AddWebsiteCatalog(state);
                CheckScaledDialog(new WebsitePreviewForm(root,WebsitePlan.Create(state,"www.pinterest.com"),state),scale,evidence,"website-preview");
                CheckScaledDialog(ProcessFixtureForm(root),scale,evidence,"process-traffic");
                CheckScaledDialog(new ProcessRemarkForm(root,new ProcessTrafficRow{Name="WeChat.exe",ExecutablePath=@"C:\隔离测试\微信\WeChat.exe"},"微信聊天程序"),scale,evidence,"process-remark");
                CheckScaledDialog(ProgressFixtureForm(root,evidence),scale,evidence,"connection-progress");
                var setup=new Dictionary<string,object>{{"asset_root",root},{"installer_path",System.Diagnostics.Process.GetCurrentProcess().MainModule.FileName},{"default_install_dir",@"C:\Program Files\AnyConnectSplitTunnel"}};
                CheckScaledDialog(new InstallerForm(setup),scale,evidence,"installer");
            }
        }
        private static Dictionary<string,object> ProgressState(int stage,DateTimeOffset start,bool finished=false){return new Dictionary<string,object>{{"state","connecting"},{"phase",stage==0?"tools":stage==1?"tunnel":"routes"},{"stage",stage},{"title",stage==0?"正在准备连接":stage==1?"正在连接 VPN":"正在启用分流"},{"site_name","03.国内专线-深圳节点"},{"detail",stage==0?"正在检查连接资源":stage==1?"正在建立 VPN 连接":"正在应用分流规则"},{"progress",stage==0?15:stage==1?55:85},{"activity",stage==0?"正在检查 VPN 组件 · 隔离界面示例":stage==1?"正在与服务器建立 TLS 连接 · 隔离界面示例":"正在配置 TUN 接口及国内路由 · 隔离界面示例"},{"started_at",start.ToString("o")},{"finished",finished}};}
        private static Dictionary<string,object> ProgressRequest(string root,string directory){Directory.CreateDirectory(directory);return new Dictionary<string,object>{{"asset_root",root},{"state_path",Path.Combine(directory,"state.json")},{"cancel_path",Path.Combine(directory,"cancel.json")},{"log_dir",directory}};}
        private static ConnectionProgressForm ProgressFixtureForm(string root,string evidence){
            var request=ProgressRequest(root,Path.Combine(evidence,"progress-fixtures",Guid.NewGuid().ToString("N")));var start=DateTimeOffset.Parse("2026-10-12T01:00:00Z");
            File.WriteAllText((string)request["state_path"],Json.Codec.Serialize(ProgressState(1,start)));return new ConnectionProgressForm(request);
        }
        private static bool PressProgressEscape(ConnectionProgressForm form){
            var args=new object[]{Message.Create(form.Handle,0x100,new IntPtr((int)Keys.Escape),IntPtr.Zero),Keys.Escape};
            return (bool)typeof(ConnectionProgressForm).GetMethod("ProcessCmdKey",System.Reflection.BindingFlags.Instance|System.Reflection.BindingFlags.NonPublic).Invoke(form,args);
        }
        private static void ConnectionProgressChecks(string root,string evidence){
            var request=ProgressRequest(root,Path.Combine(evidence,"progress-controls"));string statePath=(string)request["state_path"],cancelPath=(string)request["cancel_path"];
            var start=DateTimeOffset.Parse("2026-10-12T01:00:00Z");
            using(var form=(ConnectionProgressForm)Program.Create("connection-progress",request)){
                form.Show();Application.DoEvents();
                Check(form.TitleLabel.Text.Contains("准备")&&!form.Notice.Visible&&!File.Exists(cancelPath),"progress must show preparation before the first state file arrives");
                Check(form.Busy.Style==ProgressBarStyle.Continuous&&form.Busy.Value==0&&form.ActivityLabel.Text=="等待连接初始化","progress must start at zero without an animated marquee or elapsed timer");
                File.WriteAllText(statePath,Json.Codec.Serialize(ProgressState(0,start)));form.RefreshState();Render(form,Path.Combine(evidence,"connection-progress-preparing.png"));
                File.WriteAllText(statePath,Json.Codec.Serialize(ProgressState(1,start)));form.RefreshState();
                Check(form.TitleLabel.Text=="正在连接 VPN"&&form.SiteLabel.Text=="03.国内专线-深圳节点"&&form.Busy.Value==55&&form.ActivityLabel.Text.Contains("TLS 连接")&&!form.ActivityLabel.Text.Contains("秒"),"progress must display the supplied percent and actual activity instead of elapsed seconds");
                Check(form.StageLines[0].BackColor==Surface.Cyan&&form.StageNumbers[1].AccessibleName.Contains("当前阶段")&&form.StageNumbers[2].AccessibleName.Contains("尚未开始"),"progress must distinguish completed, current and pending stages");
                int logs=0;form.OpenLogDirectory=delegate(string path){logs++;Check(path==(string)request["log_dir"],"log action must use the supplied log directory");};form.OpenLog.PerformClick();Check(logs==1,"progress log button must request the real log directory");
                Render(form,Path.Combine(evidence,"connection-progress-connecting.png"));
                File.WriteAllText(statePath,Json.Codec.Serialize(ProgressState(2,start)));form.RefreshState();Check(form.TitleLabel.Text.Contains("分流")&&form.StageLines.All(p=>p.BackColor==Surface.Cyan),"split activation must advance the third stage");
                Check(form.Busy.Value==85&&form.ActivityLabel.Text.Contains("TUN 接口")&&form.Busy.AccessibleName.Contains("85%"),"supplied progress and activity must update across stage changes");
                Render(form,Path.Combine(evidence,"connection-progress-split.png"));
                var withoutSplit=ProgressState(2,start);withoutSplit["split_enabled"]=false;withoutSplit["title"]="正在完成连接";withoutSplit["detail"]="正在确认连接可用";withoutSplit["activity"]="正在确认 VPN 隧道和默认路由 · 隔离界面示例";File.WriteAllText(statePath,Json.Codec.Serialize(withoutSplit));form.RefreshState();
                Check(form.StageLabels[2].Text=="完成连接"&&form.TitleLabel.Text=="正在完成连接"&&!form.StageNumbers[2].AccessibleName.Contains("分流"),"disabled split mode must complete the connection without claiming to enable split routing");Render(form,Path.Combine(evidence,"connection-progress-without-split.png"));
                File.WriteAllText(statePath,Json.Codec.Serialize(ProgressState(2,start)));form.RefreshState();Check(form.StageLabels[2].Text=="启用分流","omitted split-enabled state must keep the existing split activation semantics");
                var malformedSplit=ProgressState(2,start);malformedSplit["split_enabled"]="false";File.WriteAllText(statePath,Json.Codec.Serialize(malformedSplit));form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("分流状态无效"),"a present split-enabled value with an invalid type must fail visibly");File.WriteAllText(statePath,Json.Codec.Serialize(ProgressState(2,start)));form.RefreshState();
                form.Cancel.PerformClick();Check(Json.Flag(Json.Read(File.ReadAllText(cancelPath)),"cancel")&&form.Visible&&!form.Cancel.Enabled&&!form.OpenLog.Enabled&&form.TitleLabel.Text=="正在取消连接…","cancel must write its request and keep the window open until cleanup finishes");
                form.RefreshState();Check(form.ActivityLabel.Text=="取消请求已发送，等待停止连接"&&form.Busy.Value==85,"polling an unchanged backend activity after cancellation must retain the cancellation notice");
                File.SetLastWriteTimeUtc(cancelPath,new DateTime(2026,1,1,0,0,0,DateTimeKind.Utc));var written=File.GetLastWriteTimeUtc(cancelPath);form.Close();bool consumed=PressProgressEscape(form);
                Check(consumed&&form.Visible&&File.GetLastWriteTimeUtc(cancelPath)==written,"close and Escape must not duplicate a pending cancel or close the window early");
                var cleanup=ProgressState(2,start);cleanup["activity"]="正在停止 VPN 进程并还原路由 · 隔离界面示例";cleanup["progress"]=90;File.WriteAllText(statePath,Json.Codec.Serialize(cleanup));form.RefreshState();Check(form.TitleLabel.Text=="正在取消连接…"&&form.ActivityLabel.Text.Contains("还原路由")&&form.Busy.Value==90,"later state polls must retain cancellation while showing actual cleanup activity");Render(form,Path.Combine(evidence,"connection-progress-cancelling.png"));
                File.WriteAllText(statePath,Json.Codec.Serialize(ProgressState(2,start,true)));form.RefreshState();Check(!form.Visible&&File.GetLastWriteTimeUtc(cancelPath)==written,"finished cleanup must close without issuing another cancel");
            }
            var complete=ProgressRequest(root,Path.Combine(evidence,"progress-complete"));File.WriteAllText((string)complete["state_path"],Json.Codec.Serialize(ProgressState(2,start)));
            using(var form=new ConnectionProgressForm(complete)){form.Show();Application.DoEvents();File.WriteAllText((string)complete["state_path"],Json.Codec.Serialize(ProgressState(2,start,true)));form.RefreshState();Check(!form.Visible&&!File.Exists((string)complete["cancel_path"]),"normal completion must close without cancelling the connection");}
            var closing=ProgressRequest(root,Path.Combine(evidence,"progress-close"));
            using(var form=new ConnectionProgressForm(closing)){form.Show();Application.DoEvents();form.Close();Check(form.Visible&&Json.Flag(Json.Read(File.ReadAllText((string)closing["cancel_path"])),"cancel"),"native window close must request cancellation and wait");form.Apply(ProgressState(0,start,true));}
            var escaping=ProgressRequest(root,Path.Combine(evidence,"progress-escape"));
            using(var form=new ConnectionProgressForm(escaping)){form.Show();Application.DoEvents();Check(PressProgressEscape(form)&&form.Visible&&Json.Flag(Json.Read(File.ReadAllText((string)escaping["cancel_path"])),"cancel"),"Escape must request cancellation and wait");form.Apply(ProgressState(0,start,true));}
            var errors=ProgressRequest(root,Path.Combine(evidence,"progress-errors"));string errorState=(string)errors["state_path"];File.WriteAllText(errorState,"{bad-progress-state");
            using(var form=new ConnectionProgressForm(errors)){
                form.Show();Application.DoEvents();Check(form.Notice.Visible&&form.Notice.Text.Contains("格式无效")&&form.Cancel.Enabled,"invalid progress data must be visible while cancellation remains available");
                Render(form,Path.Combine(evidence,"connection-progress-state-error.png"));
                File.WriteAllText(errorState,Json.Codec.Serialize(ProgressState(1,start)));form.RefreshState();Check(!form.Notice.Visible&&form.TitleLabel.Text=="正在连接 VPN","valid progress data must recover after a read error");
                File.WriteAllText(errorState,"null");form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("格式无效"),"a present null state must fail visibly instead of appearing to wait for a missing file");File.WriteAllText(errorState,Json.Codec.Serialize(ProgressState(1,start)));form.RefreshState();
                foreach(object invalidProgress in new object[]{-1,101,"50",50.5,true,null}){var invalid=ProgressState(1,start);invalid["progress"]=invalidProgress;File.WriteAllText(errorState,Json.Codec.Serialize(invalid));form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("进度无效")&&form.Busy.Value==55,"invalid progress must fail visibly and preserve the last valid percent");}
                var missingProgress=ProgressState(1,start);missingProgress.Remove("progress");File.WriteAllText(errorState,Json.Codec.Serialize(missingProgress));form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("进度无效"),"missing progress must not invent a percentage");Render(form,Path.Combine(evidence,"connection-progress-invalid-progress.png"));
                foreach(object invalidActivity in new object[]{null," ",55}){var invalid=ProgressState(1,start);invalid["activity"]=invalidActivity;File.WriteAllText(errorState,Json.Codec.Serialize(invalid));form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("活动说明缺失"),"invalid activity must fail visibly instead of falling back to a timer");}
                var missingActivity=ProgressState(1,start);missingActivity.Remove("activity");File.WriteAllText(errorState,Json.Codec.Serialize(missingActivity));form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("活动说明缺失"),"missing activity must fail visibly");Render(form,Path.Combine(evidence,"connection-progress-missing-activity.png"));
                foreach(int percent in new[]{0,100}){var boundary=ProgressState(1,start);boundary["progress"]=percent;boundary.Remove("started_at");File.WriteAllText(errorState,Json.Codec.Serialize(boundary));form.RefreshState();Check(!form.Notice.Visible&&form.Busy.Value==percent&&form.ActivityLabel.Visible,"progress boundaries must be valid without a start timestamp");}
                string longActivity="正在接收服务器认证响应、协商 VPN 参数并检查网络接口，等待本次真实组件操作完成 · 隔离界面示例";var longState=ProgressState(1,start);longState["activity"]=longActivity;File.WriteAllText(errorState,Json.Codec.Serialize(longState));form.RefreshState();var activityTip=(ToolTip)typeof(ConnectionProgressForm).GetField("tip",System.Reflection.BindingFlags.Instance|System.Reflection.BindingFlags.NonPublic).GetValue(form);Check(form.ActivityLabel.AutoEllipsis&&form.ActivityLabel.Text==longActivity&&activityTip.GetToolTip(form.ActivityLabel)==longActivity,"long real activity must remain available in the native tooltip without changing the supplied text");Render(form,Path.Combine(evidence,"connection-progress-long-activity.png"));
                File.WriteAllText(errorState,Json.Codec.Serialize(ProgressState(1,start)));form.RefreshState();
                form.OpenLogDirectory=delegate(string path){throw new System.ComponentModel.Win32Exception(5);};form.OpenLog.PerformClick();form.RefreshState();Check(form.Notice.Visible&&form.Notice.Text.Contains("无法打开日志文件夹"),"a log launch failure must stay visible through the next state poll");
                var cancel=form.RequestCancel;form.RequestCancel=delegate{throw new IOException("隔离写入失败");};form.Cancel.PerformClick();Check(form.Cancel.Enabled&&form.OpenLog.Enabled&&!File.Exists((string)errors["cancel_path"])&&form.Notice.Text.Contains("取消请求未发送"),"a failed cancel write must be visible and allow retry");
                form.ReadState=delegate{throw new UnauthorizedAccessException("隔离读取失败");};form.RefreshState();form.OpenLogDirectory=delegate(string path){};form.OpenLog.PerformClick();Check(form.Notice.Visible&&form.Notice.Text.Contains("读取失败"),"state access failure must be shown after the operation error clears");
                Render(form,Path.Combine(evidence,"connection-progress-operation-error.png"));
                form.RequestCancel=cancel;form.Cancel.PerformClick();Check(!form.Cancel.Enabled&&File.Exists((string)errors["cancel_path"]),"cancel retry must write a request after the write error is resolved");form.Apply(ProgressState(1,start,true));
            }
            var failedRequest=ProgressRequest(root,Path.Combine(evidence,"progress-failed"));
            using(var form=new ConnectionProgressForm(failedRequest)){
                form.Show();Application.DoEvents();var failure=ProgressState(2,start);failure["state"]="degraded";failure["title"]="连接部分就绪，分流异常";failure["detail"]="路由应用未完成";failure["error_code"]="route_apply_failed";failure["error_action"]="查看日志并检查路由，再重试连接";form.Apply(failure);
                Check(form.Visible&&form.Retry.Visible&&form.Retry.Enabled&&form.Cancel.Text=="关闭"&&form.OpenLog.Enabled&&form.Busy.Value==85&&form.Notice.Text.Contains("检查路由"),"partial failure must retain the last real milestone and expose retry, logs and close");
                Render(form,Path.Combine(evidence,"connection-progress-failed.png"));form.Retry.PerformClick();Check(!form.Visible&&Json.Flag(Json.Read(File.ReadAllText((string)failedRequest["cancel_path"])),"retry"),"failure retry must send an explicit retry decision");
            }
            var closedFailure=ProgressRequest(root,Path.Combine(evidence,"progress-failure-close"));
            using(var form=new ConnectionProgressForm(closedFailure)){form.Show();Application.DoEvents();var failure=ProgressState(1,start);failure["state"]="error";form.Apply(failure);form.Close();Check(!form.Visible&&!File.Exists((string)closedFailure["cancel_path"]),"closing a failure must not disconnect an existing VPN");}
            Console.WriteLine("PASS: connection progress percent, actual activity, cancellation, completion and visible errors");
        }
        private static void WaitForInstaller(System.Threading.Tasks.Task task){
            var clock=System.Diagnostics.Stopwatch.StartNew();
            while(!task.IsCompleted&&clock.ElapsedMilliseconds<10000){Application.DoEvents();System.Threading.Thread.Sleep(5);}
            Check(task.IsCompleted,"isolated installer task did not complete");task.GetAwaiter().GetResult();Application.DoEvents();
        }
        private static void InstallerChecks(string root,string evidence){
            string directory=Path.Combine(evidence,"installer-fixture-target");
            var request=new Dictionary<string,object>{{"asset_root",root},{"installer_path",System.Diagnostics.Process.GetCurrentProcess().MainModule.FileName},{"default_install_dir",directory}};
            string[] expected={"--prepare-overwrite","--install-payload","--has-bundled-tun-tools","--create-shortcuts","--write-install-state"};
            using(var form=new InstallerForm(request)){
                var commands=new List<KeyValuePair<string,string>>();System.Diagnostics.ProcessStartInfo started=null;int errors=0;
                form.RunInstallerCommand=delegate(string action,string target){commands.Add(new KeyValuePair<string,string>(action,target));return 0;};form.StartInstalledProgram=delegate(System.Diagnostics.ProcessStartInfo info){started=info;};form.ShowInstallationError=delegate(string message){errors++;};
                form.Show();Application.DoEvents();WaitForInstaller(form.Install());
                Check(!form.Visible&&errors==0,"successful installation must close without an extra confirmation or error dialog");
                Check(commands.Select(c=>c.Key).SequenceEqual(expected)&&commands.All(c=>c.Value==directory),"installation must run the required command sequence against its selected directory");
                Check(started!=null&&started.FileName==Path.Combine(directory,"anyconnect-split.exe")&&started.WorkingDirectory==directory&&started.UseShellExecute,"successful installation must start the installed program in its install directory");
            }
            using(var form=new InstallerForm(request)){
                int commands=0,started=0;var errors=new List<string>();form.RunInstallerCommand=delegate(string action,string target){commands++;return 0;};form.StartInstalledProgram=delegate(System.Diagnostics.ProcessStartInfo info){started++;throw new InvalidOperationException("隔离启动失败");};form.ShowInstallationError=delegate(string message){errors.Add(message);};
                form.Show();Application.DoEvents();WaitForInstaller(form.Install());
                Check(form.Visible&&errors.SequenceEqual(new[]{"隔离启动失败"})&&commands==5&&started==1,"launch failure must retain the installer and clearly report its failure");
                Check(Descendants(form).OfType<Button>().All(b=>b.Enabled)&&Descendants(form).OfType<TextBox>().Single().Enabled,"failed installation must restore actions so the user can retry");Render(form,Path.Combine(evidence,"installer-launch-error.png"));
                form.StartInstalledProgram=delegate(System.Diagnostics.ProcessStartInfo info){started++;};WaitForInstaller(form.Install());Check(!form.Visible&&started==2&&commands==10&&errors.Count==1,"retry after a launch failure must be able to complete and close");
            }
            using(var entered=new System.Threading.ManualResetEvent(false))using(var release=new System.Threading.ManualResetEvent(false))using(var form=new InstallerForm(request)){
                int commands=0,started=0,errors=0;form.RunInstallerCommand=delegate(string action,string target){System.Threading.Interlocked.Increment(ref commands);if(action=="--prepare-overwrite"){entered.Set();if(!release.WaitOne(10000))throw new InvalidOperationException("隔离门闩超时");}return 0;};form.StartInstalledProgram=delegate(System.Diagnostics.ProcessStartInfo info){started++;};form.ShowInstallationError=delegate(string message){errors++;};
                form.Show();Application.DoEvents();var install=form.Install();
                try{
                    Check(entered.WaitOne(5000),"the first fake installer command must enter the isolated gate");Application.DoEvents();
                    Check(form.Visible&&Descendants(form).OfType<Button>().All(b=>!b.Enabled)&&!Descendants(form).OfType<TextBox>().Single().Enabled,"working installation must disable all mutation and close actions");
                    form.Close();Check(form.Visible&&!install.IsCompleted,"native window close must be rejected while installation is working");
                    var duplicate=form.Install();Check(duplicate.IsCompleted&&commands==1,"a duplicate installation request must not run another command while busy");Render(form,Path.Combine(evidence,"installer-working.png"));
                }finally{release.Set();}
                WaitForInstaller(install);Check(!form.Visible&&started==1&&errors==0&&commands==5,"installation must close after the gated fake work completes");
            }
            using(var form=new InstallerForm(request)){
                int commands=0,started=0;string error=null;form.RunInstallerCommand=delegate(string action,string target){commands++;return 7;};form.StartInstalledProgram=delegate(System.Diagnostics.ProcessStartInfo info){started++;};form.ShowInstallationError=delegate(string message){error=message;};form.Show();Application.DoEvents();WaitForInstaller(form.Install());
                Check(form.Visible&&commands==1&&started==0&&error!=null&&error.Contains("退出码 7"),"failed installer command must stop before later commands or program launch");form.Close();
            }
            Check(!Directory.Exists(directory),"fake installation must not create or overwrite an install directory");
            Console.WriteLine("PASS: isolated installer auto-close, command sequence, launch failure retry and working interlock");
        }
        private static void TrafficChecks(){
            var s=new TrafficSampler();s.Accept(new TrafficCounter{Id="a",Name="fixture",Received=100,Sent=50},0);
            Check(!s.Available&&s.Samples.Count==0,"first sample must not be a speed");
            s.Accept(new TrafficCounter{Id="a",Name="fixture",Received=3100,Sent=550},2);Check(s.Download==1500&&s.Upload==250,"elapsed-time rate");
            s.Accept(new TrafficCounter{Id="a",Name="fixture",Received=3100,Sent=550},3);Check(s.Available&&s.Download==0,"zero traffic is available");
            s.Accept(new TrafficCounter{Id="b",Name="fixture",Received=900000,Sent=5000},4);Check(!s.Available&&s.Samples.Count==0,"adapter switch baseline");
            s.Accept(new TrafficCounter{Id="b",Name="fixture",Received=5,Sent=1},5);Check(!s.Available,"counter reset");
            s.Accept(new TrafficCounter{Id="b",Name="fixture",Received=10,Sent=2},20);Check(!s.Available,"suspend gap");
            for(int i=21;i<150;i++)s.Accept(new TrafficCounter{Id="b",Name="fixture",Received=i*100,Sent=i*10},i);
            Check(s.Samples.Count==61&&s.Samples.Last().Time-s.Samples.First().Time==60,"bounded 60-second history");
            Check(TrafficSampler.Format(0)=="0 B/s"&&TrafficSampler.Format(1250000)=="1.25 MB/s","speed units");
            s.Reset("unavailable");Check(!s.Available&&s.Samples.Count==0,"error clears stale values");
            using(var panel=new TrafficPanel()){panel.ReadCounter=delegate(int index){throw new NetworkInformationException();};panel.Tick(4);Check(panel.Download.Text=="—"&&panel.Notice.Text.Contains("暂不可用"),"sampling failure must not show zero");}
            var nic=NetworkInterface.GetAllNetworkInterfaces().FirstOrDefault(n=>n.OperationalStatus==OperationalStatus.Up&&n.Supports(NetworkInterfaceComponent.IPv4)&&(n.NetworkInterfaceType==NetworkInterfaceType.Ethernet||n.NetworkInterfaceType==NetworkInterfaceType.Wireless80211));
            if(nic!=null){int index=nic.GetIPProperties().GetIPv4Properties().Index;var a=TrafficReader.Read(index);System.Threading.Thread.Sleep(1100);var b=TrafficReader.Read(index);Check(a.Id==b.Id&&b.Received>=a.Received&&b.Sent>=a.Sent,"live NIC counters");Console.WriteLine("PASS: read-only live NIC sample");}
            else Console.WriteLine("SKIP: no active Ethernet/Wi-Fi interface for live sample");
        }
        private static ProcessTrafficSnapshot ProcessFixture(){
            var sample=new ProcessTrafficSnapshot {Available=true,Message="示例数据 · 非当前实际流量"};
            sample.Rows.AddRange(new[]{
                new ProcessTrafficRow {Name="chrome.exe",ProcessId=4120,Upload=12000,Download=520000},
                new ProcessTrafficRow {Name="msedge.exe",ProcessId=6832,Upload=8400,Download=240000},
                new ProcessTrafficRow {Name="OneDrive.exe",ProcessId=9504,Upload=60000,Download=110000},
                new ProcessTrafficRow {Name="WeChat.exe",ProcessId=12448,Upload=10000,Download=40000},
                new ProcessTrafficRow {Name="steam.exe",ProcessId=8760,Upload=5000,Download=25000},
                new ProcessTrafficRow {Name="svchost.exe",ProcessId=1468,Upload=3000,Download=3700}
            });return sample;
        }
        private static ProcessTrafficForm ProcessFixtureForm(string root,string remarkFile=null){
            var form=new ProcessTrafficForm(root,remarkFile??Path.Combine(root,"process-remarks-fixture.json"));form.StartSource=delegate{return true;};form.ReadSource=ProcessFixture;form.StopSource=delegate{};form.RefreshEnabled=false;return form;
        }
        private static void ClickSpeedHeader(ProcessTrafficForm form,string name){
            int column=form.Items.Columns[name].Index;
            // Dispatch the control's actual header-click event, not the sort helper directly.
            typeof(DataGridView).GetMethod("OnColumnHeaderMouseClick",System.Reflection.BindingFlags.Instance|System.Reflection.BindingFlags.NonPublic)
                .Invoke(form.Items,new object[]{new DataGridViewCellMouseEventArgs(column,-1,0,0,new MouseEventArgs(MouseButtons.Left,1,0,0,0))});
        }
        private static int FirstProcess(ProcessTrafficForm form){return Convert.ToInt32(form.Items.Rows[0].Tag);}
        private static string ProcessRemark(ProcessTrafficForm form,int pid){return Convert.ToString(form.Items.Rows.Cast<DataGridViewRow>().Single(r=>Convert.ToInt32(r.Tag)==pid).Cells["remark"].Value);}
        private static void ProcessRemarkChecks(string root,string evidence){
            string directory=Path.Combine(evidence,"process-remarks");Directory.CreateDirectory(directory);
            string cache=Path.Combine(directory,"identity.json");int resolutions=0;
            var store=new ProcessRemarkStore(cache);store.ResolveRemark=delegate(string path,string name){resolutions++;return name=="unknown"?"":"隔离识别备注";};
            Check(store.Get(@"C:\隔离测试\浏览器\client.exe","client.exe")=="隔离识别备注"&&store.Get(@"c:\隔离测试\浏览器\CLIENT.exe","client.exe")=="隔离识别备注"&&resolutions==1,"cached identity must avoid repeated resolution");
            Check(store.Get(null,"unknown.exe")==""&&store.Get(null,"unknown.exe")==""&&resolutions==2,"unknown result must be cached without an invented description");
            var reloaded=new ProcessRemarkStore(cache);reloaded.ResolveRemark=delegate(string path,string name){resolutions++;return "不应重新识别";};
            Check(reloaded.Get(@"C:\隔离测试\浏览器\client.exe","client.exe")=="隔离识别备注"&&reloaded.Get(null,"unknown.exe")==""&&resolutions==2,"persisted positive and empty results must be reused after reopening");
            store.Set(@"C:\隔离测试\浏览器\client.exe","client.exe"," 浏览器下载 ");store.Set(@"C:\隔离测试\同步\client.exe","client.exe","云盘同步");
            Check(new ProcessRemarkStore(cache).Get(@"C:\隔离测试\浏览器\client.exe","client.exe")=="浏览器下载"&&new ProcessRemarkStore(cache).Get(@"C:\隔离测试\同步\client.exe","client.exe")=="云盘同步","same-name executables at different paths must retain distinct remarks");
            var sample=new ProcessTrafficSnapshot {Available=true,Message="隔离备注测试 · 非当前实际流量"};
            sample.Rows.Add(new ProcessTrafficRow{Name="client.exe",ExecutablePath=@"C:\隔离测试\浏览器\client.exe",ProcessId=1234567,Upload=70000,Download=520000});
            sample.Rows.Add(new ProcessTrafficRow{Name="client.exe",ExecutablePath=@"C:\隔离测试\同步\client.exe",ProcessId=7654321,Upload=90000,Download=230000});
            using(var form=ProcessFixtureForm(root,cache)){
                form.ReadSource=delegate{return sample;};form.Show();Application.DoEvents();
                Check(ProcessRemark(form,1234567)=="浏览器下载"&&ProcessRemark(form,7654321)=="云盘同步"&&form.EditButton.Enabled,"remarks must be visible next to distinct process identities");
                int edits=0;form.EditRemark=delegate(ProcessTrafficRow row,string current){edits++;Check(row.ProcessId==1234567&&current=="浏览器下载","editing must target the selected process and existing remark");return "我的浏览器";};
                form.EditButton.PerformClick();Check(edits==1&&ProcessRemark(form,1234567)=="我的浏览器"&&form.RemarkNotice.Text.Contains("已保存"),"edit button must persist and display a Chinese remark");
                Check(new ProcessRemarkStore(cache).Get(@"C:\隔离测试\浏览器\client.exe","client.exe")=="我的浏览器","editing must write a reusable cache");
                string saved=File.ReadAllText(cache);form.EditRemark=delegate(ProcessTrafficRow row,string current){return null;};form.EditButton.PerformClick();
                Check(File.ReadAllText(cache)==saved&&ProcessRemark(form,1234567)=="我的浏览器","cancelled editing must not change cached or displayed remarks");
                form.EditRemark=delegate(ProcessTrafficRow row,string current){edits++;return "双击后的中文备注";};
                typeof(DataGridView).GetMethod("OnCellDoubleClick",System.Reflection.BindingFlags.Instance|System.Reflection.BindingFlags.NonPublic).Invoke(form.Items,new object[]{new DataGridViewCellEventArgs(form.Items.Columns["remark"].Index,0)});
                Check(edits==2&&ProcessRemark(form,1234567)=="双击后的中文备注","double-click must open editing for the selected process");
                ClickSpeedHeader(form,"upload");Check(FirstProcess(form)==7654321&&ProcessRemark(form,1234567)=="双击后的中文备注","remarks must stay attached to identity while sorting");
                Render(form,Path.Combine(evidence,"process-traffic-remarks.png"));form.Close();
            }
            sample.Rows[0].ProcessId=2222222;
            using(var form=ProcessFixtureForm(root,cache)){form.ReadSource=delegate{return sample;};form.Show();Application.DoEvents();Check(ProcessRemark(form,2222222)=="双击后的中文备注","process restart with a new PID must reuse the executable remark");form.Close();}
            using(var form=ProcessFixtureForm(root,Path.Combine(directory,"name-only.json"))){
                form.Show();Application.DoEvents();Check(ProcessRemark(form,4120).Contains("浏览器")&&ProcessRemark(form,4120).Contains("按程序名识别")&&ProcessRemark(form,12448).Contains("微信"),"known name-only descriptions must show their identification limit: 4120=["+ProcessRemark(form,4120)+"] 12448=["+ProcessRemark(form,12448)+"] notice=["+form.RemarkNotice.Text+"]");
                var unknown=new ProcessTrafficSnapshot {Available=true,Message="隔离测试"};unknown.Rows.Add(new ProcessTrafficRow{Name="unknown.exe",ProcessId=1});form.Apply(unknown);
                Check(ProcessRemark(form,1)=="待备注"&&form.EditButton.Enabled,"unknown executable must invite a manual remark without fabricating one");
                unknown.Rows[0].Name="进程名称不可读";form.Apply(unknown);Check(ProcessRemark(form,1)=="身份不可读"&&!form.EditButton.Enabled,"unreadable identity must disable editing");form.Close();
            }
            string damaged=Path.Combine(directory,"damaged.json");File.WriteAllText(damaged,"{invalid-cache");
            using(var form=ProcessFixtureForm(root,damaged)){form.Show();Application.DoEvents();Check(!form.EditButton.Enabled&&form.RemarkNotice.Text.Contains("不可用")&&form.Items.Rows.Cast<DataGridViewRow>().All(r=>Convert.ToString(r.Cells["remark"].Value)=="备注不可用"),"damaged cache must explain failure and avoid fabricated remarks");Check(form.Items.Rows.Count==6&&FirstProcess(form)==4120&&Convert.ToString(form.Items.Rows[0].Cells["download"].Value)=="520.0 KB/s","damaged remarks must not hide actual process speeds");Check(File.ReadAllText(damaged)=="{invalid-cache","damaged cache must be preserved");Render(form,Path.Combine(evidence,"process-remarks-cache-error.png"));form.Close();}
            using(var form=ProcessFixtureForm(root,cache)){
                form.ReadSource=delegate{return sample;};form.Show();Application.DoEvents();string saved=File.ReadAllText(cache);form.EditRemark=delegate(ProcessTrafficRow row,string current){return "写入失败不应显示";};
                using(var locked=new FileStream(cache,FileMode.Open,FileAccess.Read,FileShare.Read))form.EditButton.PerformClick();
                Check(form.RemarkNotice.Text.Contains("保存失败")&&form.RemarkNotice.ForeColor==Surface.Amber&&File.ReadAllText(cache)==saved,"write failure must be visible and preserve the original file");
                form.Apply(sample);Check(ProcessRemark(form,2222222)=="双击后的中文备注"&&!Directory.GetFiles(directory,"*.tmp").Any(),"failed save must retain the previous remark and clean its temporary file");Render(form,Path.Combine(evidence,"process-remarks-save-error.png"));form.Close();
            }
            string editingCache=Path.Combine(directory,"editing-conflict.json");
            using(var form=ProcessFixtureForm(root,editingCache)){
                form.RefreshEnabled=true;form.Show();Application.DoEvents();
                var refreshTimer=(Timer)typeof(ProcessTrafficForm).GetField("timer",System.Reflection.BindingFlags.Instance|System.Reflection.BindingFlags.NonPublic).GetValue(form);
                Check(refreshTimer.Enabled,"live fixture refresh must run before editing");
                form.EditRemark=delegate(ProcessTrafficRow row,string current){
                    Check(!refreshTimer.Enabled,"live refresh must pause while the remark editor is open");
                    File.WriteAllText(editingCache,"{externally-damaged-cache");var refreshed=new ProcessTrafficSnapshot {Available=true,Message="隔离编辑冲突测试"};
                    refreshed.Rows.Add(new ProcessTrafficRow{Name="new-unknown.exe",ProcessId=987654,Download=1500});form.Apply(refreshed);return "不可保存的编辑备注";
                };
                // Invoke directly so a regression cannot be swallowed by the button's MessageBox handler.
                form.EditSelectedRemark();
                Check(!form.EditButton.Enabled&&form.RemarkNotice.Text.Contains("保存失败")&&ProcessRemark(form,987654)=="备注不可用"&&File.ReadAllText(editingCache)=="{externally-damaged-cache","cache failure during editing must preserve the file and fail visibly without crashing");
                Check(refreshTimer.Enabled,"live refresh must resume after the editor returns even when caching fails");form.Close();
            }
            using(var form=new ProcessRemarkForm(root,sample.Rows[0],"原有中文备注")){form.Show();Application.DoEvents();Check(form.Input.Text=="原有中文备注"&&form.Input.MaxLength==200&&form.AcceptButton==form.Save&&form.CancelButton==form.Cancel,"remark editor must show the current note with native save/cancel bindings");form.Input.Text=" 我的下载程序 ";Render(form,Path.Combine(evidence,"process-remark-editor.png"));form.Save.PerformClick();Check(form.DialogResult==DialogResult.OK&&form.Value=="我的下载程序","remark editor save must return trimmed text");form.Close();}
            using(var form=new ProcessRemarkForm(root,sample.Rows[0],"原有中文备注")){form.Show();Application.DoEvents();form.Input.Text="取消后的输入";form.Cancel.PerformClick();Check(form.DialogResult==DialogResult.Cancel,"remark editor cancel must not confirm changed text");form.Close();}
            Console.WriteLine("PASS: Chinese process remarks, persistent cache, identity separation, editing and explicit failures");
        }
        private static void ProcessTrafficChecks(string root,string evidence,Dictionary<string,object> input){
            int starts=0,stops=0;
            using(var form=ProcessFixtureForm(root)){
                form.StartSource=delegate{starts++;return true;};form.StopSource=delegate{stops++;};
                form.Show();Application.DoEvents();
                Check(starts==1&&FirstProcess(form)==4120,"process viewer must start once and sort download descending");
                Check(form.Items.Columns["download"].HeaderCell.SortGlyphDirection==SortOrder.Descending,"download sort indicator");
                Check(TextRenderer.MeasureText("1234567",form.Items.Columns["pid"].DefaultCellStyle.Font).Width+12<form.Items.Columns["pid"].Width,"full PID must remain readable");
                Render(form,Path.Combine(evidence,"process-traffic-download.png"));
                ClickSpeedHeader(form,"upload");Check(FirstProcess(form)==9504&&form.Order.Descending,"upload header must sort upload descending");
                Check(form.Items.Columns["upload"].HeaderCell.SortGlyphDirection==SortOrder.Descending&&form.Items.Columns["download"].HeaderCell.SortGlyphDirection==SortOrder.None,"one active sort indicator");
                Render(form,Path.Combine(evidence,"process-traffic-upload.png"));
                ClickSpeedHeader(form,"upload");Check(FirstProcess(form)==1468&&!form.Order.Descending,"second upload click must sort ascending");
                form.Apply(ProcessFixture());Check(FirstProcess(form)==1468&&form.Order.Column=="upload"&&!form.Order.Descending,"refresh must retain current sort");
                ClickSpeedHeader(form,"download");Check(FirstProcess(form)==4120&&form.Order.Descending,"new sort column must start descending");
                var units=new ProcessTrafficSnapshot {Available=true,Message="隔离测试"};
                units.Rows.Add(new ProcessTrafficRow{Name="same.exe",ProcessId=12,Download=950000});units.Rows.Add(new ProcessTrafficRow{Name="same.exe",ProcessId=11,Download=1200000});
                form.Apply(units);Check(form.Items.Rows.Count==2&&FirstProcess(form)==11,"same-name PIDs must remain separate and sort numeric speeds across units");
                Check(Convert.ToString(form.Items.Rows[0].Cells["download"].Value)=="1.20 MB/s","process viewer speed units");
                units.Rows[0].Download=1200000;form.Apply(units);Check(FirstProcess(form)==11,"equal speeds must use stable PID ordering");
                units.Rows[0].Download=0;units.Rows[1].Download=0;form.Apply(units);Check(Convert.ToString(form.Items.Rows[0].Cells["download"].Value)=="0 B/s","valid zero process speed");
                form.Apply(new ProcessTrafficSnapshot {Message="正在采样…"});Check(form.Items.Rows.Count==0&&form.Empty.Visible&&form.Empty.Text.Contains("采样"),"first sample must not show made-up speeds");
                form.Apply(new ProcessTrafficSnapshot {Message="进程网速采集需要管理员权限"});Check(form.Items.Rows.Count==0&&form.Notice.Text.Contains("管理员"),"failed sampling must clear stale speeds and explain failure");
                Render(form,Path.Combine(evidence,"process-traffic-unavailable.png"));
                form.Apply(new ProcessTrafficSnapshot {Available=true,Message="每秒更新"});Check(form.Empty.Visible&&form.Empty.Text.Contains("没有进程"),"empty process interval");
                Render(form,Path.Combine(evidence,"process-traffic-empty.png"));
                var partial=ProcessFixture();partial.Incomplete=true;partial.Message="采集发生丢失，速率可能偏低";form.Apply(partial);Check(form.Notice.ForeColor==Surface.Amber&&form.Notice.Text.Contains("丢失"),"incomplete sampling must be visible");
                var many=new ProcessTrafficSnapshot {Available=true,Message="隔离测试"};
                for(int i=1;i<=45;i++)many.Rows.Add(new ProcessTrafficRow{Name="test.exe",ProcessId=100000+i,Download=50000-i});
                form.Apply(many);form.Items.FirstDisplayedScrollingRowIndex=25;form.Apply(many);
                Check(form.Items.FirstDisplayedScrollingRowIndex==25,"live refresh must not jump away from scrolled processes");
                ClickSpeedHeader(form,"upload");Check(form.Items.FirstDisplayedScrollingRowIndex==0,"changing sort must reveal the highest-ranked row");
                form.CloseButton.PerformClick();Check(stops==1&&!form.Visible,"close must stop the collector");
            }
            Check(stops==1,"dispose must not stop a second time");
            using(var dashboard=new DashboardForm(input)){
                dashboard.Show();Application.DoEvents();int opened=0;
                dashboard.Traffic.OpenProcesses=delegate{using(var dialog=ProcessFixtureForm(root)){using(var close=new Timer {Interval=50}){close.Tick+=delegate{opened++;close.Stop();dialog.Close();};close.Start();dialog.ShowDialog(dashboard);}}};
                dashboard.Traffic.Processes.PerformClick();Check(opened==1,"network-panel entry must open the process dialog");
                Check(!Directory.Exists((string)input["command_dir"]),"process viewer must not issue VPN commands");dashboard.Close();
            }
            Console.WriteLine("PASS: process viewer sorting, refresh, PID separation, errors and lifecycle");
        }
        private static void MaintenanceChecks(string root,string evidence){
            var request=Json.Read("{\"preview\":{\"sources\":[\"C:/fixture/profile.xml\"],\"added\":[{\"name\":\"新增线路\",\"after\":\"vpn.example.invalid\"}],\"updated\":[{\"name\":\"修改线路\",\"before\":\"old.invalid\",\"after\":\"new.invalid\"}],\"unlisted\":[{}],\"protected\":[{}]}}");request["asset_root"]=root;
            using(var form=new ProfileSyncForm(request)){
                form.Show();Application.DoEvents();Check(form.Changes.Items.Count==2&&!form.ApplyButton.Enabled,"sync must start with all changes unchecked");
                Check(!Json.Flag(Json.Read(Json.Codec.Serialize(form.Result)),"ok"),"closing preview must not apply");
                form.Changes.Items[1].Checked=true;Application.DoEvents();Check(form.ApplyButton.Enabled,"checked changes enable apply");
                Render(form,Path.Combine(evidence,"node-sync-preview.png"));form.ApplySelection();
                var result=Json.Read(Json.Codec.Serialize(form.Result));Check(Json.Flag(result,"ok")&&Json.Strings(result,"names").SequenceEqual(new[]{"修改线路"}),"only checked nodes may be returned");
            }
            var report=new Dictionary<string,object>{{"asset_root",root},{"report","网络检查：DNS 成功，TCP 超时\n[已隐藏敏感字段所在行]"}};
            using(var form=new DiagnosticsForm(report)){form.Show();Application.DoEvents();Check(form.Preview.ReadOnly&&form.Preview.Text.Contains("TCP 超时")&&form.Save.Enabled,"diagnostic preview must retain failure and require explicit save");Render(form,Path.Combine(evidence,"diagnostics-preview.png"));form.Close();}
            foreach(float scale in new[]{1.25f,1.5f}){CheckScaledDialog(new ProfileSyncForm(request),scale,evidence,"node-sync");CheckScaledDialog(new DiagnosticsForm(report),scale,evidence,"diagnostics");}
        }
        // 命名管道命令通道：服务端在本进程里起一个 NamedPipeServerStream 代替主程序，
        // 验证管理台优先走管道、管道不可用或服务端拒绝时退回/报错的行为。
        private static void PipeWriterChecks(string evidence){
            string fallbackName="anyconnect-ui-nopipe-"+Guid.NewGuid().ToString("N");
            CommandWriter.PipeName=fallbackName;
            try{
                string pipeDir=Path.Combine(evidence,"pipe-commands");
                string pipeName="anyconnect-ui-pipe-"+Guid.NewGuid().ToString("N");
                CommandWriter.PipeName=pipeName;
                var delivered=System.Threading.Tasks.Task.Run(delegate{
                    using(var server=new System.IO.Pipes.NamedPipeServerStream(pipeName,System.IO.Pipes.PipeDirection.InOut,1)){
                        server.WaitForConnection();
                        var reader=new StreamReader(server,new UTF8Encoding(false));
                        var writer=new StreamWriter(server,new UTF8Encoding(false));
                        string line=reader.ReadLine();
                        writer.WriteLine("{\"ok\":true}");writer.Flush();
                        return line;
                    }
                });
                new CommandWriter(pipeDir).Write("view_log");
                string received=delivered.Result;
                Check(Json.Text(Json.Read(received),"action")=="view_log","pipe command must reach the server");
                Check(!Directory.Exists(pipeDir)||Directory.GetFiles(pipeDir,"*.json").Length==0,"a piped command must not also be written as a file");

                string rejectName="anyconnect-ui-reject-"+Guid.NewGuid().ToString("N");
                CommandWriter.PipeName=rejectName;
                var rejected=System.Threading.Tasks.Task.Run(delegate{
                    using(var server=new System.IO.Pipes.NamedPipeServerStream(rejectName,System.IO.Pipes.PipeDirection.InOut,1)){
                        server.WaitForConnection();
                        var reader=new StreamReader(server,new UTF8Encoding(false));
                        var writer=new StreamWriter(server,new UTF8Encoding(false));
                        reader.ReadLine();
                        writer.WriteLine("{\"ok\":false,\"error\":\"未知命令\"}");writer.Flush();
                    }
                });
                string rejectDir=Path.Combine(evidence,"reject-commands");
                bool threw=false;
                try{new CommandWriter(rejectDir).Write("not_a_command");}catch(InvalidOperationException){threw=true;}
                rejected.Wait();
                Check(threw,"a rejected command must surface the server error");
                Check(!Directory.Exists(rejectDir)||Directory.GetFiles(rejectDir,"*.json").Length==0,"a rejected command must not be retried through the file channel");

                CommandWriter.PipeName=fallbackName;
                string fileDir=Path.Combine(evidence,"fallback-commands");
                new CommandWriter(fileDir).Write("view_log");
                Check(Directory.GetFiles(fileDir,"*.json").Length==1,"an unavailable pipe must fall back to the command file");
            }finally{CommandWriter.PipeName=fallbackName;}
        }
        [STAThread] public static int Main(string[] args){
            try{
                Application.EnableVisualStyles();Application.SetCompatibleTextRenderingDefault(false);
                TrafficChecks();
                string root=args[0],evidence=args[1];Directory.CreateDirectory(evidence);
                PipeWriterChecks(evidence);
                DpiLayoutChecks(root,evidence);
                MaintenanceChecks(root,evidence);
                var input=new Dictionary<string,object>{{"asset_root",root},{"snapshot_path",Path.Combine(evidence,"state.json")},{"command_dir",Path.Combine(evidence,"commands")}};
                var state=Json.Read("{\"state\":\"connected\",\"phase\":\"connected\",\"status_text\":\"状态：TUN 分流已启用\",\"current_site\":\"测试线路\",\"split_mode\":\"domestic_direct\",\"split_tunnel_enabled\":true,\"backend\":\"openconnect_tun\",\"foreign_domains\":[\"example.com\"],\"foreign_cidrs\":[\"203.0.113.8/32\"]}");
                state["sites"]=new[]{"测试线路","日本 | 测试;节点","深圳"};
                File.WriteAllText((string)input["snapshot_path"],Json.Codec.Serialize(state));
                ProcessTrafficChecks(root,evidence,input);
                ProcessRemarkChecks(root,evidence);
                ConnectionProgressChecks(root,evidence);
                InstallerChecks(root,evidence);
                using(var f=new DashboardForm(input)){
                    f.Show();Application.DoEvents();state["connected_at"]=DateTimeOffset.UtcNow.AddSeconds(-65).ToString("o");state["network_health"]="网络检查通过";f.Apply(state);
                    Check(f.ConnectionSummary.Text.Contains("OpenConnect + TUN")&&f.ConnectionSummary.Text.Contains("1 分")&&f.ConnectionSummary.Text.Contains("网络检查通过"),"home must show backend, elapsed connection time and health");
                    state["connected_at"]=DateTimeOffset.UtcNow.AddSeconds(-125).ToString("o");f.RefreshElapsed();
                    Check(f.ConnectionSummary.Text.Contains("2 分"),"clock tick must keep the elapsed time fresh");
                    Check(f.Status.Text=="已连接"&&f.Disconnect.Visible&&!f.Reconnect.Visible,"connected state");
                    Check(f.Domestic.Checked&&!f.VPN.Checked,"domestic mode");
                    Check(!Directory.Exists((string)input["command_dir"]),"hydration emitted a command");
                    f.Page(true);f.SettingsPage.ScrollControlIntoView(f.RunDiagnostics);Application.DoEvents();Check(f.SyncProfiles.Enabled&&f.RunDiagnostics.Enabled,"maintenance entries should be available while connected");Render(f,Path.Combine(evidence,"guardian-settings.png"));f.Page(false);
                    Check(!f.SwitchSite.Enabled,"same site should not reconnect");
                    f.Sites.SelectedItem="日本 | 测试;节点";f.Apply(state);Check(Convert.ToString(f.Sites.SelectedItem)=="日本 | 测试;节点"&&f.SwitchSite.Enabled,"refresh must preserve pending choice");
                    f.ConfirmSite=delegate(string name){return false;};f.SwitchSite.PerformClick();Check(!Directory.Exists((string)input["command_dir"]),"cancel disconnected current site");
                    f.ConfirmSite=delegate(string name){return true;};f.SwitchSite.PerformClick();Check(!f.SwitchSite.Enabled&&!f.Disconnect.Enabled,"switch submission interlock");
                    int submitted=Directory.GetFiles((string)input["command_dir"],"*.json").Length;f.SubmitSite();Check(submitted==Directory.GetFiles((string)input["command_dir"],"*.json").Length,"duplicate switch emitted");
                    state["connection_busy"]=true;f.Apply(state);Check(!f.Sites.Enabled,"backend busy guard");state["connection_busy"]=false;state["current_site"]="日本 | 测试;节点";f.Apply(state);Check(f.Sites.Enabled&&!f.SwitchSite.Enabled,"switch completion");
                    state["state"]="recovering";state["connection_busy"]=true;state["can_disconnect"]=true;f.Apply(state);Check(f.Disconnect.Enabled&&f.Disconnect.Visible&&f.Disconnect.Text.Contains("取消"),"recovery must permit manual cancel and disconnect");state["state"]="connected";state["connection_busy"]=false;state["can_disconnect"]=false;f.Apply(state);
                    state["status_text"]="显示文案已变化";state["state"]="recovering";state["connection_busy"]=false;f.Apply(state);
                    Check(f.Status.Text=="正在恢复连接"&&f.Disconnect.Enabled&&f.Disconnect.Text.Contains("取消"),"machine recovery state must expose cancellation without parsing display text");
                    state["state"]="disconnecting";f.Apply(state);Check(f.Status.Text=="正在断开"&&!f.Disconnect.Enabled,"disconnecting must reject duplicate operations");
                    state["state"]="degraded";state["status_text"]="状态：VPN 已连接，部分路由未生效";state["error_code"]="route_apply_failed";state["error_action"]="检查路由后重新连接";f.Apply(state);Check(f.Status.Text=="分流异常"&&f.Hint.Text.Contains("检查路由")&&f.Retry.Visible&&f.Retry.Enabled,"degraded state must retain actionable partial failure");
                    Check(f.Hint.Text.Contains("route_apply_failed")&&f.Hint.Text.Contains("部分路由未生效")&&f.Retry.Right<=f.ConnectPage.ClientSize.Width,"error reason, code, action and retry must remain readable on the home page");Render(f,Path.Combine(evidence,"dashboard-degraded.png"));
                    state["state"]="connected";state["error_code"]="";state["error_action"]="";state["site_details"]=new object[]{new Dictionary<string,object>{{"name","日本 | 测试;节点"},{"same_entry_names",new[]{"深圳"}},{"latency_ms",42},{"latency_measured_at","2026-11-06T02:00:00Z"}},new Dictionary<string,object>{{"name","测试线路"}}};f.Apply(state);
                    Check(f.SiteEntry.Text.Contains("42 ms")&&f.SiteEntry.Text.Contains("深圳"),"site entry must show the last measured latency and same-entry aliases");
                    Render(f,Path.Combine(evidence,"dashboard-site-latency.png"));
                    string measuredSite=Convert.ToString(f.Sites.SelectedItem);f.Sites.SelectedItem="测试线路";Application.DoEvents();
                    Check(f.SiteEntry.Text.Contains("还没有测速记录"),"a site without a measurement must say so instead of showing 0 ms");
                    f.Sites.SelectedItem=measuredSite;Application.DoEvents();
                    state["site_details"]=new object[]{new Dictionary<string,object>{{"name","日本 | 测试;节点"},{"latency_unreachable",true},{"latency_measured_at",DateTime.UtcNow.ToString("o")}},new Dictionary<string,object>{{"name","测试线路"}}};f.Apply(state);
                    Check(f.SiteEntry.Text.Contains("未连通")&&!f.SiteEntry.Text.Contains(" ms"),"an unreachable measurement must say so instead of showing a latency");
                    int rulesOpened=0;f.OpenRules=delegate{rulesOpened++;};
                    state["open_rules_request"]="tray-request-1";state["open_rules_request_at"]=DateTime.UtcNow.ToString("o");f.Apply(state);Application.DoEvents();f.Apply(state);Application.DoEvents();
                    Check(rulesOpened==1,"a tray rules request must open the rules window exactly once");
                    state["open_rules_request"]="tray-request-old";state["open_rules_request_at"]=DateTime.UtcNow.AddMinutes(-5).ToString("o");f.Apply(state);Application.DoEvents();
                    Check(rulesOpened==1,"a stale tray rules request must not open the rules window");
                    state.Remove("open_rules_request");state.Remove("open_rules_request_at");f.OpenRules=delegate{};
                    f.QuickDomestic.Checked=true;f.ConfirmWebsite=delegate(WebsitePlan plan){throw new Exception("domestic rules must not invoke foreign website grouping");};f.QuickInput.Text="www.pinterest.com";f.QuickAdd.PerformClick();
                    Check(Directory.GetFiles((string)input["command_dir"],"*.json").Select(p=>Json.Read(File.ReadAllText(p))).Any(c=>Json.Text(c,"action")=="add_domestic_domain"&&Json.Text(c,"value")=="www.pinterest.com"),"domestic quick add command");f.QuickDomestic.Checked=false;
                    f.ConfirmWebsite=delegate(WebsitePlan plan){return "add_foreign_domain";};
                    f.QuickInput.Text="https://openapi.longbridge.com/path?q=1";f.QuickAdd.PerformClick();Check(f.QuickHint.Text.Contains("openapi.longbridge.com"),"URL add");
                    f.QuickInput.Text="example.com";f.QuickAdd.PerformClick();Check(f.QuickHint.Text.Contains("已在"),"duplicate domain");
                    f.QuickInput.Text="203.0.113.9";f.QuickAdd.PerformClick();Check(f.QuickHint.Text.Contains("/32"),"IPv4 add");
                    f.QuickInput.Text="https://example.org:8443/path";f.QuickAdd.PerformClick();Check(f.QuickHint.Text.Contains("example.org"),"URL port");
                    f.QuickInput.Text="2001:db8::1234/64";f.QuickAdd.PerformClick();Check(f.QuickHint.Text.Contains("2001:db8::/64"),"IPv6 normalization");
                    int before=Directory.GetFiles((string)input["command_dir"],"*.json").Length;
                    f.QuickInput.Text="not a URL";f.QuickAdd.PerformClick();Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==before,"invalid value emitted");
                    f.ConfirmSplitMode=delegate(string mode){return false;};
                    int modeBefore=Directory.GetFiles((string)input["command_dir"],"*.json").Length;
                    f.VPN.Checked=true;Check(f.Domestic.Checked&&!f.VPN.Checked,"cancelled mode switch must restore the previous radio button");
                    Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==modeBefore,"cancelled mode switch emitted a command");
                    f.ConfirmSplitMode=delegate(string mode){return true;};
                    f.VPN.Checked=true;Check(f.VPN.Checked&&!f.Domestic.Checked,"mode toggle");
                    Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==modeBefore+1,"mode toggle must emit exactly one command");f.Domestic.Checked=true;
                    f.QuickInput.Clear();f.QuickHint.Text="";state["current_site"]="深圳";f.Apply(state);f.Sites.SelectedItem="深圳";
                    long received=0,sent=0;for(int i=0;i<=60;i++){received+=(long)((1200000+350000*Math.Sin(i*.44))*1);sent+=(long)(300000+80000*Math.Sin(i*.37));f.Traffic.Sampler.Accept(new TrafficCounter{Id="fixture",Name="以太网（隔离示例）",Received=received,Sent=sent},i);}
                    f.Traffic.RenderSample();f.Traffic.Notice.Text="示例数据 · 非当前实际流量";Render(f,Path.Combine(evidence,"dashboard.png"));
                    string reference=Environment.GetEnvironmentVariable("ANYCONNECT_UI_REFERENCE");if(!String.IsNullOrEmpty(reference)){using(var source=Image.FromFile(reference))using(var actual=Image.FromFile(Path.Combine(evidence,"dashboard.png")))using(var both=new Bitmap(actual.Width*2,actual.Height)){using(var g=Graphics.FromImage(both)){g.DrawImage(source,0,0,actual.Width,actual.Height);g.DrawImage(actual,actual.Width,0,actual.Width,actual.Height);}both.Save(Path.Combine(evidence,"comparison.png"));using(var focus=new Bitmap(600,560)){using(var g=Graphics.FromImage(focus)){g.DrawImage(both,new Rectangle(0,0,300,560),new Rectangle(704,80,300,560),GraphicsUnit.Pixel);g.DrawImage(both,new Rectangle(300,0,300,560),new Rectangle(actual.Width+704,80,300,560),GraphicsUnit.Pixel);}focus.Save(Path.Combine(evidence,"comparison-traffic.png"));}}}
                    f.Page(true);Application.DoEvents();Check(f.SettingsPage.Visible&&!f.ConnectPage.Visible,"settings navigation");
                    Check(f.Login.Visible&&f.Login.Enabled,"settings must retain a login entry while connected");f.Login.PerformClick();
                    f.AutoStart.Checked=true;f.Send("view_log");
                    var headers=f.SettingsPage.Controls.OfType<Label>().Select(l=>l.Text).ToArray();
                    foreach(var group in new[]{"常规","线路","维护","关于"})Check(headers.Contains(group),"settings must group entries under "+group);
                    Check(f.Quit.Top>f.RunDiagnostics.Top&&f.Quit.Top>f.SyncProfiles.Top&&f.Quit.Top>f.Login.Top,"quit must sit below every settings group");
                    Check(!f.AdvancedExpanded,"advanced settings must start collapsed");
                    int collapsedQuitTop=f.Quit.Top;
                    f.ToggleAdvancedSection();Application.DoEvents();
                    Check(f.AdvancedExpanded&&f.Quit.Top>collapsedQuitTop,"expanding advanced settings must push the about section down");
                    Render(f,Path.Combine(evidence,"settings-advanced.png"));
                    f.ToggleAdvancedSection();Application.DoEvents();
                    Check(!f.AdvancedExpanded&&f.Quit.Top==collapsedQuitTop,"collapsing advanced settings must restore the previous layout");
                    f.ConfirmQuit=delegate{return false;};
                    int quitBefore=Directory.GetFiles((string)input["command_dir"],"*.json").Length;
                    f.Quit.PerformClick();Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==quitBefore,"cancelled quit emitted a command");
                    f.ConfirmQuit=delegate{return true;};
                    f.Quit.PerformClick();Check(Directory.GetFiles((string)input["command_dir"],"*.json").Length==quitBefore+1,"confirmed quit must emit exactly one command");
                    Render(f,Path.Combine(evidence,"settings.png"));
                    f.Page(false);
                    state["state"]="idle";state["status_text"]="状态：VPN 未连接";f.Apply(state);Check(f.Reconnect.Visible&&!f.Disconnect.Visible,"disconnected state");
                    bool prompted=false;f.ConfirmSplitMode=delegate(string mode){prompted=true;return false;};
                    f.VPN.Checked=true;Check(!prompted&&f.VPN.Checked,"disconnected mode switch must not prompt");
                    state["state"]="connecting";state["status_text"]="状态：正在连接";f.Apply(state);Check(!f.Reconnect.Enabled&&f.Status.Text=="连接处理中","busy state");
                    Check(!f.Login.Enabled,"login must not interrupt connection setup");
                    state["connection_busy"]=true;state["status_text"]="状态：VPN 未连接";f.Apply(state);Check(!f.Reconnect.Enabled&&!f.Login.Enabled,"automatic recovery interlock");
                    state["state"]="error";state["connection_busy"]=false;state["status_text"]="错误：自动重连失败，请点击登录 / 重新连接";state["last_error"]="自动重连失败";f.Apply(state);
                    Check(f.Reconnect.Visible&&f.Reconnect.Enabled&&f.Reconnect.Text.Contains("登录")&&f.Login.Enabled,"failed recovery must expose login");f.Reconnect.PerformClick();Render(f,Path.Combine(evidence,"recovery-login.png"));state["last_error"]="";
                    var missingState=Json.Read(Json.Codec.Serialize(state));missingState.Remove("state");File.WriteAllText((string)input["snapshot_path"],Json.Codec.Serialize(missingState));f.RefreshState();Check(f.Latest==null&&f.Status.Text=="状态不可用","missing explicit state must show unavailable without an unhandled exception");
                    File.WriteAllText((string)input["snapshot_path"],"invalid");f.RefreshState();Check(f.Latest==null&&!f.QuickAdd.Enabled&&f.Status.Text=="状态不可用","invalid snapshot guard");
                    File.WriteAllText((string)input["snapshot_path"],Json.Codec.Serialize(state));f.RefreshState();Check(f.Latest!=null,"snapshot recovery");
                    state["state"]="connected";state["status_text"]="状态：TUN 分流已启用";f.Apply(state);f.ClientSize=new Size(900,740);Application.DoEvents();Check(f.ConnectPage.Right<=f.ConnectPage.Parent.ClientSize.Width&&f.SwitchSite.Right<=f.ConnectPage.ClientSize.Width,"minimum layout");Render(f,Path.Combine(evidence,"narrow.png"));
                    f.ClientSize=new Size(1488,1058);Application.DoEvents();Check(f.Traffic.Right==f.ClientSize.Width&&f.SwitchSite.Right<=f.ConnectPage.ClientSize.Width,"large layout");Render(f,Path.Combine(evidence,"large.png"));
                    f.Close();
                }
                // 快照推送：本进程起一个 PipeDirection.Out 的服务端代替主程序，
                // 验证管理台在不读状态文件的情况下也能被推送更新。
                string pushName="anyconnect-ui-snapshot-"+Guid.NewGuid().ToString("N");
                SnapshotSubscription.PipeName=pushName;
                try{
                    using(var server=new System.IO.Pipes.NamedPipeServerStream(pushName,System.IO.Pipes.PipeDirection.Out,1))
                    using(var pushed=new DashboardForm(input)){
                        var serving=System.Threading.Tasks.Task.Run(delegate{
                            server.WaitForConnection();
                            using(var pipeOutput=new StreamWriter(server,new UTF8Encoding(false))){
                                var frame=Json.Read("{\"state\":\"connected\",\"status_text\":\"状态：推送已生效\",\"current_site\":\"推送线路\",\"can_disconnect\":true}");
                                pipeOutput.WriteLine(Json.Codec.Serialize(frame));pipeOutput.Flush();
                                System.Threading.Thread.Sleep(1200);
                            }
                        });
                        pushed.Show();Application.DoEvents();
                        var deadline=DateTime.UtcNow.AddSeconds(5);
                        while(DateTime.UtcNow<deadline&&Json.Text(pushed.Latest,"current_site")!="推送线路"){Application.DoEvents();System.Threading.Thread.Sleep(20);}
                        Check(Json.Text(pushed.Latest,"current_site")=="推送线路"&&pushed.Status.Text=="已连接","snapshot push must update the dashboard without reading the state file");
                        Render(pushed,Path.Combine(evidence,"dashboard-pushed.png"));
                        serving.Wait();
                        pushed.Close();
                    }
                }finally{SnapshotSubscription.PipeName="AnyConnectSplitTunnel-snapshot";}
                foreach(var pair in new[]{new[]{"203.0.113.42/24","203.0.113.0/24"},new[]{"https://[2001:db8::1]/p","2001:db8::1/128"},new[]{"EXAMPLE.COM/path","example.com"}})Check(Target.Parse(pair[0]).Value==pair[1],"normalization "+pair[0]);
                foreach(var bad in new[]{"203.0.113.8/33","2001:db8::/129","ftp://example.com","https://user:pass@example.com","invalid","a b.com"}){bool rejected=false;try{Target.Parse(bad);}catch(FormatException){rejected=true;}Check(rejected,"accepted bad target");}
                var writer=new CommandWriter((string)input["command_dir"]);
                using(var f=new WhitelistForm(root,writer,state)){
                    f.ConfirmWebsite=delegate(WebsitePlan plan){return "add_foreign_domain";};
                    f.Show();Application.DoEvents();f.Input.Text="https://api.example.com/path";f.AddRule.PerformClick();Check(!f.Items.Items.Contains("域名 | api.example.com"),"submission must not pretend domain was saved");
                    state["foreign_domains"]=new[]{"example.com","api.example.com"};f.Apply(state);Check(f.Items.Items.Contains("域名 | api.example.com"),"confirmed whitelist domain");
                    f.Input.Text="203.0.113.99/24";f.AddRule.PerformClick();Check(!f.Items.Items.Contains("IP/CIDR | 203.0.113.0/24"),"submission must not pretend CIDR was saved");
                    state["foreign_cidrs"]=new[]{"203.0.113.8/32","203.0.113.0/24"};f.Apply(state);
                    f.Items.SelectedIndex=f.Items.Items.Count-1;f.Remove.PerformClick();Check(f.Items.Items.Contains("IP/CIDR | 203.0.113.0/24"),"submitted removal must wait for backend");
                    state["foreign_cidrs"]=new[]{"203.0.113.8/32"};f.Apply(state);Check(!f.Items.Items.Contains("IP/CIDR | 203.0.113.0/24"),"confirmed whitelist removal");
                    f.Scope.SelectedIndex=1;state["domestic_domains"]=new[]{"example.cn"};state["domestic_cidrs"]=new[]{"192.0.2.0/24"};f.Apply(state);
                    Check(f.Items.Items.Contains("域名 | example.cn")&&!f.Items.Items.Contains("域名 | api.example.com"),"domestic list must be separate from foreign rules");
                    f.ConfirmWebsite=delegate(WebsitePlan plan){throw new Exception("domestic rules must bypass foreign website grouping");};f.Input.Text="www.pinterest.com";f.AddRule.PerformClick();f.Input.Text="192.0.2.44";f.AddRule.PerformClick();
                    f.Items.SelectedItem="域名 | example.cn";f.Remove.PerformClick();f.Items.SelectedItem="IP/CIDR | 192.0.2.0/24";f.Remove.PerformClick();
                    Render(f,Path.Combine(evidence,"whitelist-domestic.png"));f.Scope.SelectedIndex=0;
                    Render(f,Path.Combine(evidence,"whitelist.png"));f.Close();
                }
                WebsiteChecks(root,evidence,input,state);
                input["sites"]=new object[]{new Dictionary<string,object>{{"Name","深圳 | 测试;节点"},{"Server","https://example.invalid:443"}},new Dictionary<string,object>{{"Name","日本"},{"Server","https://jp.example.invalid"}}};
                input["preferred_site"]="深圳 | 测试;节点";input["saved_username"]="测试用户";input["remember"]=true;
                using(var f=new LoginForm(input)){
                    f.Show();Application.DoEvents();Check(Convert.ToString(f.Sites.SelectedItem)=="深圳 | 测试;节点","site names must not use delimiters");
                    // 实际窗口受当前屏幕 DPI 影响；固定小屏边界另由 CheckScaledDialog 逐档验证。
                    var workArea=Screen.FromControl(f).WorkingArea;
                    Check(f.Width<=workArea.Width&&f.Height<=workArea.Height,"login must fit the active working area");
                    var loginButtons=Descendants(f).OfType<Button>().Select(b=>b.Text).ToArray();
                    Check(loginButtons.Contains("充值说明")&&loginButtons.Contains("联系作者"),"login must expose recharge and contact as links");
                    Check(Descendants(f).OfType<PictureBox>().Count()==1,"login must not embed the contact QR image");
                    foreach(var link in Descendants(f).OfType<Button>().Where(b=>b.Text=="充值说明"||b.Text=="联系作者"))CheckReachable(f,link,"login/"+link.Text);
                    f.Sites.DroppedDown=true;Application.DoEvents();f.Sites.DroppedDown=false;Application.DoEvents();Application.DoEvents();Check(!f.Sites.DroppedDown,"dropdown stays closed without committed selection (T1-12)");Check(Convert.ToString(f.Sites.SelectedItem)=="深圳 | 测试;节点","closing dropdown keeps the previous site");
                    typeof(ComboBox).GetMethod("OnSelectionChangeCommitted",System.Reflection.BindingFlags.Instance|System.Reflection.BindingFlags.NonPublic).Invoke(f.Sites,new object[]{EventArgs.Empty});
                    f.Sites.DroppedDown=false;Application.DoEvents();Check(!f.Sites.DroppedDown,"dropdown stays closed after committed selection");
                    Check(f.Password.UseSystemPasswordChar&&!f.Valid(),"password masking and blank validation");
                    f.Password.Text="test-only-secret";Check(f.Valid(),"valid login");Render(f,Path.Combine(evidence,"login.png"));
                    f.Connect.PerformClick();Check(Json.Flag(f.Result,"ok")&&Json.Text(f.Result,"server")=="https://example.invalid:443"&&Json.Text(f.Result,"password")=="test-only-secret","login response");
                }
                using(var f=new LoginForm(input)){f.Show();Application.DoEvents();f.Close();Check(!Json.Flag(f.Result,"ok"),"cancelled login");}
                using(var f=new ContactForm(root)){f.Show();Application.DoEvents();Render(f,Path.Combine(evidence,"contact.png"));f.Close();}
                using(var f=new RechargeForm(root)){f.Show();Application.DoEvents();Check(f.Controls.OfType<TextBox>().Single().Text.Contains("【六、安装其他设备】"),"complete recharge text");f.Close();}
                var setup=new Dictionary<string,object>{{"asset_root",root},{"installer_path",System.Diagnostics.Process.GetCurrentProcess().MainModule.FileName},{"default_install_dir",@"C:\Program Files\AnyConnectSplitTunnel"}};
                using(var f=new InstallerForm(setup)){f.Show();Application.DoEvents();Render(f,Path.Combine(evidence,"installer.png"));f.Close();}
                Check(!Directory.GetFiles((string)input["command_dir"],"*.tmp").Any(),"partial command file remained");
                var commands=Directory.GetFiles((string)input["command_dir"],"*.json").Select(p=>Json.Read(File.ReadAllText(p))).ToArray();
                foreach(var action in new[]{"add_domestic_domain","add_domestic_cidr","remove_domestic_domain","remove_domestic_cidr","reconnect","select_site","add_foreign_domain","add_foreign_cidr","remove_foreign_cidr","set_split_mode","toggle_autostart","view_log"})Check(commands.Any(c=>Json.Text(c,"action")==action),"missing action "+action);
                Check(commands.Count(c=>Json.Text(c,"action")=="select_site")==1&&Json.Text(commands.Single(c=>Json.Text(c,"action")=="select_site"),"value")=="日本 | 测试;节点","selected site command value");
                Console.WriteLine("PASS: "+checks+" native WinForms checks");return 0;
            }catch(Exception ex){Console.Error.WriteLine(ex);return 1;}
        }
    }
}

using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Net;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;
using System.Web.Script.Serialization;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    internal static class Json {
        internal static readonly JavaScriptSerializer Codec = new JavaScriptSerializer { MaxJsonLength = 4 * 1024 * 1024 };
        internal static Dictionary<string, object> Read(string text) { return Codec.Deserialize<Dictionary<string, object>>(text); }
        internal static string Text(IDictionary<string, object> d, string key, string empty = "") {
            object value; return d != null && d.TryGetValue(key, out value) && value != null ? Convert.ToString(value, CultureInfo.InvariantCulture) : empty;
        }
        internal static bool Flag(IDictionary<string, object> d, string key) { object v; return d != null && d.TryGetValue(key, out v) && v is bool && (bool)v; }
        internal static string[] Strings(IDictionary<string, object> d, string key) {
            object v; if (d == null || !d.TryGetValue(key, out v) || v == null) return new string[0];
            var items = v as System.Collections.IEnumerable;
            return items == null ? new string[0] : items.Cast<object>().Select(x => Convert.ToString(x)).ToArray();
        }
    }

    internal static class Program {
        [STAThread]
        internal static int Main(string[] args) {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            Application.SetUnhandledExceptionMode(UnhandledExceptionMode.ThrowException);
            try {
                if (args.Length != 1) throw new ArgumentException("请通过分流守卫或安装程序打开界面。");
                string input;
                using(var reader = new StreamReader(Console.OpenStandardInput(), new UTF8Encoding(false))) input=reader.ReadToEnd();
                var request = Json.Read(input);
                if (request == null) throw new InvalidDataException("界面启动参数为空。");
                int pid; if (!Int32.TryParse(Json.Text(request, "parent_pid"), out pid)) throw new InvalidDataException("缺少父进程。");
                using (var parent = Process.GetProcessById(pid)) {
                    // Acquire a real process handle now, so later PID reuse cannot keep an orphan alive.
                    var handle = parent.Handle;
                    using (Form form = Create(args[0], request))
                    using (var watch = new Timer { Interval = 500 }) {
                        watch.Tick += delegate { if (parent.HasExited) Environment.Exit(0); };
                        watch.Start();
                        if (form is DashboardForm || form is ConnectionProgressForm) form.Shown += delegate { WriteResponse("{\"ready\":true}"); };
                        Application.Run(form);
                        var login = form as LoginForm;
                        if (login != null) WriteResponse(Json.Codec.Serialize(login.Result));
                        var profile = form as ProfileSyncForm;
                        if (profile != null) WriteResponse(Json.Codec.Serialize(profile.Result));
                    }
                }
                return 0;
            } catch (Exception ex) {
                // Never include serialized requests, login results or credentials in diagnostics.
                Console.Error.WriteLine("Native UI failed: " + ex.GetType().Name);
                MessageBox.Show("原生界面无法启动或执行操作。请确认安装完整，或查看程序日志。\n错误类型：" + ex.GetType().Name, "分流守卫", MessageBoxButtons.OK, MessageBoxIcon.Error);
                return 1;
            }
        }
        private static void WriteResponse(string json) {
            using(var writer=new StreamWriter(Console.OpenStandardOutput(),new UTF8Encoding(false))){writer.WriteLine(json);writer.Flush();}
        }
        internal static Form Create(string mode, Dictionary<string, object> request) {
            switch (mode) {
                case "login": return new LoginForm(request);
                case "dashboard": return new DashboardForm(request);
                case "connection-progress": return new ConnectionProgressForm(request);
                case "profile-sync": return new ProfileSyncForm(request);
                case "diagnostics": return new DiagnosticsForm(request);
                case "installer": return new InstallerForm(request);
                default: throw new ArgumentException("未知界面模式。");
            }
        }
    }

    internal class Surface : Form {
        internal static readonly Color Ink = Color.FromArgb(13,66,56), Muted = Color.FromArgb(109,125,133), Paper = Color.FromArgb(255,254,248), Cyan = Color.FromArgb(13,135,161), Amber = Color.FromArgb(164,111,27);
        internal readonly string AssetRoot;
        private readonly List<Image> images = new List<Image>();
        private readonly Size designSize;
        private bool displayScaled;
        protected bool ApplyingDisplayScale;
        protected float DisplayScale=1f;
        internal Surface(string title, Size size, string assets) {
            // All forms are constructed in 96-DPI logical coordinates. Do not let layout
            // events scale a partly-built control tree; apply the display scale once in OnLoad.
            AutoScaleMode=AutoScaleMode.None;designSize=size;
            Text=title; ClientSize=size; AssetRoot=assets; BackColor=Paper; Font=UiFont(10); StartPosition=FormStartPosition.CenterScreen;
            if (File.Exists(Path.Combine(assets,"app.ico"))) Icon=new Icon(Path.Combine(assets,"app.ico"));
        }
        protected override void OnLoad(EventArgs e){
            if(!displayScaled)using(var g=CreateGraphics())ApplyDisplayScale(g.DpiX/96f,Screen.FromControl(this).WorkingArea.Size);
            base.OnLoad(e);
        }
        internal void ApplyDisplayScale(float scale,Size workingArea){
            if(displayScaled)throw new InvalidOperationException("The initial display scale has already been applied.");
            if(scale<=0||workingArea.Width<=0||workingArea.Height<=0)throw new ArgumentOutOfRangeException();
            displayScaled=true;ApplyingDisplayScale=true;DisplayScale=scale;
            Size minimum=MinimumSize;MinimumSize=Size.Empty;
            SuspendLayout();
            try{
                Scale(new SizeF(scale,scale));
                ScaleRegions(this,scale);
                ClientSize=new Size((int)Math.Round(designSize.Width*scale),(int)Math.Round(designSize.Height*scale));
                AutoScroll=true;AutoScrollMinSize=ClientSize;
                Size=new Size(Math.Min(Width,workingArea.Width),Math.Min(Height,workingArea.Height));
                MinimumSize=new Size(Math.Min((int)(minimum.Width*scale),workingArea.Width),Math.Min((int)(minimum.Height*scale),workingArea.Height));
            }finally{ApplyingDisplayScale=false;ResumeLayout(true);}
            LayoutForDisplay();
        }
        private static void ScaleRegions(Control parent,float scale){
            foreach(Control child in parent.Controls){if(child.Region!=null){var old=child.Region;var scaled=old.Clone();using(var matrix=new Matrix()){matrix.Scale(scale,scale);scaled.Transform(matrix);}child.Region=scaled;old.Dispose();}ScaleRegions(child,scale);}
        }
        protected virtual void LayoutForDisplay(){}
        internal static Font UiFont(float size, bool bold=false) { return new Font("Microsoft YaHei UI",size,bold?FontStyle.Bold:FontStyle.Regular); }
        internal static T Place<T>(Control parent,T control,int x,int y,int w,int h) where T:Control {
            control.SetBounds(x,y,w,h);parent.Controls.Add(control);return control;
        }
        internal static Label Label(Control p,int x,int y,int w,int h,string text,float size=10,bool bold=false,Color? color=null) {
            return Place(p,new Label {Text=text,Font=UiFont(size,bold),ForeColor=color??Ink,BackColor=Color.Transparent},x,y,w,h);
        }
        internal static Button Button(Control p,int x,int y,int w,int h,string text,Action action=null,bool primary=false) {
            var b=Place(p,new Button {Text=text,FlatStyle=FlatStyle.Flat,BackColor=primary?Cyan:Color.FromArgb(235,245,248),ForeColor=primary?Color.White:Ink,Cursor=Cursors.Hand,Font=UiFont(10)},x,y,w,h);
            b.FlatAppearance.BorderSize=0;
            if(action!=null)b.Click+=delegate { try { action(); } catch(Exception ex) { MessageBox.Show(b.FindForm(),ex.Message,"操作未完成",MessageBoxButtons.OK,MessageBoxIcon.Warning); } };
            return b;
        }
        // Link 是“文字链接”样式的按钮：无边框、无底色，用来把独立对话框挂到页面上
        // 而不占一整块版面（登录页的二维码和充值说明就是这种）。
        internal static Button Link(Control p,int x,int y,int w,int h,string text,Action action) {
            var b=Place(p,new Button {Text=text,FlatStyle=FlatStyle.Flat,BackColor=p.BackColor,ForeColor=Cyan,Cursor=Cursors.Hand,Font=UiFont(9)},x,y,w,h);
            b.FlatAppearance.BorderSize=0;
            if(action!=null)b.Click+=delegate { try { action(); } catch(Exception ex) { MessageBox.Show(b.FindForm(),ex.Message,"操作未完成",MessageBoxButtons.OK,MessageBoxIcon.Warning); } };
            return b;
        }
        internal Image LoadImage(string name) {
            string path=Path.Combine(AssetRoot,"ui-assets",name);
            if(!File.Exists(path))throw new FileNotFoundException("界面资源缺失，请重新安装。",path);
            using(var file=Image.FromFile(path)){var image=new Bitmap(file);images.Add(image);return image;}
        }
        internal PictureBox Picture(Control parent,string name,int x,int y,int w,int h) {
            return Place(parent,new PictureBox {Image=LoadImage(name),SizeMode=PictureBoxSizeMode.Zoom,BackColor=Color.Transparent},x,y,w,h);
        }
        internal static void Round(Control c,int radius) {
            using(var p=new GraphicsPath()){int w=c.Width-1,h=c.Height-1;p.AddArc(0,0,radius,radius,180,90);p.AddArc(w-radius,0,radius,radius,270,90);p.AddArc(w-radius,h-radius,radius,radius,0,90);p.AddArc(0,h-radius,radius,radius,90,90);p.CloseFigure();var old=c.Region;c.Region=new Region(p);if(old!=null)old.Dispose();}
        }
        internal static void Cue(TextBox box,string text) { SendMessage(box.Handle,0x1501,new IntPtr(1),text); }
        [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern IntPtr SendMessage(IntPtr h,int m,IntPtr w,string text);
        protected override void Dispose(bool disposing) {base.Dispose(disposing);if(disposing){foreach(var image in images)image.Dispose();images.Clear();}}
        internal void Contact() { using(var f=new ContactForm(AssetRoot))f.ShowDialog(this); }
        internal void Recharge() { using(var f=new RechargeForm(AssetRoot))f.ShowDialog(this); }
    }

    internal sealed class Target {
        internal string Action, Value;
        internal static Target Parse(string text) {
            string v=(text??"").Trim(); if(v.Length==0 || Regex.IsMatch(v,@"\s"))throw new FormatException("请输入有效的网址、域名或 IP/CIDR。");
            IPAddress address;
            if(IPAddress.TryParse(v,out address))return IP(address,address.AddressFamily==System.Net.Sockets.AddressFamily.InterNetwork?32:128);
            var cidr=Regex.Match(v,@"^([0-9a-fA-F:.]+)/([0-9]{1,3})$");
            if(cidr.Success){if(!IPAddress.TryParse(cidr.Groups[1].Value,out address))throw new FormatException("IP 地址无效。");return IP(address,Int32.Parse(cidr.Groups[2].Value));}
            int slash=v.IndexOf('/'); if(slash>0 && IPAddress.TryParse(v.Substring(0,slash),out address))throw new FormatException("CIDR 前缀长度无效。");
            Uri uri;string url=Regex.IsMatch(v,@"^[a-zA-Z][a-zA-Z0-9+.-]*://")?v:"https://"+v;
            if(!Uri.TryCreate(url,UriKind.Absolute,out uri) || (uri.Scheme!="http"&&uri.Scheme!="https") || uri.UserInfo!="")throw new FormatException("请输入 http(s) 网址、域名或 IP/CIDR。");
            string host=uri.IdnHost.TrimEnd('.').ToLowerInvariant();
            if(IPAddress.TryParse(host.Trim('[',']'),out address))return IP(address,address.AddressFamily==System.Net.Sockets.AddressFamily.InterNetwork?32:128);
            if(!Regex.IsMatch(host,@"^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$"))throw new FormatException("域名格式无效；请检查网址或 IP 地址。");
            return new Target {Action="add_foreign_domain",Value=host};
        }
        private static Target IP(IPAddress ip,int prefix) {
            var b=ip.GetAddressBytes();if(prefix<0||prefix>b.Length*8)throw new FormatException("CIDR 前缀长度无效。");
            for(int i=0;i<b.Length;i++){int bits=Math.Min(8,Math.Max(0,prefix-i*8));b[i]=(byte)(b[i]&(255 << (8-bits)));}
            return new Target {Action="add_foreign_cidr",Value=new IPAddress(b)+"/"+prefix};
        }
    }

    internal sealed class CommandWriter {
        // 与 Go 侧 dashboard.DefaultPipeName 保持一致。管理台优先走命名管道，
        // 连不上（老版本主程序、管道被占用）再退回文件命令目录。
        internal static string PipeName="AnyConnectSplitTunnel-dashboard";
        private readonly string directory;
        private System.IO.Pipes.NamedPipeClientStream pipe;
        private StreamReader pipeReader;
        private StreamWriter pipeWriter;
        private bool pipeUnavailable;
        internal CommandWriter(string dir){directory=dir;}
        internal void Write(string action,object enabled=null,string value=null) {
            var data=new Dictionary<string,object>{{"action",action},{"created_at",DateTime.UtcNow.ToString("o")}};
            if(enabled!=null)data["enabled"]=enabled;if(value!=null)data["value"]=value;
            string rejection;
            if(TryWritePipe(data,out rejection)){
                if(rejection!=null)throw new InvalidOperationException(rejection);
                return;
            }
            WriteFile(data);
        }
        private void WriteFile(Dictionary<string,object> data){
            Directory.CreateDirectory(directory);
            string path=Path.Combine(directory,DateTime.UtcNow.Ticks+"-"+Guid.NewGuid().ToString("N")+".json");
            string temp=path+".tmp";
            try {File.WriteAllText(temp,Json.Codec.Serialize(data),new UTF8Encoding(false));File.Move(temp,path);}
            finally {if(File.Exists(temp))File.Delete(temp);}
        }
        // TryWritePipe 返回 true 表示命令已经由管道处理（成功或服务端明确拒绝）。
        // 返回 false 表示管道不可用，调用方应退回文件通道。
        private bool TryWritePipe(Dictionary<string,object> data,out string rejection){
            rejection=null;
            if(pipeUnavailable)return false;
            try{
                if(pipe==null){
                    var client=new System.IO.Pipes.NamedPipeClientStream(".",PipeName,System.IO.Pipes.PipeDirection.InOut);
                    // 服务端可能在换实例，给一次重试；两次都失败才退回文件通道。
                    try{client.Connect(200);}
                    catch(Exception){
                        client.Dispose();
                        client=new System.IO.Pipes.NamedPipeClientStream(".",PipeName,System.IO.Pipes.PipeDirection.InOut);
                        client.Connect(200);
                    }
                    pipe=client;
                    pipeWriter=new StreamWriter(client,new UTF8Encoding(false));
                    pipeReader=new StreamReader(client,new UTF8Encoding(false));
                }
                pipeWriter.WriteLine(Json.Codec.Serialize(data));
                pipeWriter.Flush();
                string reply=pipeReader.ReadLine();
                // 没有回复但写入成功：命令已经送进管道（例如 quit 让主程序直接退出），
                // 不能当作失败退回文件通道，否则同一条命令会被投递两次。
                if(reply==null){pipeUnavailable=true;ClosePipe();return true;}
                var parsed=Json.Read(reply);
                if(parsed==null)throw new IOException("命令管道返回了无法解析的回复");
                if(!Json.Flag(parsed,"ok")){rejection=Json.Text(parsed,"error","主程序拒绝了该操作。");return true;}
                return true;
            }catch(Exception){
                // 记一次就够：同一窗口内不再为每条命令等 200 毫秒。
                pipeUnavailable=true;
                ClosePipe();
                return false;
            }
        }
        private void ClosePipe(){
            try{if(pipeWriter!=null)pipeWriter.Dispose();}catch(Exception){}
            try{if(pipeReader!=null)pipeReader.Dispose();}catch(Exception){}
            try{if(pipe!=null)pipe.Dispose();}catch(Exception){}
            pipeWriter=null;pipeReader=null;pipe=null;
        }
    }

    internal sealed class LoginForm : Surface {
        internal readonly ComboBox Sites;
        internal readonly TextBox User,Password;
        internal readonly CheckBox Remember;
        internal readonly Button Connect;
        internal Dictionary<string,object> Result=new Dictionary<string,object>{{"ok",false}};
        private readonly Dictionary<string,string> servers=new Dictionary<string,string>();
        internal LoginForm(Dictionary<string,object> request):base("AnyConnect 分流登录",new Size(604,558),Json.Text(request,"asset_root")) {
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;
            BackgroundImage=LoadImage("desktop-login-bg.png");BackgroundImageLayout=ImageLayout.Stretch;
            var shell=Place(this,new Panel{BackColor=Color.FromArgb(255,253,242)},28,24,544,510);Round(shell,18);
            Place(shell,new Panel{BackColor=Color.FromArgb(112,169,67)},0,0,544,5);
            Picture(shell,"app-brand.png",36,36,54,54);
            Label(shell,116,28,250,18,"VPN ROUTE LOGIN",8,false,Amber);Label(shell,114,48,280,34,"分流守卫",20,true);
            Label(shell,116,84,340,22,"像手机端一样轻松开启云上小路",9,false,Muted);
            Label(shell,438,52,60,22,"● 就绪",9);
            var content=Place(shell,new Panel{BackColor=Color.FromArgb(246,249,240)},28,126,488,226);Round(content,14);
            Label(content,22,18,444,20,"VPN 节点",9,false,Muted);
            Sites=Place(content,new ComboBox{DropDownStyle=ComboBoxStyle.DropDownList,Font=UiFont(10)},22,42,444,30);
            object raw; if(request.TryGetValue("sites",out raw) && raw is System.Collections.IEnumerable)foreach(var entry in (System.Collections.IEnumerable)raw){var site=(Dictionary<string,object>)entry;string name=Json.Text(site,"Name");servers.Add(name,Json.Text(site,"Server"));Sites.Items.Add(name);}
            string preferred=Json.Text(request,"preferred_site");
            if(Sites.Items.Count>0){
                int selected=Sites.Items.Contains(preferred)?Sites.Items.IndexOf(preferred):-1;
                if(selected<0)foreach(string hint in new[]{"香港","台湾","日本","韩国","美国","英国","加拿大","澳大利亚"}){for(int i=0;i<Sites.Items.Count;i++)if(Convert.ToString(Sites.Items[i]).Contains(hint)){selected=i;break;}if(selected>=0)break;}
                Sites.SelectedIndex=selected>=0?selected:0;
            }
            // 关闭下拉框但没选新节点时保持原选项（ComboBox 默认行为）。以前会强制
            // 重新展开，Esc 关不掉、用户只能被迫选一项（T1-12/U9）。
            Label(content,22,92,180,20,"账号",10,false,Muted);Label(content,256,92,180,20,"密码",10,false,Muted);
            User=Place(content,new TextBox{Text=Json.Text(request,"saved_username"),Font=UiFont(11)},22,116,210,30);
            Password=Place(content,new TextBox{UseSystemPasswordChar=true,Font=UiFont(11)},256,116,210,30);
            Cue(User,"VPN account");Cue(Password,"Password");
            Remember=Place(content,new CheckBox{Text="记住并下次自动连接",Checked=Json.Flag(request,"remember")},22,158,360,24);
            Place(shell,new Panel{BackColor=Color.FromArgb(214,229,190)},28,376,488,1);
            Label(shell,30,394,220,26,"首次使用请先确认账号套餐已开通",8,false,Muted);
            var cancel=Button(shell,256,390,96,44,"取消",delegate {Close();});cancel.DialogResult=DialogResult.Cancel;CancelButton=cancel;
            Connect=Button(shell,368,390,148,44,"连接 VPN",Submit,true);AcceptButton=Connect;
            // 二维码和充值说明改成文字链接：这两个内容本来就有独立的对话框
            // （ContactForm / RechargeForm），摊在登录页上会把窗口撑到 811 像素，
            // 1366×768 的笔记本一打开就被裁掉一截。
            Place(shell,new Panel{BackColor=Color.FromArgb(226,235,224)},28,450,488,1);
            Link(shell,30,458,96,30,"充值说明",Recharge);
            Link(shell,132,458,96,30,"联系作者",Contact);
            Label(shell,236,462,292,22,"微信号 ai_creater99　·　有问题可直接联系作者",8,false,Muted);
            Shown+=delegate {Activate();if(User.Text.Length==0)User.Focus();else Password.Focus();};
        }
        internal bool Valid(){return Sites.SelectedIndex>=0 && User.Text.Trim().Length>0 && Password.Text.Trim().Length>0;}
        internal void Submit() {
            if(!Valid()){MessageBox.Show(this,"请选择节点，并输入用户名和密码。","需要凭据",MessageBoxButtons.OK,MessageBoxIcon.Warning);return;}
            string name=Convert.ToString(Sites.SelectedItem);
            Result=new Dictionary<string,object>{{"ok",true},{"site_name",name},{"server",servers[name]},{"username",User.Text.Trim()},{"password",Password.Text},{"remember",Remember.Checked}};
            Close();
        }
    }
}

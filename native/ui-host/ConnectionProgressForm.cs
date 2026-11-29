using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Security;
using System.Text;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    internal sealed class ConnectionProgressBar : ProgressBar {
        [DllImport("uxtheme.dll",CharSet=CharSet.Unicode)] private static extern int SetWindowTheme(IntPtr window,string app,string ids);
        [DllImport("user32.dll")] private static extern IntPtr SendMessage(IntPtr window,int message,IntPtr first,IntPtr second);
        protected override void OnHandleCreated(EventArgs e) {
            base.OnHandleCreated(e);
            // The themed Windows bar ignores PBM_SETBARCOLOR. Disable the theme only
            // for this native control to use the app colours.
            Marshal.ThrowExceptionForHR(SetWindowTheme(Handle,"",""));
            SendMessage(Handle,0x0409,IntPtr.Zero,new IntPtr(ColorTranslator.ToWin32(Surface.Cyan)));
            SendMessage(Handle,0x2001,IntPtr.Zero,new IntPtr(ColorTranslator.ToWin32(Color.FromArgb(208,231,238))));
        }
    }

    internal sealed class ConnectionProgressForm : Surface {
        internal readonly Label TitleLabel,SiteLabel,Detail,ActivityLabel,Notice;
        internal readonly Label[] StageNumbers=new Label[3],StageLabels=new Label[3];
        internal readonly Panel[] StageLines=new Panel[2];
        internal readonly ProgressBar Busy;
        internal readonly Button OpenLog,Cancel,Retry;
        internal Func<Dictionary<string,object>> ReadState;
        internal Action RequestCancel;
        internal Action RequestRetry;
        internal Action<string> OpenLogDirectory;
        private readonly Timer stateTimer=new Timer {Interval=250};
        private readonly ToolTip tip=new ToolTip();
        private readonly string statePath,cancelPath,logDirectory;
        private bool finished,cancelRequested,haveState,failed;
        private string stateFailure,operationFailure,lastBackendActivity;

        internal ConnectionProgressForm(Dictionary<string,object> request):base("正在连接 · 分流守卫",new Size(580,380),Json.Text(request,"asset_root")) {
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;
            statePath=RequiredPath(request,"state_path");cancelPath=RequiredPath(request,"cancel_path");logDirectory=RequiredPath(request,"log_dir");
            Picture(this,"app-brand.png",26,22,50,50);
            Label(this,94,20,400,34,"分流守卫",18,true);
            Label(this,94,55,430,22,"像手机端一样轻松开启云上小路",9,false,Muted);
            string[] stages={"准备连接","连接 VPN","启用分流"};
            for(int i=0;i<3;i++) {
                StageNumbers[i]=Label(this,86+190*i,96,28,28,(i+1).ToString(CultureInfo.InvariantCulture),12,true);
                StageNumbers[i].TextAlign=ContentAlignment.MiddleCenter;Round(StageNumbers[i],28);
                StageLabels[i]=Label(this,40+190*i,130,120,26,stages[i],10,true);StageLabels[i].TextAlign=ContentAlignment.MiddleCenter;
                if(i<2)StageLines[i]=Place(this,new Panel(),114+190*i,109,162,2);
            }
            TitleLabel=Label(this,24,168,532,40,"正在准备连接",25,true);TitleLabel.TextAlign=ContentAlignment.MiddleCenter;TitleLabel.AutoEllipsis=true;
            SiteLabel=Label(this,26,212,528,24,"",10,false,Muted);SiteLabel.TextAlign=ContentAlignment.MiddleCenter;SiteLabel.AutoEllipsis=true;
            Busy=Place(this,new ConnectionProgressBar {Style=ProgressBarStyle.Continuous,Minimum=0,Maximum=100,Value=0,AccessibleName="连接进度 0%"},26,247,528,12);
            Detail=Label(this,26,274,528,24,"正在准备本次连接，请稍候",10);Detail.TextAlign=ContentAlignment.MiddleCenter;Detail.AutoEllipsis=true;
            ActivityLabel=Label(this,26,301,528,22,"等待连接初始化",9,false,Muted);ActivityLabel.TextAlign=ContentAlignment.MiddleCenter;ActivityLabel.AutoEllipsis=true;
            Notice=Label(this,26,301,528,24,"",9,false,Amber);Notice.TextAlign=ContentAlignment.MiddleCenter;Notice.AutoEllipsis=true;Notice.Visible=false;
            Place(this,new Panel {BackColor=Color.FromArgb(222,233,226)},26,327,528,1);
            OpenLog=Button(this,26,338,216,34,"打开日志文件夹",OpenLogs);OpenLog.BackColor=Paper;OpenLog.ForeColor=Cyan;
            Retry=Button(this,270,338,134,34,"重试连接",RetryConnection);Retry.Visible=false;
            Cancel=Button(this,420,338,134,34,"取消连接",CancelConnection);CancelButton=Cancel;
            ReadState=ReadStateFile;RequestCancel=WriteCancellation;RequestRetry=WriteRetry;OpenLogDirectory=OpenDirectory;
            stateTimer.Tick+=delegate{RefreshState();};
            Shown+=delegate{RefreshState();if(!finished){stateTimer.Start();Activate();}};
            RenderStages(0);
        }
        private static string RequiredPath(IDictionary<string,object> request,string key) {
            string path=Json.Text(request,key);
            if(String.IsNullOrWhiteSpace(path)||!Path.IsPathRooted(path))throw new InvalidDataException("连接进度缺少完整文件路径："+key);
            return Path.GetFullPath(path);
        }
        private Dictionary<string,object> ReadStateFile() {
            try {
                string text;
                // The Go owner atomically replaces this file while the dialog polls it.
                using(var file=new FileStream(statePath,FileMode.Open,FileAccess.Read,FileShare.ReadWrite|FileShare.Delete))
                using(var reader=new StreamReader(file,new UTF8Encoding(false,true)))text=reader.ReadToEnd();
                var state=Json.Read(text);
                if(state==null)throw new InvalidDataException("连接状态格式无效，请打开日志文件夹查看。");
                return state;
            }
            catch(FileNotFoundException){return null;}
            catch(DirectoryNotFoundException){return null;}
        }
        internal void RefreshState() {
            if(finished)return;
            try {
                var state=ReadState();
                if(state==null){if(haveState)StateFailed("连接状态文件暂不可用，请打开日志文件夹查看。");return;}
                Apply(state);
            }
            catch(InvalidDataException ex){StateFailed(ex.Message);}
            catch(IOException ex){StateFailed("连接状态读取失败："+ex.Message);}
            catch(UnauthorizedAccessException ex){StateFailed("连接状态读取失败："+ex.Message);}
            catch(SecurityException ex){StateFailed("连接状态读取失败："+ex.Message);}
            catch(ArgumentException ex){StateFailed("连接状态格式无效："+ex.Message);}
            catch(InvalidOperationException ex){StateFailed("连接状态格式无效："+ex.Message);}
        }
        internal void Apply(Dictionary<string,object> state) {
            if(finished)return;
            if(Json.Flag(state,"finished")){finished=true;stateTimer.Stop();Close();return;}
            string connectionState=Json.Text(state,"state");
            if(connectionState!="connecting"&&connectionState!="recovering"&&connectionState!="disconnecting"&&connectionState!="connected"&&connectionState!="error"&&connectionState!="degraded")throw new InvalidDataException("连接状态无效，请打开日志文件夹查看。");
            int stage;
            if(!Int32.TryParse(Json.Text(state,"stage"),NumberStyles.Integer,CultureInfo.InvariantCulture,out stage)||stage<0||stage>2)
                throw new InvalidDataException("连接阶段无效，请打开日志文件夹查看。");
            object progressValue;
            if(!state.TryGetValue("progress",out progressValue)||!(progressValue is int)||(int)progressValue<0||(int)progressValue>100)
                throw new InvalidDataException("连接进度无效，请打开日志文件夹查看。");
            object activityValue;
            if(!state.TryGetValue("activity",out activityValue)||!(activityValue is string)||String.IsNullOrWhiteSpace((string)activityValue))
                throw new InvalidDataException("连接活动说明缺失，请打开日志文件夹查看。");
            string title=Json.Text(state,"title"),detail=Json.Text(state,"detail"),activity=(string)activityValue;
            if(String.IsNullOrWhiteSpace(title)||String.IsNullOrWhiteSpace(detail))throw new InvalidDataException("连接状态说明缺失，请打开日志文件夹查看。");
            object splitValue;bool splitEnabled=true;
            if(state.TryGetValue("split_enabled",out splitValue)){
                if(!(splitValue is bool))throw new InvalidDataException("连接分流状态无效，请打开日志文件夹查看。");
                splitEnabled=(bool)splitValue;
            }
            StageLabels[2].Text=splitEnabled?"启用分流":"完成连接";
            haveState=true;stateFailure=null;RenderStages(stage);
            SiteLabel.Text=Json.Text(state,"site_name");tip.SetToolTip(SiteLabel,SiteLabel.Text);
            if(!cancelRequested){TitleLabel.Text=title;Detail.Text=detail;tip.SetToolTip(TitleLabel,title);tip.SetToolTip(Detail,detail);}
            Busy.Value=(int)progressValue;Busy.AccessibleName="连接进度 "+Busy.Value+"%";
            if(!cancelRequested||activity!=lastBackendActivity){ActivityLabel.Text=activity;tip.SetToolTip(ActivityLabel,activity);}
            lastBackendActivity=activity;RenderNotice();
            if(connectionState=="error"||connectionState=="degraded"){
                failed=true;cancelRequested=false;Cancel.Text="关闭";Cancel.Enabled=OpenLog.Enabled=true;Retry.Visible=true;
                TitleLabel.Text=title;TitleLabel.ForeColor=Amber;Detail.Text=detail;
                stateFailure=Json.Text(state,"error_action");if(String.IsNullOrWhiteSpace(stateFailure))stateFailure="请查看日志，确认后重试连接。";RenderNotice();
                Busy.AccessibleName="失败时连接进度 "+Busy.Value+"%";
            }
        }
        private void RenderStages(int stage) {
            for(int i=0;i<3;i++) {
                bool reached=i<=stage;
                StageNumbers[i].BackColor=reached?Cyan:Color.FromArgb(224,237,240);StageNumbers[i].ForeColor=reached?Color.White:Muted;
                StageLabels[i].ForeColor=reached?Cyan:Muted;
                if(i<2)StageLines[i].BackColor=i<stage?Cyan:Color.FromArgb(205,226,232);
            }
            StageNumbers[stage].AccessibleName="当前阶段："+StageLabels[stage].Text;
            for(int i=0;i<3;i++)if(i!=stage)StageNumbers[i].AccessibleName=(i<stage?"已完成：":"尚未开始：")+StageLabels[i].Text;
        }
        private void StateFailed(string message){stateFailure=message;RenderNotice();}
        private void RenderNotice() {
            string message=operationFailure??stateFailure;
            Notice.Visible=message!=null;ActivityLabel.Visible=message==null;
            if(message!=null){Notice.Text=message;tip.SetToolTip(Notice,message);Notice.BringToFront();}
        }
        internal void CancelConnection() {
            if(failed){finished=true;stateTimer.Stop();Close();return;}
            if(finished||cancelRequested)return;
            try {
                RequestCancel();cancelRequested=true;operationFailure=null;
                Cancel.Enabled=false;OpenLog.Enabled=false;
                TitleLabel.Text="正在取消连接…";Detail.Text="正在停止本次连接并清理，请稍候";ActivityLabel.Text="取消请求已发送，等待停止连接";tip.SetToolTip(Detail,Detail.Text);tip.SetToolTip(ActivityLabel,ActivityLabel.Text);RenderNotice();
            }
            catch(IOException ex){CancelFailed(ex.Message);}
            catch(UnauthorizedAccessException ex){CancelFailed(ex.Message);}
            catch(SecurityException ex){CancelFailed(ex.Message);}
            catch(ArgumentException ex){CancelFailed(ex.Message);}
        }
        private void CancelFailed(string message){operationFailure="取消请求未发送："+message;RenderNotice();}
        private void WriteCancellation() {
            if(File.Exists(cancelPath)) {
                if(!Json.Flag(Json.Read(File.ReadAllText(cancelPath,new UTF8Encoding(false,true))),"cancel"))throw new IOException("已有取消请求格式无效，原文件已保留。");
                return;
            }
            string directory=Path.GetDirectoryName(cancelPath);Directory.CreateDirectory(directory);
            string temporary=cancelPath+"."+Guid.NewGuid().ToString("N")+".tmp";
            try {
                byte[] bytes=new UTF8Encoding(false).GetBytes("{\"cancel\":true}");
                using(var file=new FileStream(temporary,FileMode.CreateNew,FileAccess.Write,FileShare.None)){file.Write(bytes,0,bytes.Length);file.Flush(true);}
                File.Move(temporary,cancelPath);
            } finally {if(File.Exists(temporary))File.Delete(temporary);}
        }
        internal void RetryConnection(){
            if(!failed||finished)return;
            try{RequestRetry();finished=true;stateTimer.Stop();Close();}
            catch(IOException ex){CancelFailed(ex.Message);}
            catch(UnauthorizedAccessException ex){CancelFailed(ex.Message);}
            catch(SecurityException ex){CancelFailed(ex.Message);}
            catch(ArgumentException ex){CancelFailed(ex.Message);}
        }
        private void WriteRetry(){
            string temporary=cancelPath+"."+Guid.NewGuid().ToString("N")+".tmp";
            try{File.WriteAllText(temporary,"{\"retry\":true}",new UTF8Encoding(false));if(File.Exists(cancelPath))File.Replace(temporary,cancelPath,null);else File.Move(temporary,cancelPath);}
            finally{if(File.Exists(temporary))File.Delete(temporary);}
        }
        internal void OpenLogs() {
            if(!OpenLog.Enabled)return;
            try{OpenLogDirectory(logDirectory);operationFailure=null;RenderNotice();}
            catch(Win32Exception ex){LogFailed(ex.Message);}
            catch(IOException ex){LogFailed(ex.Message);}
            catch(UnauthorizedAccessException ex){LogFailed(ex.Message);}
            catch(SecurityException ex){LogFailed(ex.Message);}
            catch(ArgumentException ex){LogFailed(ex.Message);}
        }
        private void LogFailed(string message){operationFailure="无法打开日志文件夹："+message;RenderNotice();}
        private static void OpenDirectory(string directory) {
            if(!Directory.Exists(directory))throw new DirectoryNotFoundException("日志文件夹不存在："+directory);
            Process.Start(new ProcessStartInfo("explorer.exe","\""+directory+"\"") {UseShellExecute=true});
        }
        protected override void OnFormClosing(FormClosingEventArgs e) {
            if(!finished&&!failed){e.Cancel=true;CancelConnection();}
            base.OnFormClosing(e);
        }
        protected override bool ProcessCmdKey(ref Message message,Keys keyData) {
            if(keyData==Keys.Escape){CancelConnection();return true;}
            return base.ProcessCmdKey(ref message,keyData);
        }
        protected override void Dispose(bool disposing) {
            if(disposing){stateTimer.Dispose();tip.Dispose();}
            base.Dispose(disposing);
        }
    }
}

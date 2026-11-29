using System;
using System.Collections.Generic;
using System.IO;
using System.Text;
using System.Threading;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    // SnapshotSubscription 订阅主程序的快照推送管道。连上之后界面由推送驱动，
    // 不再每秒读一次 dashboard-state.json；连不上（老版本主程序）就返回 false，
    // 调用方继续用定时器读文件。
    internal sealed class SnapshotSubscription : IDisposable {
        // 与 Go 侧 dashboard.DefaultSnapshotPipeName 保持一致。
        internal static string PipeName="AnyConnectSplitTunnel-snapshot";
        private readonly Control owner;
        private readonly Action<Dictionary<string,object>> onSnapshot;
        private System.IO.Pipes.NamedPipeClientStream pipe;
        private Thread thread;
        private volatile bool stopped;
        private volatile bool connected;
        internal bool Connected{get{return connected&&!stopped;}}

        internal SnapshotSubscription(Control owner,Action<Dictionary<string,object>> onSnapshot){
            this.owner=owner;this.onSnapshot=onSnapshot;
        }

        internal void Start(){
            if(thread!=null)return;
            thread=new Thread(Run);thread.IsBackground=true;thread.Name="snapshot-pipe";thread.Start();
        }

        private void Run(){
            try{
                // 主程序先启动管道、再拉起管理台，所以这里给 1.2 秒足够；
                // 失败就静默退回定时器读文件。
                var client=new System.IO.Pipes.NamedPipeClientStream(".",PipeName,System.IO.Pipes.PipeDirection.In);
                client.Connect(1200);
                pipe=client;
                connected=true;
                using(var reader=new StreamReader(client,new UTF8Encoding(false))){
                    while(!stopped){
                        string line=reader.ReadLine();
                        if(line==null)break;
                        Dictionary<string,object> state;
                        try{state=Json.Read(line);}catch(Exception){continue;}
                        if(state==null)continue;
                        Post(state);
                    }
                }
            }catch(Exception){
                // 管道断开或主程序退出：让定时器重新接管。
            }finally{
                connected=false;
                ClosePipe();
            }
        }

        private void Post(Dictionary<string,object> state){
            try{
                if(owner.IsDisposed||!owner.IsHandleCreated)return;
                owner.BeginInvoke(new Action(delegate{
                    if(stopped||owner.IsDisposed)return;
                    try{onSnapshot(state);}catch(Exception){}
                }));
            }catch(InvalidOperationException){}
        }

        private void ClosePipe(){
            try{if(pipe!=null)pipe.Dispose();}catch(Exception){}
            pipe=null;
        }

        public void Dispose(){
            stopped=true;
            ClosePipe();
            try{if(thread!=null&&thread.IsAlive)thread.Join(500);}catch(Exception){}
        }
    }
}

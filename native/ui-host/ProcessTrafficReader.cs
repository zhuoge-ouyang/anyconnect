using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;

namespace SplitTunnel.UI {
    internal sealed class ProcessTrafficRow {
        internal int ProcessId;
        internal string Name;
        internal string ExecutablePath;
        internal double Upload,Download;
    }

    internal sealed class ProcessTrafficSnapshot {
        internal bool Available,Incomplete;
        internal string Message;
        internal readonly List<ProcessTrafficRow> Rows=new List<ProcessTrafficRow>();
        internal long EventsLost,BuffersLost;
    }

    // An independent, read-only ETW network session; never attach to or stop NT Kernel Logger.
    // Payload PID (not EVENT_HEADER.ProcessId) identifies the process owning network activity.
    // This is network-stack traffic, including loopback and VPN/proxy layers. Its sum is not
    // the physical uplink total: a VPN application and its tunnel process can both be observed.
    internal sealed class ProcessTrafficReader : IDisposable {
        private static readonly Guid TcpIp=new Guid("9a280ac0-c8e0-11d1-84e2-00c04fb998a2");
        private static readonly Guid UdpIp=new Guid("bf3a50c5-a9c9-4988-a005-2df0b7c80f80");
        private readonly object gate=new object();
        private readonly Dictionary<int,Bytes> pending=new Dictionary<int,Bytes>();
        private readonly Stopwatch clock=new Stopwatch();
        private readonly string sessionName="SplitTunnel.ProcessTraffic."+Process.GetCurrentProcess().Id+"."+Guid.NewGuid().ToString("N");
        private readonly Guid sessionGuid=Guid.NewGuid();
        private Native.EventCallback callback;
        private Thread worker;
        private ulong session,consumer=UInt64.MaxValue;
        private double previousTime;
        private bool started,stopping,disposed;
        private string failure;
        private long unsupported;

        internal bool Start() {
            lock(gate) {
                if(disposed){failure="采集已关闭";return false;}
                if(started)return failure==null;
                started=true;
            }
            IntPtr properties=MakeProperties();
            try {
                uint result=Native.StartTrace(out session,sessionName,properties);
                if(result!=0){session=0;SetFailure(Error("启动进程网络采集",result));return false;}
                callback=OnEvent;
                var logfile=new Native.Logfile {
                    LoggerName=sessionName,ProcessTraceMode=0x100|0x10000000,
                    EventRecordCallback=callback
                };
                consumer=Native.OpenTrace(ref logfile);
                if(consumer==UInt64.MaxValue) {
                    SetFailure(Error("打开进程网络采集",unchecked((uint)Marshal.GetLastWin32Error())));
                    StopSession();return false;
                }
                clock.Start();previousTime=0;
                AppDomain.CurrentDomain.ProcessExit+=OnProcessExit;
                worker=new Thread(Consume){IsBackground=true,Name="Process network ETW"};
                worker.Start();return true;
            } finally {Marshal.FreeHGlobal(properties);}
        }

        internal ProcessTrafficSnapshot Sample() {
            var snapshot=new ProcessTrafficSnapshot();
            lock(gate) {
                if(!started || disposed || failure!=null) {
                    snapshot.Message=failure??(disposed?"采集已关闭":"等待采样");return snapshot;
                }
                if(clock.Elapsed.TotalSeconds<1){snapshot.Message="正在采样…";return snapshot;}
            }
            IntPtr properties=MakeProperties();
            try {
                uint result=Native.ControlTrace(session,null,properties,0);
                if(result!=0) {
                    SetFailure(Error("读取进程网络采集状态",result));
                    snapshot.Message=failure;return snapshot;
                }
                var status=(Native.Properties)Marshal.PtrToStructure(properties,typeof(Native.Properties));
                snapshot.EventsLost=status.EventsLost;
                snapshot.BuffersLost=(long)status.LogBuffersLost+status.RealTimeBuffersLost;
            } finally {Marshal.FreeHGlobal(properties);}
            Dictionary<int,Bytes> interval;
            double elapsed;
            lock(gate) {
                if(failure!=null){snapshot.Message=failure;return snapshot;}
                double now=clock.Elapsed.TotalSeconds;elapsed=now-previousTime;
                if(elapsed<=0){snapshot.Message="正在采样…";return snapshot;}
                previousTime=now;
                interval=new Dictionary<int,Bytes>(pending);pending.Clear();
                snapshot.Incomplete=snapshot.EventsLost>0 || snapshot.BuffersLost>0 || unsupported>0;
                snapshot.Message=snapshot.EventsLost>0 || snapshot.BuffersLost>0?"采集发生丢失，速率可能偏低":
                    (unsupported>0?"存在无法解析的网络事件，速率可能偏低":"每秒更新 · 点击速度表头排序");
            }
            // Do not turn a sleep/resume gap into a plausible current rate.
            if(elapsed>5){snapshot.Message="正在重新采样…";return snapshot;}
            foreach(var entry in interval) {
                var row=new ProcessTrafficRow {ProcessId=entry.Key,
                    Upload=entry.Value.Upload/elapsed,Download=entry.Value.Download/elapsed};
                ReadProcessIdentity(row);
                snapshot.Rows.Add(row);
            }
            snapshot.Available=true;return snapshot;
        }

        private void Consume() {
            uint result=Native.ProcessTrace(new[]{consumer},1,IntPtr.Zero,IntPtr.Zero);
            lock(gate) {
                if(!stopping)failure=result==0?"进程网络采集已停止":Error("处理进程网络事件",result);
            }
        }

        private void OnEvent(ref Native.EventRecord record) {
            Guid provider=record.Header.ProviderId;
            if(provider!=TcpIp && provider!=UdpIp)return;
            byte opcode=record.Header.Descriptor.Opcode;
            bool upload=opcode==10 || opcode==26;
            if(!upload && opcode!=11 && opcode!=27)return;
            // Microsoft MOF v1/v2 TCP/UDP schemas begin with uint32 PID and uint32 size.
            // Retransmit, connect and TCP-copy events are deliberately not counted again.
            byte version=record.Header.Descriptor.Version;
            if((version!=1 && version!=2) || record.UserDataLength<8 || record.UserData==IntPtr.Zero) {
                lock(gate){unsupported++;}return;
            }
            int pid=Marshal.ReadInt32(record.UserData);
            uint size=unchecked((uint)Marshal.ReadInt32(record.UserData,4));
            if(pid<0 || size==0)return;
            lock(gate) {
                if(stopping)return;
                Bytes bytes;
                if(!pending.TryGetValue(pid,out bytes)){bytes=new Bytes();pending.Add(pid,bytes);}
                if(upload)bytes.Upload+=size;else bytes.Download+=size;
            }
        }

        private static void ReadProcessIdentity(ProcessTrafficRow row) {
            if(row.ProcessId==0){row.Name="系统（PID 0）";return;}
            if(row.ProcessId==4){row.Name="System";return;}
            try {
                using(var process=Process.GetProcessById(row.ProcessId)) {
                    row.Name=process.ProcessName+".exe";
                    row.ExecutablePath=process.MainModule.FileName;
                }
            }
            catch(ArgumentException){if(row.Name==null)row.Name="已退出进程";}
            catch(InvalidOperationException){if(row.Name==null)row.Name="已退出进程";}
            catch(Win32Exception){if(row.Name==null)row.Name="进程名称不可读";}
            catch(System.Security.SecurityException){if(row.Name==null)row.Name="进程名称不可读";}
        }

        private IntPtr MakeProperties() {
            int header=Marshal.SizeOf(typeof(Native.Properties));
            byte[] name=Encoding.Unicode.GetBytes(sessionName+"\0");
            int length=header+name.Length;
            IntPtr pointer=Marshal.AllocHGlobal(length);
            Marshal.Copy(new byte[length],0,pointer,length);
            var properties=new Native.Properties {
                Wnode=new Native.Wnode {BufferSize=(uint)length,Guid=sessionGuid,ClientContext=1,Flags=0x20000},
                BufferSize=64,MinimumBuffers=16,MaximumBuffers=128,
                LogFileMode=0x100|0x02000000,FlushTimer=1,EnableFlags=0x00010000,
                LoggerNameOffset=(uint)header
            };
            Marshal.StructureToPtr(properties,pointer,false);Marshal.Copy(name,0,IntPtr.Add(pointer,header),name.Length);
            return pointer;
        }

        private void SetFailure(string message){lock(gate){failure=message;pending.Clear();}}
        private static string Error(string action,uint result) {
            if(result==5)return "进程网速采集需要管理员权限，请以管理员身份打开分流守卫";
            if(result==1450)return "系统网络采集会话资源不足，请关闭其他网络诊断后重试";
            return action+"失败（Windows 错误 "+result+"）";
        }
        private void StopSession() {
            if(session==0)return;
            IntPtr properties=MakeProperties();
            try {
                uint result=Native.ControlTrace(session,null,properties,1);
                if(result!=0 && result!=4201)SetFailure(Error("停止进程网络采集",result));
                session=0;
            } finally {Marshal.FreeHGlobal(properties);}
        }
        private void OnProcessExit(object sender,EventArgs args){Dispose();}
        public void Dispose() {
            lock(gate){if(disposed)return;disposed=true;stopping=true;pending.Clear();}
            AppDomain.CurrentDomain.ProcessExit-=OnProcessExit;
            if(consumer!=UInt64.MaxValue) {
                uint result=Native.CloseTrace(consumer);
                if(result!=0 && result!=7007)SetFailure(Error("关闭进程网络采集",result));
                consumer=UInt64.MaxValue;
            }
            StopSession();
            if(worker!=null && worker!=Thread.CurrentThread && !worker.Join(2000))
                SetFailure("网络采集线程尚未退出，关闭会话已请求");
            clock.Stop();
        }

        private sealed class Bytes {internal long Upload,Download;}

        private static class Native {
            [UnmanagedFunctionPointer(CallingConvention.Winapi)]
            internal delegate void EventCallback(ref EventRecord record);
            [DllImport("advapi32.dll",EntryPoint="StartTraceW",CharSet=CharSet.Unicode)]
            internal static extern uint StartTrace(out ulong session,string name,IntPtr properties);
            [DllImport("advapi32.dll",EntryPoint="ControlTraceW",CharSet=CharSet.Unicode)]
            internal static extern uint ControlTrace(ulong session,string name,IntPtr properties,uint control);
            [DllImport("advapi32.dll",EntryPoint="OpenTraceW",CharSet=CharSet.Unicode,SetLastError=true)]
            internal static extern ulong OpenTrace(ref Logfile logfile);
            [DllImport("advapi32.dll")]
            internal static extern uint ProcessTrace([In] ulong[] handles,uint count,IntPtr start,IntPtr end);
            [DllImport("advapi32.dll")]
            internal static extern uint CloseTrace(ulong handle);

            [StructLayout(LayoutKind.Sequential)]
            internal struct Wnode {
                internal uint BufferSize,ProviderId;
                internal ulong HistoricalContext;
                internal long TimeStamp;
                internal Guid Guid;
                internal uint ClientContext,Flags;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct Properties {
                internal Wnode Wnode;
                internal uint BufferSize,MinimumBuffers,MaximumBuffers,MaximumFileSize,LogFileMode,FlushTimer,EnableFlags;
                internal int AgeLimit;
                internal uint NumberOfBuffers,FreeBuffers,EventsLost,BuffersWritten,LogBuffersLost,RealTimeBuffersLost;
                internal IntPtr LoggerThreadId;
                internal uint LogFileNameOffset,LoggerNameOffset;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct Descriptor {
                internal ushort Id;
                internal byte Version,Channel,Level,Opcode;
                internal ushort Task;
                internal ulong Keyword;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct Header {
                internal ushort Size,HeaderType,Flags,EventProperty;
                internal uint ThreadId,ProcessId;
                internal long TimeStamp;
                internal Guid ProviderId;
                internal Descriptor Descriptor;
                internal ulong ProcessorTime;
                internal Guid ActivityId;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct EventRecord {
                internal Header Header;
                internal uint BufferContext;
                internal ushort ExtendedDataCount,UserDataLength;
                internal IntPtr ExtendedData,UserData,UserContext;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct LegacyHeader {
                internal ushort Size,FieldType;
                internal uint Version,ThreadId,ProcessId;
                internal long TimeStamp;
                internal Guid Guid;
                internal ulong ProcessorTime;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct LegacyEvent {
                internal LegacyHeader Header;
                internal uint InstanceId,ParentInstanceId;
                internal Guid ParentGuid;
                internal IntPtr MofData;
                internal uint MofLength,ClientContext;
            }
            [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)]
            internal struct TimeZone {
                internal int Bias;
                [MarshalAs(UnmanagedType.ByValTStr,SizeConst=32)] internal string StandardName;
                internal SystemTime StandardDate;
                internal int StandardBias;
                [MarshalAs(UnmanagedType.ByValTStr,SizeConst=32)] internal string DaylightName;
                internal SystemTime DaylightDate;
                internal int DaylightBias;
            }
            [StructLayout(LayoutKind.Sequential)]
            internal struct SystemTime {internal ushort Year,Month,DayOfWeek,Day,Hour,Minute,Second,Milliseconds;}
            [StructLayout(LayoutKind.Sequential)]
            internal struct LogfileHeader {
                internal uint BufferSize,Version,ProviderVersion,NumberOfProcessors;
                internal long EndTime;
                internal uint TimerResolution,MaximumFileSize,LogFileMode,BuffersWritten;
                internal Guid LogInstanceGuid;
                internal IntPtr LoggerName,LogFileName;
                internal TimeZone TimeZone;
                internal long BootTime,PerfFreq,StartTime;
                internal uint ReservedFlags,BuffersLost;
            }
            [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)]
            internal struct Logfile {
                internal string LogFileName,LoggerName;
                internal long CurrentTime;
                internal uint BuffersRead,ProcessTraceMode;
                internal LegacyEvent CurrentEvent;
                internal LogfileHeader LogfileHeader;
                internal IntPtr BufferCallback;
                internal uint BufferSize,Filled,EventsLost;
                internal EventCallback EventRecordCallback;
                internal uint IsKernelTrace;
                internal IntPtr Context;
            }
        }
    }
}

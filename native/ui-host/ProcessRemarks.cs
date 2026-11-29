using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Security.Cryptography;
using System.Text;
using System.Web.Script.Serialization;

namespace SplitTunnel.UI {
    // Persist executable identities and remarks only. PID and traffic samples never enter this file.
    internal sealed class ProcessRemarkStore {
        internal const int MaximumRemarkLength=200;
        internal const string UnreadableInformationRemark="程序信息不可读，可手动备注";
        internal Func<string,string,string> ResolveRemark=ResolveLocalRemark;
        private readonly object gate=new object();
        private readonly string filePath;
        private readonly JavaScriptSerializer codec=new JavaScriptSerializer {MaxJsonLength=1024*1024};
        private Dictionary<string,string> remarks=new Dictionary<string,string>(StringComparer.OrdinalIgnoreCase);
        private byte[] fileHash;

        internal ProcessRemarkStore(string filePath) {
            if(String.IsNullOrWhiteSpace(filePath))throw new ArgumentException("备注缓存路径不能为空。","filePath");
            this.filePath=Path.GetFullPath(filePath);
            byte[] content=ReadFile();
            if(content==null)return;
            try {
                string json=new UTF8Encoding(false,true).GetString(content);
                if(json.Length>0 && json[0]=='\uFEFF')json=json.Substring(1);
                var root=codec.DeserializeObject(json) as Dictionary<string,object>;
                object version,entries;
                if(root==null || root.Count!=2 || !root.TryGetValue("version",out version) || !(version is int) || (int)version!=1 || !root.TryGetValue("remarks",out entries))
                    throw new InvalidDataException("备注缓存格式或版本不受支持。");
                var rows=entries as object[];
                if(rows==null || rows.Length>10000)throw new InvalidDataException("备注缓存条目不合法。");
                foreach(var value in rows) {
                    var row=value as Dictionary<string,object>;object identity,note;
                    if(row==null || row.Count!=2 || !row.TryGetValue("identity",out identity) || !(identity is string) || !row.TryGetValue("remark",out note) || !(note is string))
                        throw new InvalidDataException("备注缓存条目格式不合法。");
                    string key=(string)identity,remark=(string)note;
                    ValidateIdentity(key);ValidateRemark(remark);
                    if(remarks.ContainsKey(key))throw new InvalidDataException("备注缓存包含重复程序身份。");
                    remarks.Add(key,remark);
                }
                fileHash=Hash(content);
            } catch(Exception ex) {
                if(ex is OutOfMemoryException || ex is StackOverflowException)throw;
                throw new InvalidDataException("备注缓存无法读取，请保留原文件并修复或移走后重新打开："+this.filePath,ex);
            }
        }

        internal string Get(string executablePath,string processName) {
            string key=Identity(executablePath,processName);
            lock(gate) {
                string remark;
                if(remarks.TryGetValue(key,out remark))return remark;
                remark=ResolveRemark(key.StartsWith("path:",StringComparison.Ordinal)?key.Substring(5):null,NormalName(processName));
                remark=remark??"";ValidateRemark(remark);
                var proposed=new Dictionary<string,string>(remarks,StringComparer.OrdinalIgnoreCase);proposed.Add(key,remark);
                Save(proposed);remarks=proposed;return remark;
            }
        }

        internal void Set(string executablePath,string processName,string remark) {
            string key=Identity(executablePath,processName);
            remark=(remark??"").Trim();ValidateRemark(remark);
            lock(gate) {
                string existing;
                if(remarks.TryGetValue(key,out existing) && existing==remark)return;
                var proposed=new Dictionary<string,string>(remarks,StringComparer.OrdinalIgnoreCase);proposed[key]=remark;
                Save(proposed);remarks=proposed;
            }
        }

        private byte[] ReadFile() {
            try {
                using(var stream=new FileStream(filePath,FileMode.Open,FileAccess.Read,FileShare.Read)) {
                    if(stream.Length>1024*1024)throw new InvalidDataException("备注缓存超过 1 MB。");
                    using(var copy=new MemoryStream()){stream.CopyTo(copy);return copy.ToArray();}
                }
            } catch(FileNotFoundException){return null;}
            catch(DirectoryNotFoundException){return null;}
        }

        // PublishTemporary 把写好的临时文件换成正式文件。Windows 上 File.Replace 会因为
        // 目标文件被短暂占用（杀毒扫描、索引服务，或刚关闭的写句柄还没释放）报
        // “无法删除要被替换的文件 / 另一个程序正在使用此文件”，这不是权限问题，
        // 重试几次就能成功。直接把它当成权限错误报给用户会误导排查方向。
        private static void PublishTemporary(string temporary,string filePath,bool create) {
            Exception last=null;
            for(int attempt=0;attempt<5;attempt++){
                try {
                    if(create)File.Move(temporary,filePath);else File.Replace(temporary,filePath,null);
                    return;
                } catch(IOException ex) { last=ex; }
                catch(UnauthorizedAccessException ex) { last=ex; }
                System.Threading.Thread.Sleep(40*(attempt+1));
            }
            throw last;
        }

        private void Save(Dictionary<string,string> proposed) {
            if(proposed.Count>10000)throw new IOException("备注缓存已达到 10000 个程序身份的上限。");
            // Refuse to overwrite a cache changed by another window/process after our single load.
            byte[] current=ReadFile();
            if((current==null)!=(fileHash==null) || (current!=null && !Hash(current).SequenceEqual(fileHash)))
                throw new IOException("备注缓存已在外部修改，请重新打开进程网速弹窗后再编辑。原文件已保留。");
            var entries=proposed.OrderBy(x=>x.Key,StringComparer.OrdinalIgnoreCase).Select(x=>new Dictionary<string,object>{{"identity",x.Key},{"remark",x.Value}}).ToArray();
            byte[] content=new UTF8Encoding(false).GetBytes(codec.Serialize(new Dictionary<string,object>{{"version",1},{"remarks",entries}}));
            if(content.Length>1024*1024)throw new IOException("备注缓存不能超过 1 MB。");
            string directory=Path.GetDirectoryName(filePath);
            string temporary=Path.Combine(directory,Path.GetFileName(filePath)+"."+Guid.NewGuid().ToString("N")+".tmp");
            try {
                Directory.CreateDirectory(directory);
                using(var stream=new FileStream(temporary,FileMode.CreateNew,FileAccess.Write,FileShare.None)) {
                    stream.Write(content,0,content.Length);stream.Flush(true);
                }
                PublishTemporary(temporary,filePath,fileHash==null);
                fileHash=Hash(content);
            } catch(Exception ex) {
                if(ex is OutOfMemoryException || ex is StackOverflowException)throw;
                try {if(File.Exists(temporary))File.Delete(temporary);}
                catch(Exception cleanup) {throw new IOException("备注缓存保存失败，临时文件清理也失败："+temporary,new AggregateException(ex,cleanup));}
                throw new IOException("备注缓存保存失败，未更新内存备注。请检查缓存目录写入权限："+filePath,ex);
            }
        }

        private static byte[] Hash(byte[] bytes){using(var hash=SHA256.Create())return hash.ComputeHash(bytes);}
        private static string Identity(string executablePath,string processName) {
            if(!String.IsNullOrWhiteSpace(executablePath)) {
                string path=executablePath.Trim();
                bool drive=path.Length>=3 && Char.IsLetter(path[0]) && path[1]==':' && (path[2]=='\\' || path[2]=='/');
                bool unc=path.StartsWith("\\\\",StringComparison.Ordinal) || path.StartsWith("//",StringComparison.Ordinal);
                if(!drive && !unc)
                    throw new ArgumentException("程序身份需要完整可执行文件路径。","executablePath");
                return "path:"+Path.GetFullPath(path);
            }
            string name=NormalName(processName);
            if(String.IsNullOrWhiteSpace(name) || name=="已退出进程" || name=="进程名称不可读" || name=="系统（PID 0）")
                throw new ArgumentException("缺少可确认的程序身份，不能保存备注。","processName");
            return "name:"+name;
        }
        private static string NormalName(string processName) {
            string name=Path.GetFileName((processName??"").Trim()).ToLowerInvariant();
            return name.EndsWith(".exe",StringComparison.Ordinal)?name.Substring(0,name.Length-4):name;
        }
        private static void ValidateIdentity(string identity) {
            string canonical;
            if(identity.StartsWith("path:",StringComparison.Ordinal))canonical=Identity(identity.Substring(5),null);
            else if(identity.StartsWith("name:",StringComparison.Ordinal))canonical=Identity(null,identity.Substring(5));
            else throw new InvalidDataException("未知备注身份类型。");
            if(!String.Equals(identity,canonical,StringComparison.OrdinalIgnoreCase))throw new InvalidDataException("备注程序身份未规范化。");
        }
        private static void ValidateRemark(string remark) {
            if(remark==null || remark.Length>MaximumRemarkLength || remark.Any(c=>Char.IsControl(c)))
                throw new ArgumentException("备注必须为不超过 200 字符的单行文字。","remark");
        }

        private static string ResolveLocalRemark(string executablePath,string processName) {
            string name=NormalName(executablePath??processName);
            if(executablePath==null)return NameOnlyRemark(name);
            FileVersionInfo info;
            try {info=FileVersionInfo.GetVersionInfo(executablePath);}
            catch(IOException){return UnreadableInformationRemark;}
            catch(UnauthorizedAccessException){return UnreadableInformationRemark;}
            catch(Win32Exception){return UnreadableInformationRemark;}
            catch(System.Security.SecurityException){return UnreadableInformationRemark;}
            string product=(info.ProductName??"").ToLowerInvariant(),company=(info.CompanyName??"").ToLowerInvariant();
            string text=product+" "+(info.FileDescription??"").ToLowerInvariant();
            switch(name) {
                case "chrome":if(Has(text,"chrome") && Has(company,"google"))return "谷歌 Chrome 浏览器";break;
                case "msedge":if(Has(text,"edge") && Has(company,"microsoft"))return "微软 Edge 浏览器";break;
                case "wechat":case "weixin":if(Has(text,"wechat","weixin","微信") && Has(company,"tencent","腾讯"))return "微信聊天程序";break;
                case "onedrive":if(Has(text,"onedrive") && Has(company,"microsoft"))return "微软 OneDrive 文件同步";break;
                case "steam":if(Has(text,"steam") && Has(company,"valve"))return "Steam 游戏平台";break;
                case "openconnect":if(Has(text,"openconnect"))return "OpenConnect VPN 客户端";break;
                case "sing-box":if(Has(text,"sing-box") && Has(company,"sagernet"))return "sing-box 网络代理程序";break;
                case "anyconnect-split":if(Has(text,"anyconnect split tunnel","分流守卫"))return "分流守卫桌面程序";break;
                case "chatgpt":
                    if(Has(text,"codex") && Has(company,"openai"))return "Codex 桌面界面";
                    if(Has(text,"chatgpt") && Has(company,"openai"))return "ChatGPT 聊天桌面程序";
                    break;
                case "codex":if(Has(text,"codex") && Has(company,"openai"))return "Codex 开发辅助程序";break;
                case "python":case "pythonw":if(Has(text,"python") && Has(company,"python software foundation"))return "Python 脚本运行程序";break;
                case "gameviewer":if(Has(text,"gameviewer","游戏查看器"))return "GameViewer 程序（用途以本机软件为准）";break;
                // Official product: https://www.eaglecloud.com/ (云枢办公安全).
                case "yunshu":if(Has(text,"yunshu") && Has(company,"eagle cloud"))return "亿格云枢办公安全客户端";break;
                case "svchost":if(Has(text,"windows") && Has(company,"microsoft"))return "Windows 服务宿主程序";break;
                case "system":if(Has(text,"windows") && Has(company,"microsoft"))return "Windows 系统进程";break;
                case "explorer":if(Has(text,"windows") && Has(company,"microsoft"))return "Windows 桌面与文件资源管理器";break;
                case "feishu":case "lark":if(Has(text,"feishu","lark","飞书") && Has(company,"bytedance","字节","飞书"))return "飞书办公与沟通程序";break;
                case "qqpcmgr":case "qmui":if(Has(text,"qqpcmgr","qqpcmanager","电脑管家") && Has(company,"tencent","腾讯"))return "腾讯电脑管家";break;
                case "douyin":if(Has(text,"douyin","抖音") && Has(company,"bytedance","字节","微播视界"))return "抖音桌面程序";break;
            }
            // Chinese local version metadata describes this exact executable, including unknown names.
            foreach(string value in new[]{info.FileDescription,info.ProductName})
                if(!String.IsNullOrWhiteSpace(value) && value.Length<=MaximumRemarkLength && value.Any(c=>c>='\u4e00' && c<='\u9fff') && !value.Any(c=>Char.IsControl(c)))return value.Trim();
            return "";
        }
        private static bool Has(string text,params string[] values){return values.Any(value=>text.IndexOf(value,StringComparison.Ordinal)>=0);}
        private static string NameOnlyRemark(string name) {
            string remark;
            switch(name) {
                case "chrome":remark="Chrome 浏览器";break;
                case "msedge":remark="Edge 浏览器";break;
                case "wechat":case "weixin":remark="微信聊天程序";break;
                case "onedrive":remark="OneDrive 文件同步";break;
                case "steam":remark="Steam 游戏平台";break;
                case "openconnect":remark="OpenConnect VPN 客户端";break;
                case "sing-box":remark="sing-box 网络代理程序";break;
                case "anyconnect-split":remark="分流守卫桌面程序";break;
                case "chatgpt":remark="ChatGPT 聊天桌面程序";break;
                case "codex":remark="Codex 开发辅助程序";break;
                case "python":case "pythonw":remark="Python 脚本运行程序";break;
                case "gameviewer":remark="GameViewer 程序";break;
                case "yunshu":remark="YunShu 程序";break;
                case "svchost":remark="Windows 服务宿主程序";break;
                case "system":remark="Windows 系统进程";break;
                case "explorer":remark="Windows 桌面与文件资源管理器";break;
                case "feishu":case "lark":remark="飞书办公与沟通程序";break;
                case "qqpcmgr":case "qmui":remark="腾讯电脑管家";break;
                case "douyin":remark="抖音桌面程序";break;
                default:return "";
            }
            return remark+"（按程序名识别）";
        }
    }
}

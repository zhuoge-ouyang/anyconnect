using System;
using System.Collections;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Text;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    internal sealed class ProfileSyncForm : Surface {
        internal readonly ListView Changes;
        internal readonly Button ApplyButton;
        internal object Result = new {ok=false,names=new string[0]};
        internal ProfileSyncForm(Dictionary<string,object> request):base("同步 Cisco 本机节点",new Size(780,550),Json.Text(request,"asset_root")) {
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;
            var preview=request["preview"] as Dictionary<string,object>;
            Label(this,20,16,740,30,"预览节点变更",17,true);
            var sources=Place(this,new TextBox{Multiline=true,ReadOnly=true,ScrollBars=ScrollBars.Vertical,Text="来源（本机 Cisco 配置）：\r\n"+String.Join("\r\n",Json.Strings(preview,"sources"))},20,58,740,72);
            Changes=Place(this,new ListView{View=View.Details,CheckBoxes=true,FullRowSelect=true,HideSelection=false},20,144,740,248);
            Changes.Columns.Add("节点",175);Changes.Columns.Add("变更",535);
            AddRows(preview,"added",true);AddRows(preview,"updated",false);
            Label(this,20,406,740,52,"勾选后才会添加或更新。源未列出 "+Rows(preview,"unlisted").Count()+" 项、受保护冲突 "+Rows(preview,"protected").Count()+" 项均保留；独立 ISP 不参与同步。\n保存后下次连接生效，当前连接保持运行。",10,false,Muted);
            Label(this,20,462,740,24,Changes.Items.Count==0?"没有新增或更新；当前列表无需同步。":"请核对来源和地址，再确认勾选项。",10,false,Muted);
            ApplyButton=Button(this,484,500,150,36,"确认勾选变更",ApplySelection,true);ApplyButton.Enabled=false;
            var cancel=Button(this,650,500,110,36,"取消",delegate{Close();});CancelButton=cancel;
            Changes.ItemChecked+=delegate{ApplyButton.Enabled=Changes.CheckedItems.Count>0;};
        }
        private static IEnumerable<Dictionary<string,object>> Rows(Dictionary<string,object> value,string key){
            object raw;if(value==null||!value.TryGetValue(key,out raw)||!(raw is IEnumerable))return Enumerable.Empty<Dictionary<string,object>>();
            return ((IEnumerable)raw).Cast<object>().OfType<Dictionary<string,object>>();
        }
        private void AddRows(Dictionary<string,object> preview,string key,bool added){foreach(var row in Rows(preview,key)){
            var item=new ListViewItem(Json.Text(row,"name")){Tag=Json.Text(row,"name")};
            item.SubItems.Add(added?"新增 → "+Json.Text(row,"after"):Json.Text(row,"before")+" → "+Json.Text(row,"after"));Changes.Items.Add(item);
        }}
        internal void ApplySelection(){if(Changes.CheckedItems.Count==0)return;Result=new {ok=true,names=Changes.CheckedItems.Cast<ListViewItem>().Select(i=>Convert.ToString(i.Tag)).ToArray()};Close();}
    }

    internal sealed class DiagnosticsForm : Surface {
        internal readonly TextBox Preview;
        internal readonly Button Save;
        internal DiagnosticsForm(Dictionary<string,object> request):base("网络诊断与脱敏导出",new Size(780,570),Json.Text(request,"asset_root")) {
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;
            Label(this,20,16,740,30,"诊断预览",17,true);
            Label(this,20,54,740,48,"已隐藏常见账号、令牌等敏感字段。请检查预览中的自由文本和网络地址后保存。\n报告只保存在你选择的位置，不会自动上传。",10,false,Muted);
            Preview=Place(this,new TextBox{Multiline=true,ReadOnly=true,ScrollBars=ScrollBars.Both,WordWrap=false,Text=Json.Text(request,"report").Replace("\r\n","\n").Replace("\n","\r\n"),Font=new Font(FontFamily.GenericMonospace,10)},20,114,740,386);
            Save=Button(this,484,520,150,36,"保存脱敏报告",SavePreview,true);
            var close=Button(this,650,520,110,36,"关闭",delegate{Close();});CancelButton=close;
        }
        private void SavePreview(){using(var picker=new SaveFileDialog{Title="保存诊断报告",Filter="文本报告 (*.txt)|*.txt",FileName="分流守卫诊断-"+DateTime.Now.ToString("yyyyMMdd-HHmmss")+".txt",OverwritePrompt=true}){
            if(picker.ShowDialog(this)!=DialogResult.OK)return;
            try{File.WriteAllText(picker.FileName,Preview.Text,new UTF8Encoding(true));MessageBox.Show(this,"报告已保存到你选择的位置。","诊断报告",MessageBoxButtons.OK,MessageBoxIcon.Information);}
            catch(Exception ex){MessageBox.Show(this,"保存失败："+ex.Message,"诊断报告",MessageBoxButtons.OK,MessageBoxIcon.Error);}
        }}
    }
}

using System;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    internal sealed class ProcessTrafficOrder {
        internal string Column="download";
        internal bool Descending=true;
        internal void Toggle(string column) {
            if(column!="upload"&&column!="download")return;
            Descending=Column==column?!Descending:true;Column=column;
        }
        internal List<ProcessTrafficRow> Apply(IEnumerable<ProcessTrafficRow> rows) {
            Func<ProcessTrafficRow,double> speed=r=>Column=="upload"?r.Upload:r.Download;
            return (Descending?rows.OrderByDescending(speed):rows.OrderBy(speed)).ThenBy(r=>r.ProcessId).ToList();
        }
    }

    internal sealed class ProcessTrafficForm : Surface {
        internal readonly DataGridView Items;
        internal readonly Label Notice,Empty,Caption,RemarkNotice;
        internal readonly Button CloseButton,EditButton;
        internal readonly ProcessTrafficOrder Order=new ProcessTrafficOrder();
        internal Func<bool> StartSource;
        internal Func<ProcessTrafficSnapshot> ReadSource;
        internal Action StopSource;
        internal Func<ProcessTrafficRow,string,string> EditRemark;
        internal bool RefreshEnabled=true;
        private readonly Timer timer=new Timer {Interval=1000};
        private readonly ToolTip tip=new ToolTip();
        private ProcessTrafficSnapshot latest=new ProcessTrafficSnapshot();
        private ProcessRemarkStore remarks;
        private string remarkFailure;
        private bool started,stopped;

        internal ProcessTrafficForm(string assets,string remarkFile=null):base("进程网速",new Size(760,455),assets) {
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;StartPosition=FormStartPosition.CenterParent;
            var reader=new ProcessTrafficReader();StartSource=reader.Start;ReadSource=reader.Sample;StopSource=reader.Dispose;
            Label(this,22,16,400,36,"进程网速",20,true);
            Notice=Label(this,22,60,716,26,"正在启动采集…",10,false,Muted);
            Items=Place(this,new DataGridView {
                ReadOnly=true,AllowUserToAddRows=false,AllowUserToDeleteRows=false,AllowUserToResizeRows=false,
                AllowUserToResizeColumns=false,RowHeadersVisible=false,MultiSelect=false,
                SelectionMode=DataGridViewSelectionMode.FullRowSelect,AutoSizeColumnsMode=DataGridViewAutoSizeColumnsMode.Fill,
                BackgroundColor=Color.White,BorderStyle=BorderStyle.None,CellBorderStyle=DataGridViewCellBorderStyle.SingleHorizontal,
                ColumnHeadersBorderStyle=DataGridViewHeaderBorderStyle.None,EnableHeadersVisualStyles=false,
                ColumnHeadersHeightSizeMode=DataGridViewColumnHeadersHeightSizeMode.DisableResizing,
                GridColor=Color.FromArgb(226,235,230),AccessibleName="进程上传和下载速度，点击速度表头排序"
            },22,98,716,225);
            Items.DefaultCellStyle=new DataGridViewCellStyle {Font=UiFont(11),ForeColor=Ink,BackColor=Color.White,SelectionBackColor=Color.FromArgb(232,247,242),SelectionForeColor=Ink,Padding=new Padding(10,0,10,0)};
            Items.ColumnHeadersDefaultCellStyle=new DataGridViewCellStyle {Font=UiFont(11),ForeColor=Ink,BackColor=Color.FromArgb(245,248,247),SelectionBackColor=Color.FromArgb(245,248,247),Padding=new Padding(10,0,10,0)};
            foreach(var column in new[]{new[]{"name","进程","24"},new[]{"remark","备注","28"},new[]{"pid","PID","12"},new[]{"upload","上传速度","18"},new[]{"download","下载速度","18"}}) {
                var c=new DataGridViewTextBoxColumn {Name=column[0],HeaderText=column[1],FillWeight=Int32.Parse(column[2]),SortMode=DataGridViewColumnSortMode.Programmatic};
                if(c.Name=="upload"||c.Name=="download")c.DefaultCellStyle.Alignment=DataGridViewContentAlignment.MiddleRight;
                if(c.Name=="pid")c.DefaultCellStyle.Padding=new Padding(6,0,6,0);
                Items.Columns.Add(c);
            }
            Items.ColumnHeaderMouseClick+=delegate(object sender,DataGridViewCellMouseEventArgs e){SelectSort(Items.Columns[e.ColumnIndex].Name);};
            Items.CellDoubleClick+=delegate(object sender,DataGridViewCellEventArgs e){if(e.RowIndex>=0)EditSelectedRemark();};
            Items.SelectionChanged+=delegate{UpdateEditButton();};
            Empty=Label(this,44,180,672,50,"正在采样…",11,false,Muted);Empty.TextAlign=ContentAlignment.MiddleCenter;
            Caption=Label(this,22,337,716,24,"每秒更新 · 点击速度表头切换升降序 · 双击行编辑备注",9,false,Muted);
            RemarkNotice=Label(this,22,368,716,26,"备注保存在本机，下次自动复用",9,false,Muted);
            EditButton=Button(this,22,409,108,34,"编辑备注",EditSelectedRemark);EditButton.Enabled=false;
            Label(this,150,407,470,38,"本机 TCP/UDP（含回环与 VPN 封装）\n进程统计与右侧网卡总速率口径不同",8.5f,false,Muted);
            CloseButton=Button(this,650,409,88,34,"关闭",Close,true);CancelButton=CloseButton;
            EditRemark=delegate(ProcessTrafficRow row,string current){using(var editor=new ProcessRemarkForm(assets,row,current))return editor.ShowDialog(this)==DialogResult.OK?editor.Value:null;};
            try{remarks=new ProcessRemarkStore(remarkFile??Path.Combine(assets,"data","process-remarks.json"));}
            catch(InvalidDataException ex){FailRemarks(ex.Message);}
            catch(IOException ex){FailRemarks(ex.Message);}
            catch(UnauthorizedAccessException ex){FailRemarks(ex.Message);}
            catch(System.Security.SecurityException ex){FailRemarks(ex.Message);}
            timer.Tick+=delegate{RefreshSample();};
            Shown+=delegate {
                started=true;bool ready=StartSource();RefreshSample();
                if(ready&&RefreshEnabled)timer.Start();
            };
            FormClosed+=delegate{Stop();};
            UpdateHeaders();LayoutForDisplay();
        }
        protected override void LayoutForDisplay() {
            // DataGridView scales its style fonts independently of Surface's geometry.
            // Keep point sizes fixed; the display DPI supplies the physical text size.
            Items.DefaultCellStyle.Font=UiFont(11);Items.ColumnHeadersDefaultCellStyle.Font=UiFont(11);
            foreach(DataGridViewColumn column in Items.Columns){column.DefaultCellStyle.Font=UiFont(11);column.HeaderCell.Style.Font=UiFont(11,column.Name==Order.Column);}
            Items.ColumnHeadersHeight=(int)Math.Round(32*DisplayScale);
            Items.RowTemplate.Height=(int)Math.Round(32*DisplayScale);
            foreach(DataGridViewRow row in Items.Rows)row.Height=Items.RowTemplate.Height;
        }
        internal void SelectSort(string column) {
            if(column!="upload"&&column!="download")return;
            Order.Toggle(column);UpdateHeaders();RenderSnapshot();
            if(Items.Rows.Count>0)Items.FirstDisplayedScrollingRowIndex=0;
        }
        private void UpdateHeaders() {
            foreach(DataGridViewColumn column in Items.Columns) {
                bool active=column.Name==Order.Column;
                column.HeaderCell.SortGlyphDirection=active?(Order.Descending?SortOrder.Descending:SortOrder.Ascending):SortOrder.None;
                column.HeaderCell.Style.BackColor=active?Color.FromArgb(225,244,240):Color.FromArgb(245,248,247);
                column.HeaderCell.Style.ForeColor=active?Cyan:Ink;
                column.HeaderCell.Style.Font=UiFont(11,active);
                if(column.Name=="upload"||column.Name=="download")column.HeaderCell.ToolTipText="点击按"+column.HeaderText+"排序，再次点击切换升降序";
            }
        }
        internal void RefreshSample() {Apply(ReadSource());}
        internal void Apply(ProcessTrafficSnapshot snapshot) {latest=snapshot;RenderSnapshot();}
        private static bool HasIdentity(ProcessTrafficRow row){return !String.IsNullOrEmpty(row.ExecutablePath)||row.Name=="System"||(row.Name!=null&&row.Name.EndsWith(".exe",StringComparison.OrdinalIgnoreCase));}
        private ProcessTrafficRow SelectedProcess(){return !latest.Available||Items.SelectedRows.Count==0?null:latest.Rows.FirstOrDefault(r=>r.ProcessId==Convert.ToInt32(Items.SelectedRows[0].Tag));}
        private void UpdateEditButton(){if(EditButton!=null){var row=SelectedProcess();EditButton.Enabled=remarks!=null&&row!=null&&HasIdentity(row);}}
        private void FailRemarks(string message){remarks=null;remarkFailure=message;RemarkNotice.Text="备注缓存不可用："+message;RemarkNotice.ForeColor=Amber;tip.SetToolTip(RemarkNotice,RemarkNotice.Text);UpdateEditButton();}
        private string RemarkFor(ProcessTrafficRow row){
            if(!HasIdentity(row))return "身份不可读";
            if(remarks==null)return "备注不可用";
            try{string remark=remarks.Get(row.ExecutablePath,row.Name);return remark.Length==0?"待备注":remark;}
            catch(InvalidDataException ex){FailRemarks(ex.Message);}
            catch(IOException ex){FailRemarks(ex.Message);}
            catch(UnauthorizedAccessException ex){FailRemarks(ex.Message);}
            catch(System.Security.SecurityException ex){FailRemarks(ex.Message);}
            return "备注不可用";
        }
        internal void EditSelectedRemark(){
            var row=SelectedProcess();if(remarks==null||row==null||!HasIdentity(row))return;
            bool updating=timer.Enabled;timer.Stop();var store=remarks;
            try{
                string current=store.Get(row.ExecutablePath,row.Name),value=EditRemark(row,current);
                if(value==null)return;
                if(remarks==null){RemarkSaveFailed("备注缓存已不可用，请修复后重新打开弹窗。");return;}
                store.Set(row.ExecutablePath,row.Name,value);
                RemarkNotice.Text="备注已保存，下次打开自动复用";RemarkNotice.ForeColor=Muted;
                RenderSnapshot();
            }
            catch(InvalidDataException ex){RemarkSaveFailed(ex.Message);}
            catch(IOException ex){RemarkSaveFailed(ex.Message);}
            catch(UnauthorizedAccessException ex){RemarkSaveFailed(ex.Message);}
            catch(System.Security.SecurityException ex){RemarkSaveFailed(ex.Message);}
            finally{if(updating&&!stopped&&!IsDisposed&&RefreshEnabled)timer.Start();}
        }
        private void RemarkSaveFailed(string message){RemarkNotice.Text="备注保存失败："+message;RemarkNotice.ForeColor=Amber;tip.SetToolTip(RemarkNotice,RemarkNotice.Text);}
        private void RenderSnapshot() {
            int first=Items.FirstDisplayedScrollingRowIndex;
            int selected=Items.SelectedRows.Count==0?-1:Convert.ToInt32(Items.SelectedRows[0].Tag);
            Items.Rows.Clear();Notice.Text=latest.Message;Notice.ForeColor=latest.Incomplete?Amber:Muted;tip.SetToolTip(Notice,latest.Message);
            if(latest.Available)foreach(var process in Order.Apply(latest.Rows)) {
                int index=Items.Rows.Add(process.Name,RemarkFor(process),process.ProcessId,TrafficSampler.Format(process.Upload),TrafficSampler.Format(process.Download));
                var row=Items.Rows[index];row.Tag=process.ProcessId;row.Height=Items.RowTemplate.Height;
                row.Cells["name"].ToolTipText=process.Name+(String.IsNullOrEmpty(process.ExecutablePath)?"":"\n"+process.ExecutablePath);
                row.Cells["remark"].ToolTipText=Convert.ToString(row.Cells["remark"].Value);
            }
            if(remarkFailure!=null)foreach(DataGridViewRow row in Items.Rows)row.Cells["remark"].Value="备注不可用";
            Empty.Visible=Items.Rows.Count==0;
            Empty.Text=latest.Available?"当前采样间隔没有进程传输流量":latest.Message;
            if(Empty.Visible)Empty.BringToFront();
            if(Items.Rows.Count>0) {
                var row=Items.Rows.Cast<DataGridViewRow>().FirstOrDefault(r=>Convert.ToInt32(r.Tag)==selected)??Items.Rows[0];
                Items.CurrentCell=row.Cells[0];row.Selected=true;
                if(first>=0)Items.FirstDisplayedScrollingRowIndex=Math.Min(first,Items.Rows.Count-1);
            }
            UpdateEditButton();
        }
        private void Stop() {
            if(stopped)return;stopped=true;timer.Stop();
            if(started)StopSource();
        }
        protected override void Dispose(bool disposing) {
            if(disposing){Stop();timer.Dispose();tip.Dispose();}
            base.Dispose(disposing);
        }
    }

    internal sealed class ProcessRemarkForm : Surface {
        internal readonly TextBox Input;
        internal readonly Button Save,Cancel;
        internal string Value{get{return Input.Text.Trim();}}
        internal ProcessRemarkForm(string assets,ProcessTrafficRow row,string current):base("编辑进程备注",new Size(520,310),assets){
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;StartPosition=FormStartPosition.CenterParent;
            Label(this,22,18,476,34,"编辑进程备注",18,true);
            var identity=Label(this,22,64,476,60,row.Name+"\n"+(String.IsNullOrEmpty(row.ExecutablePath)?"程序路径不可读；此备注按进程名称保存":row.ExecutablePath),9,false,Muted);
            identity.AutoEllipsis=true;
            Label(this,22,137,476,24,"备注",10,true);
            Input=Place(this,new TextBox{Text=current,MaxLength=200,Font=UiFont(11),AccessibleName="中文进程备注"},22,166,476,30);
            Cue(Input,"例如：微信、云盘同步、下载工具");
            Label(this,22,207,476,24,"保存在本机，程序下次启动后继续显示",9,false,Muted);
            Cancel=Button(this,302,254,88,34,"取消",delegate{DialogResult=DialogResult.Cancel;});CancelButton=Cancel;
            Save=Button(this,410,254,88,34,"保存",delegate{DialogResult=DialogResult.OK;},true);AcceptButton=Save;
            Shown+=delegate{Input.Focus();Input.SelectAll();};
        }
    }
}

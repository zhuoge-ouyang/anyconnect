using System;
using System.Collections.Generic;
using System.Drawing;
using System.Linq;
using System.Windows.Forms;

namespace SplitTunnel.UI {
    internal sealed class WebsitePlan {
        internal string Host,Name;
        internal string[] Domains,Purposes;
        internal bool Known {get{return Domains.Length>0;}}
        internal static WebsitePlan Create(Dictionary<string,object> state,string host){
            object raw;var groups=state!=null&&state.TryGetValue("website_groups",out raw)?raw as System.Collections.IEnumerable:null;
            if(groups!=null)foreach(var item in groups){
                var group=item as Dictionary<string,object>;object entries;
                if(group==null||!group.TryGetValue("domains",out entries))continue;
                var values=entries as System.Collections.IEnumerable;if(values==null)continue;
                var domains=values.Cast<object>().OfType<Dictionary<string,object>>().ToArray();
                if(domains.Any(d=>host==Json.Text(d,"domain")||host.EndsWith("."+Json.Text(d,"domain"),StringComparison.Ordinal))){
                    return new WebsitePlan{Host=host,Name=Json.Text(group,"name"),Domains=domains.Select(d=>Json.Text(d,"domain")).ToArray(),Purposes=domains.Select(d=>Json.Text(d,"purpose")).ToArray()};
                }
            }
            return new WebsitePlan{Host=host,Name="当前域名",Domains=new string[0],Purposes=new string[0]};
        }
        internal bool HasMissing(Dictionary<string,object> state){var current=Json.Strings(state,"foreign_domains");return Domains.Any(d=>!current.Contains(d));}
    }

    internal sealed class WebsitePreviewForm : Surface {
        internal readonly Button AddWebsite,AddHost,Cancel;
        internal readonly TextBox Details;
        internal string SelectedAction;
        internal WebsitePreviewForm(string root,WebsitePlan plan,Dictionary<string,object> state):base("网站规则预览",new Size(600,450),root){
            FormBorderStyle=FormBorderStyle.FixedDialog;MaximizeBox=false;MinimizeBox=false;StartPosition=FormStartPosition.CenterParent;
            Label(this,22,18,556,32,plan.Known?"识别到 "+plan.Name:"仅识别到当前域名",16,true);
            Label(this,22,58,556,40,"输入："+plan.Host,10,false,Muted);
            string text;
            if(plan.Known){var existing=Json.Strings(state,"foreign_domains");text="建议一起加入国外白名单：\r\n\r\n"+String.Join("\r\n\r\n",plan.Domains.Select((d,i)=>d+"  "+(existing.Contains(d)?"（已添加）":"（待添加）")+"\r\n"+plan.Purposes[i]));}
            else text="暂时没有这个网站的已确认关联域名。\r\n\r\n仅添加 "+plan.Host+" 及其子域；不会自动覆盖父域、同级域名或其他图片、脚本和接口域名。\r\n\r\n若页面空白或图片不显示，可能仍需要补充资源域名。";
            if(Json.Text(state,"backend")=="cisco_static")text+="\r\n\r\n当前是静态路由后端：域名规则仅解析当时的主机 IP，不能保证子域和后续资源覆盖。";
            Details=Place(this,new TextBox{Text=text,Multiline=true,ReadOnly=true,ScrollBars=ScrollBars.Vertical,BorderStyle=BorderStyle.FixedSingle,BackColor=Color.White,Font=UiFont(10)},22,102,556,244);
            Label(this,22,354,556,36,"这是已确认的规则组，不是实时网页扫描；添加后仍需验证访问。",9,false,Muted);
            AddWebsite=Button(this,22,398,188,34,"添加网站规则",delegate{SelectedAction="add_foreign_site";DialogResult=DialogResult.OK;},true);AddWebsite.Enabled=plan.Known&&plan.HasMissing(state);
            AddHost=Button(this,222,398,188,34,"仅添加当前域名",delegate{SelectedAction="add_foreign_domain";DialogResult=DialogResult.OK;});AddHost.Enabled=!Json.Strings(state,"foreign_domains").Contains(plan.Host);
            Cancel=Button(this,430,398,148,34,"取消",delegate{DialogResult=DialogResult.Cancel;});CancelButton=Cancel;
            Shown+=delegate{Details.Select(0,0);ActiveControl=AddWebsite.Enabled?AddWebsite:AddHost;};
        }
    }

    internal static class WebsiteRules {
        internal static string Preview(Form owner,string root,WebsitePlan plan,Dictionary<string,object> state){using(var form=new WebsitePreviewForm(root,plan,state))return form.ShowDialog(owner)==DialogResult.OK?form.SelectedAction:null;}
        internal static bool Busy(Dictionary<string,object> state){return state==null||Json.Flag(state,"connection_busy")||Json.Text(state,"whitelist_status")=="applying";}
    }
}

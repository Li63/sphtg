<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>来客营销伴侣 · 控件评审</title>
<style>
:root{--paper:#f6f7f5;--card:white;--ink:#193549;--grey:#526978;--line:#dce4e6;--green:#00665c;--brown:#97521d;--mint:#e4f3eb}
*{box-sizing:border-box}body{margin:0;background:var(--paper);color:var(--ink);font:14px/1.62 system-ui,'Microsoft YaHei',sans-serif}button,input,select{font:inherit;color:inherit}button,select{cursor:pointer}a{color:var(--green)}button{border:0;background:none;padding:0}button:focus-visible,select:focus-visible,input:focus-visible{outline:3px solid #ed9a56;outline-offset:2px}
header{background:#12394a;color:white}.bar,.wrap{width:min(1700px,95vw);margin:auto;display:flex}.bar{align-items:center;gap:14px;padding:17px 0}.brand{font-size:19px;font-weight:700}.badge{color:#bfdbdc;letter-spacing:.07em;font-size:13px}.bar button{margin-left:auto;color:#f3fbf9;border-bottom:1px solid #719499}
.wrap{gap:28px;align-items:flex-start}aside{width:220px;flex-shrink:0;position:sticky;top:0;max-height:100vh;overflow:auto;padding-top:23px;padding-bottom:20px}#side button{display:flex;width:100%;justify-content:space-between;padding:10px 12px;border-radius:5px;align-items:center;text-align:left;gap:12px}#side button:hover{background:#e7eeeb}#side button.active{background:#125952;color:white}#side button i{font:12px/1.3 Consolas,monospace;opacity:.8}aside h3,.over{font:600 12px/1.5 system-ui;letter-spacing:.13em;color:var(--grey);margin:0 10px 10px}#side .sdiv{height:1px;background:var(--line);margin:9px}aside p{font-size:13px;color:var(--grey);margin:16px 10px}main{flex:1;min-width:0;padding:26px 0 45px}.over{margin-left:0;color:var(--green)}h1,h2,h3,p{margin:0}h1{font-size:30px;line-height:1.34;letter-spacing:.02em}.head{display:flex;align-items:flex-end;gap:15px;justify-content:space-between}.head p{margin-top:7px;color:var(--grey)}.stat{color:var(--green);font-size:15px;font-weight:700;white-space:nowrap}.notice{font-size:14px;margin:17px 0 2px;background:#e7f0ea;padding:11px 17px;border-left:4px solid var(--green);border-radius:2px}.notice b{color:var(--green);margin-right:10px}
.panel{background:var(--paper);position:sticky;top:0;z-index:4;padding:15px 0 12px}.tools,.pills{display:flex;gap:8px;align-items:center;flex-wrap:wrap}.tools input,.tools select{background:#fff;border:1px solid #bfced0;border-radius:6px;padding:8px 11px;height:42px;min-width:0}.tools input{flex:1;min-width:min(218px,100%)}.tools select{max-width:min(30%,320px)}.tools button{color:var(--green);padding:5px}.pills{margin-top:10px}.pills button{border:1px solid #bccfce;padding:5px 12px;border-radius:24px;font-size:13px;background:white}.pills button[aria-pressed=true]{background:var(--ink);border-color:var(--ink);color:white}.pills .muted{margin-left:auto;color:var(--grey);font-size:12px}
table{width:100%;border-collapse:separate;border-spacing:0;background:white;table-layout:fixed;border:1px solid var(--line);border-radius:7px;overflow:hidden}th,td{padding:14px 13px;vertical-align:top;text-align:left;border-bottom:1px solid var(--line);overflow-wrap:anywhere}th{font-size:13px;color:white;letter-spacing:.08em;background:#173d4f;padding:12px 13px}td b{font-size:15px;display:block}td p{margin-top:4px}td small{display:block;color:var(--grey);font-size:12px;margin-top:5px}td .key{font:12px/1.4 Consolas,monospace;color:var(--grey);display:block;margin:0 0 7px}td .field{color:var(--green);font-size:16px}.context{font-size:12px;color:var(--grey);margin-top:2px}.permit{display:inline-block;padding:3px 7px;border-radius:4px;font-size:12px;color:#225b52;background:#e3f3eb;white-space:nowrap}.permit.proposed{background:#fdf0df;color:var(--brown)}.permit.known{background:#edf1f6;color:#405b74}tr.group td{background:#edf2f1;color:#164e4a;padding:8px 13px;font-weight:650}.group span{font-size:12px;color:var(--grey);font-weight:400;margin-left:12px}tbody tr:hover td{background:#f5faf7}.none{padding:35px;text-align:center;color:var(--grey);border:1px solid var(--line)}.pager{display:flex;justify-content:center;align-items:center;gap:18px;margin:18px 0 10px}.pager button{color:var(--green);border:1px solid #bdd1c9;padding:6px 14px;background:#fff;border-radius:5px}.pager button:disabled{opacity:.4;cursor:default}dialog{max-width:min(670px,95vw);max-height:88vh;border:0;border-radius:10px;padding:27px;color:var(--ink);line-height:1.8}dialog::backdrop{background:#102f3daf}dialog h2{margin-bottom:12px}dialog p{margin:10px 0}dialog b{color:var(--green);margin-right:10px}dialog button{float:right;border-bottom:1px solid var(--green)}dialog a{margin:8px 14px 0 0;display:inline-block}.end{color:var(--grey);font-size:13px;margin-top:18px}
@media(max-width:1150px){.wrap{gap:16px}aside{width:168px}th,td{padding:11px 9px}.tools select{max-width:26%}.pills .muted{display:none}}
@media(max-width:940px){.wrap{display:block}aside{position:static;width:100%;padding:12px 0 0}aside p,aside h3,.sdiv{display:none}#side{display:flex;gap:6px;overflow:auto;padding:5px 0}#side button{width:auto;white-space:nowrap;background:#e9efec;padding:8px 10px}main{padding-top:17px}.panel{position:static}.tools input{flex-basis:100%}.tools select{flex:1;max-width:43%}.head{align-items:flex-start}.notice{font-size:13px}h1{font-size:25px}.bar{padding:13px 0}.badge{display:none}}
@media(max-width:720px){.bar,.wrap{width:92%}.stat{font-size:13px}thead,colgroup{display:none}table,tbody,tr,td{display:block;width:100%}table{background:none;border:0}tr{background:white;border:1px solid var(--line);border-radius:8px;margin:0 0 12px;padding:12px 14px}tr.group{padding:0;border:0;margin-bottom:8px}tr.group td{padding:9px}td{border:0;padding:4px 0}td .key{float:right}td small{display:inline-block;margin:2px 10px 2px 0}td .field{display:inline-block;margin-right:7px}.step:before{content:attr(data-label);color:var(--green);font-weight:600;margin-right:9px;font-size:13px}.pills button{padding:5px 9px}.group span{display:none}td:last-child small{margin-left:8px}td b{font-size:14px}.bar button{white-space:nowrap}}
</style></head>
<body>
<header><div class="bar"><svg viewBox="0 0 34 34" width="32" height="32" aria-hidden="true"><rect x="1" y="1" width="32" height="32" rx="8" fill="#d6ede6"/><path d="M8 10H26 M8 17H19 M8 24H23" stroke="#0b594e" stroke-width="3"/><circle cx="25" cy="17" r="3" fill="#e18a39"/></svg><div class="brand">来客营销伴侣</div><span class="badge">产品评审　/　按钮与字段</span><button id="help">依据与原始手册 ↗</button></div></header>
<div class="wrap"><aside><h3>功能分组</h3><div id="side" aria-label="选择功能分组"></div><p>控件编号沿用原功能编号。请在 Excel 相同编号的黄色列记录决定和修改意见。</p></aside>
<main>
<div class="head"><div><div class="over" id="breadcrumb"></div><h1 id="name"></h1><p id="description"></p></div><span class="stat" id="n" aria-live="polite"></span></div>
<div class="notice" id="brief"></div>
<div class="panel"><div class="tools"><input type="search" placeholder="按名称、编号、用途查找，如 允许重复使用" id="q" aria-label="在当前分组搜索"><select id="page" aria-label="选择页面"></select><select id="basis" aria-label="选择依据"></select><button id="clear">重置</button></div><div class="pills"><button id="btnOnly">只看按钮</button><button id="named">只看原名</button><button id="propose">拟定与补充</button><button id="global">跨模块搜索</button><span class="muted">原名确认了名称，具体结果需实测</span></div></div>
<div id="area"></div>
<div class="pager" id="pager"><button id="prev">上一页</button><span id="pageNo"></span><button id="next">下一页</button></div>
<p class="end">按页面列出按钮、字段、状态及自动动作。表中只展示功能说明，点击筛选不会操作原系统。GEO 仅作已有能力对照。</p>
</main></div>
<dialog id="guide"><button id="close">关闭</button><h2>如何核对这张表</h2><p>先选左侧模块，再选择具体页面。用“只看按钮”和“只看原名”筛选出有原始名称依据的按钮。汇总数量包含字段、状态与操作，不能当作按钮数。</p><div id="legend"></div><h3>原始资料</h3><div id="links"></div></dialog>
<script>
const {groups,docs,tagDefs,original}=__PACK__;
const $=id=>document.getElementById(id),esc=v=>String(v).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;');
const all=groups.flatMap(g=>g.rows),routes=['matrix','live','viral','creative','store','groupbuy','crm','common','admin','agency','customer','geo'];
let at=0,pg=0,only=false,named=false,propose=false;
const extra=['混剪为明确需求，原站编辑器中的选片、编排与输出按钮按拟定方案列出。作品生成后另行准备发布素材。','电脑端准备话术并设置回复规则，安卓手机播放讲解与答复。手机按键和现场插话方式待实测。','工作室分为文案提取、文案增强、文案配音、口播数字人、视频装修、发布六步。可复用已有配音或视频。','数字人配音、视频合成和视频装修是分别操作的步骤。探店、短剧与详情图按各自页面选择素材。','爆店码的活动参与与实际收款分别核查。碰一碰的分享库保存资料，分享内容决定顾客看到什么。','团购凭证和预约凭证分别核销，视频号团购的内容发布单独管理，检查门店挂载和范围。','地图圈选、潜客登记和广告投放分别处理。访客浏览、营销授权与成交记录应区分。','生成任务、发布记录和消耗流水回答不同问题。排查扣费时用任务号和业务时间核对。','总体配置和计费以总后台教程为依据。真实账号没有执行开户、调价、划拨或发布。','两类代理有共用操作。各端的差价、专属品牌和服务来源按所属模块和具体页面区分。','这些操作为顾客体验建议。活动入口由商家系统、小程序或平台承接，具体范围有待确认。','只对照参考系统的操作和字段。现有系统的实际覆盖度、城市分站及计费方式仍需单独核实。'];
function toggle(n,v){$(n).setAttribute('aria-pressed',String(v))}
function opts(t,vals){return '<option value="">'+t+'</option>'+vals.map(x=>'<option value="'+esc(x)+'">'+esc(x)+'</option>').join('')}
function init(k,keep=false){
 at=k;pg=0;only=named=propose=false;if(!keep)$('q').value='';
 const g=groups[k],rows=g?g.rows:all;
 $('side').innerHTML=[-1,...groups.keys()].map((i)=>{const gr=groups[i];return ([0,3,7,8,11].includes(i)?'<div class="sdiv"></div>':'')+'<button data-i="'+i+'" class="'+(at===i?'active':'')+'" aria-pressed="'+(at===i)+'">'+esc(gr?gr.name:'全部条目')+'<i>'+(gr?gr.rows.length:all.length)+'</i></button>'}).join('');
 $('breadcrumb').textContent=(g?String(k+1).padStart(2,'0')+' / 12':'汇总')+'　·　'+original+' 项功能对照';
 $('name').textContent=g?g.name:'全部条目';
 $('description').textContent=g?g.desc:'按原编号、岗位、场景、控件名称和结果搜索各端功能';
 $('brief').innerHTML='<b>评审提示</b>'+esc(g?extra[k]:'条目含原名、手册动作和设计建议。可按依据筛选，资料入口位于右上方。');
 $('page').innerHTML=opts('全部页面',[...new Set(rows.map(r=>r[2]))]);
 $('basis').innerHTML=opts('全部依据',tagDefs.map(t=>t[0]).filter(k=>rows.some(r=>r[9]===k)));
 $('global').hidden=k===-1;
 show();const active=$('side').querySelector('button.active');if(active&&$('side').scrollWidth>$('side').clientWidth)$('side').scrollLeft=active.offsetLeft-$('side').offsetLeft-4;
 window.scrollTo(0,0);
}
function show(){
 const q=$('q').value.toLowerCase().trim().split(/\s+/),p=$('page').value,b=$('basis').value;
 toggle('named',named);toggle('btnOnly',only);toggle('propose',propose);
 const rr=(groups[at]?.rows??all).filter(r=>(!only||r[4].endsWith('按钮'))&&(!named||r[9].endsWith('原名'))&&(!propose||['拟定控件','补充设计'].includes(r[9]))&&(!p||r[2]===p)&&(!b||r[9]===b)&&q.every(w=>r.join(' ').toLowerCase().includes(w)));
 $('n').textContent=rr.length+' 条';
 const per=50,pages=Math.max(1,Math.ceil(rr.length/per));pg=Math.min(pg,pages-1);
 let html='<table><colgroup>'+[20,24,21,23,12].map(w=>'<col style="width:'+w+'%">').join('')+'</colgroup><thead><tr><th>控件与编号</th><th>点了做什么</th><th>预期结果</th><th>限制与异常</th><th>依据</th></tr></thead><tbody>';
 let prev='';
 for(const r of rr.slice(pg*per,(pg+1)*per)){
 const [code,mod,place,thing,type,what,result,note,when,tag,ref,role,topic]=r.map(esc);
 const grp=mod+'　/　'+place;
 if(grp!==prev){html+='<tr class="group"><td colspan="5">'+grp+'</td></tr>';prev=grp}
 const c=tag==='拟定控件'||tag==='补充设计'?'proposed':tag==='手册动作'?'known':'';
 html+='<tr><td><span class="key">'+code+'</span><b class="field">'+thing+'</b><small>'+type+' · '+role+'</small></td><td class="step" data-label="操作">'+what+'<small>'+when+'</small></td><td class="step" data-label="预期">'+result+'</td><td class="step" data-label="注意">'+note+'</td><td><span class="permit '+c+'">'+tag+'</span><small>'+ref+'</small></td></tr>';
 }
 $('area').innerHTML=rr.length?html+'</tbody></table>':'<div class="none">没有匹配的条目。可以清除筛选条件，或选择跨模块搜索。</div>';
 $('pageNo').textContent=(pg+1)+' / '+pages;
 $('prev').disabled=!pg;$('next').disabled=pg>=pages-1;
 $('pager').style.display=pages===1?'none':'flex';
}
function refresh(){pg=0;show();if(scrollY>180)window.scrollTo(0,0)}
$('side').onclick=e=>{const b=e.target.closest('button');if(b)init(Number(b.dataset.i))};
$('q').oninput=refresh;$('page').onchange=refresh;$('basis').onchange=()=>{named=propose=false;refresh()};
$('btnOnly').onclick=()=>{only=!only;refresh()};
$('named').onclick=()=>{named=!named;propose=false;$('basis').value='';refresh()};
$('propose').onclick=()=>{propose=!propose;named=false;$('basis').value='';refresh()};
$('global').onclick=()=>init(-1,true);
$('clear').onclick=()=>init(at);
$('prev').onclick=()=>{pg--;show();window.scrollTo(0,0)};
$('next').onclick=()=>{pg++;show();window.scrollTo(0,0)};
$('legend').innerHTML=tagDefs.map(v=>'<p><b>'+esc(v[0])+'</b>'+esc(v[1])+'</p>').join('');
$('links').innerHTML=docs.map(v=>'<a href="'+esc(v[2])+'" target="_blank" rel="noopener noreferrer">'+esc(v[0])+' ↗</a>').join('');
$('help').onclick=()=>$('guide').showModal();$('close').onclick=()=>$('guide').close();
const start=()=>init(Math.max(0,routes.indexOf(location.hash.slice(1))));window.addEventListener('hashchange',start);start();
</script></body></html>

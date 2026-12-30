import fs from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import assert from 'node:assert/strict';
import {Workbook,SpreadsheetFile} from '@oai/artifact-tool';
process.chdir(path.dirname(fileURLToPath(import.meta.url)));
const out='../outputs/01a2c0ef-7421-7b12-97c8-84324a3839db';
const old=JSON.parse(await fs.readFile('check.json','utf8'));
const master=new Map(old.sets.flat().map(line=>[line[0],line]));
const groupList=[
 ['短视频矩阵',['M02'],'文生视频、文生图、混剪、账号与发布计划'],
 ['实景无人直播',['M03'],'手机放音、评论问答、场景与语音组'],
 ['一键追爆',['M08'],'提取、增强、配音、口播、装修与发布'],
 ['数字人与内容',['M06','M13','M14','M15'],'形象与声音、探店、短剧和商品详情图'],
 ['爆店码与NFC',['M04','M05'],'扫码、碰一碰、活动、分享与奖品'],
 ['视频号团购',['M12'],'门店、商品、预约、核销、会员、视频和发布'],
 ['获客与客户',['M07','M09','M16'],'线索、客户、腾讯广告、地图与小程序'],
 ['商家通用',['M01','M17','M18','M19','M20','M21'],'工作台、任务、地图配置、财务、素材和帮助'],
 ['总后台',['平台'],'开户、授权、配额、服务与平台定价'],
 ['代理经营',['共用','普代','贴牌'],'通用经营、普通代理、贴牌与服务来源'],
 ['顾客触点',['C'],'顾客手机上的操作建议，承接方式待定'],
 ['GEO复用对照',['G'],'已有 GEO 和城市分站，只核对现有能力']
];
const tagDefs=[
 ['实机原名','在商家端看到的文字或图标。只读查看，没有逐一执行收费、保存、删除、直播或对外发布。'],
 ['手册原名','教程明确写出的名称，管理三端以手册为准。控件类型和结果按业务含义解读，具体版本可能有差异。'],
 ['手册动作','教程描述了这一步，表中用便于理解的名称概括。原按钮的叫法、位置与控件样式仍需核对。'],
 ['用户要求','已明确的现场使用目标。手机端实际布局、评论接入和播放时序仍需上设备验证。'],
 ['拟定控件','依据业务需求拟定的具体按钮、字段或交互。供评审，不能视为原系统已经提供。'],
 ['补充设计','额外建议或推演的顾客体验，单独决定是否需要。']
];
let data=[];
for(let f of ['matrix','live','content','retail','ops','geo']){
 const lines=(await fs.readFile('ctl_'+f+'.txt','utf8')).trim().split(/\r?\n/);
 for(let line of lines) {
   let r=line.split('|').map(x=>x.trim());assert(r.length===9&&r.every(Boolean),line);
   assert(master.has(r[0])&&tagDefs.some(t=>t[0]===r[8]),line);
   data.push(r);
 }
}
assert.equal(new Set(data.map(r=>r[0])).size,master.size);
const nums={}, docs=old.refs.slice(0,5);
function detail([key,page,label,type,when,what,result,note,tag]){
 const rec=master.get(key);let module=rec[1];
 if(key.startsWith('共用-') && /^(普通代理|贴牌代理)／/.test(page)) module=page.split('／')[0];
 if(key.startsWith('M03')&&page.startsWith('安卓助手'))module='安卓助手';
 if(rec[7]==='产品建议')assert(tag==='补充设计',key+' '+tag);
 const code=key+'.'+String(nums[key]=(nums[key]||0)+1).padStart(2,'0');
 let source=key[0]=='C'?'顾客侧建议':tag==='补充设计'?'建议方案':tag==='用户要求'?'现场需求':key==='M02-11'?'混剪需求':key[0]==='M'||key[0]==='G'?rec[8]:rec[8];
 if(page.startsWith('直播配置／回复预览'))source='第03.3节';
 if(page.startsWith('直播场景／'))source='第03.2节';
 if(page==='安卓助手／观众提问'&&label==='匹配关键词')source='第03.5.2节';
 if(tag==='拟定控件'&&page.startsWith('安卓助手'))source='手机端待核';
 if(key==='M02-10'&&label==='生成任务')source='第02.5至02.6节';
 if(key==='M08-04'&&tag==='实机原名')source='IP 视频工作室';
 const who=key==='M08-04'?'视频编导':rec[3];
 const topic=key==='M08-04'?'IP 视频制作与发布':key==='M08-03'?'提取口播文案':key==='M08-01'?'追爆运营中心':rec[2];
 return [code,module,page,label,type,what,result,note,when,tag,source,who,topic]
}
const groups=groupList.map(([name,prefix,desc])=>{
 const ix=r=>prefix.findIndex(p=>r[0].startsWith(p));
 let rows=data.filter(r=>ix(r)>=0).sort((a,b)=>ix(a)-ix(b)).map(detail);
 return {name,desc,rows};
});
const rows=groups.flatMap(g=>g.rows);
assert.equal(rows.length,data.length);assert.equal(new Set(rows.map(a=>a[0])).size,rows.length);
assert(!JSON.stringify(rows).match(/直播中控|实景推流|断流提醒/));
const jobs=['保留','需修改','待实测','暂缓','不做','已有复用'];
const sum=tagDefs.map(t=>rows.filter(r=>r[9]===t[0]).length);
const fields=['明细编号','所属模块','页面或弹窗','控件或动作','类型','点了做什么','预期结果','限制与异常','什么时候用','依据','章节或分组','使用者','所属功能','评审决定','修改意见'];
const pack={groups,tagDefs,docs,fields,sum,original:master.size,jobs};
await fs.writeFile('control_data.json',JSON.stringify(pack));
console.log(rows.length,sum,groups.map(g=>g.rows.length));
if(process.argv.includes('--data'))process.exit(0);
const wb=Workbook.create();
const [index,...sheets]=['评审导航',...groups.map(g=>g.name)].map(n=>wb.worksheets.add(n));
const ink='#17334A',green='#05645F',red='#88421C',light='#EDF5F5',slate='#415D74';
const font=(size=10,color=ink,bold=false)=>({name:'Microsoft YaHei',size,color,bold});
const R=(s,x,y,m=1,n=1)=>s.getRangeByIndexes(x-1,y,m,n);
function block(s,a,b,c,w,txt,color=slate,size=10,fill='#FFFFFF',bold=false,h=34){
 const r=R(s,a,b,1,w);if(w>1)r.merge();R(s,a,b).values=[[txt]];r.format.fill=fill;r.format.font=font(size,color,bold);r.format.rowHeightPx=h;r.format.verticalAlignment='center';r.format.horizontalAlignment='left';r.format.wrapText=true;
}
function setWidths(s,w,n,color){
 s.showGridLines=false;s.tabColor=color;
 const body=R(s,1,0,n,w.length);body.format.verticalAlignment='center';body.format.font=font();body.format.rowHeightPx=35;
 w.forEach((px,i)=>R(s,1,i,n).format.columnWidthPx=px);
}
function band(s,row,n,color=ink){
 const r=R(s,row,0,1,n);
 r.format.fill=color;r.format.font=font(10,'#FFFFFF',true);r.format.rowHeightPx=38;r.format.horizontalAlignment='center';
 r.format.borders={insideVertical:{style:'thin',color:'#6C8891'}};
}
const iw=[167,336,90,102,102,103,105,105,91,91];
setWidths(index,iw,33,ink);
block(index,1,0,0,10,'  来客营销伴侣    /    按钮与字段评审', '#FFFFFF',16,ink,true,50);
block(index,2,0,0,10,'  覆盖原功能表 '+master.size+' 项。按下方工作表名查看，N 列选决定，O 列记意见。明细编号保留原编号，点号后两位为该功能下的操作序号。',green,11,light,true,38);
block(index,3,0,0,10,'  “原名”仅表示名称有依据。只看具体按钮时，先筛选 E 列的按钮、行按钮或图标按钮，再筛选 J 列的实机原名或手册原名。下方统计包括字段、状态和自动动作。',slate);
R(index,4,0,1,10).values=[['工作表','主要内容','总条数',...tagDefs.map(x=>x[0]),'已评审']];band(index,4,10);
const widths=[121,134,188,175,92,262,234,252,211,109,140,125,160,119,245];
for(const [i,g] of groups.entries()){
 const s=sheets[i],n=g.rows.length,last=n+4,color=i===11?green:i===10?'#695279':i%2===0?'#164E60':'#11635A';
 setWidths(s,widths,last,color);
 block(s,1,0,0,8,'  '+String(i+1).padStart(2,'0')+'    /    '+g.name+'     ·     '+g.desc,'#FFFFFF',14,color,true,44);
 block(s,1,8,0,7,'  '+n+' 条明细      /      N 列选择，O 列写意见','#FFFFFF',11,color,true,44);
 const note=i===0?'混剪是核心需求，编辑器具体控件为拟定方案。多账号轮排按全计划的每日总量计算。':i===1?'现场需求来自使用者，安卓助手执行已在网页看到。要区分规则预览、生成答案和手机实际播音。':i===2?'按 IP 视频的六步流程查看。已有配音、已有视频和复用成片分别处理，提交生成与对外发布分开确认。':i===11?'对照参考产品的教程检查已有系统。城市分站按实际覆盖情况决定，不直接计为开发项。':i>=8?'管理端名称主要来自操作手册。拟定控件及顾客侧建议需独立评审。':'先核对页面与操作，再检查结果和例外。可按模块筛选，查看同一功能的关联步骤。';
 block(s,2,0,0,8,'  '+note,green,10,light,true,33);
 block(s,2,8,0,7,'  审核时请核对依据与使用者，原评审编号保留在明细编号中。',slate,10,light,false,33);
 block(s,3,0,0,8,'  实机原名和手册原名仅确认名称。手册动作为操作概述，拟定控件和补充设计需另行确认。提交类操作的结果按预期填写。',slate,10);
 block(s,3,8,0,7,'  按评审导航页的说明核对资料来源，表内示例不代表已在真实账号执行。',slate,10);
 const rg=R(s,4,0,n+1,fields.length);
 rg.values=[fields,...g.rows.map(r=>[...r,null,null])];
 const t=s.tables.add('A4:O'+last,true,'ActionTable'+i);t.style='TableStyleLight1';t.showFilterButton=true;
 const body=R(s,5,0,n,15);body.format.fill='#FFFFFF';body.format.wrapText=true;body.format.verticalAlignment='center';body.format.horizontalAlignment='left';
 body.format.rowHeightPx=68;body.format.borders={insideVertical:{style:'thin',color:'#DEE9EB'}};
 for(const [j,line] of g.rows.entries()){
   const row=R(s,j+5,0,1,13);if(j%2)row.format.fill='#F1F6F8';
   if(j>0&&line[2]!==g.rows[j-1][2])row.format.borders={top:{style:'thin',color:'#ACC5CB'}};
   const maxLines=Math.max(...line.map((v,k)=>Math.ceil([...v].reduce((t,c)=>t+(c.charCodeAt(0)<128?8.4:14.4),0)/(widths[k]-15))));
   if(maxLines>3)row.format.rowHeightPx=19*maxLines+14;
   const e=R(s,j+5,9);const tag=line[9];
   if(tag==='补充设计'||tag==='拟定控件'){e.format.fill='#FFF1DD';e.format.font=font(10,red,true)}
   if(tag==='实机原名'||tag==='用户要求'){e.format.fill='#DDF2EB';e.format.font=font(10,green,true)}
 }
 R(s,5,0,n).format.font=font(9,slate);R(s,5,3,n).format.font=font(10,color,true);R(s,5,4,n).format.font=font(9,slate);
 const input=R(s,5,13,n);input.format.fill='#FFF2C8';input.format.font=font(10,'#79470C',true);input.dataValidation={rule:{type:'list',values:jobs}};
 input.conditionalFormats.addCustom('=N5="需修改"',{fill:'#FCDAD2',font:{bold:true,color:'#9C2A10'}});
 R(s,5,14,n).format.fill='#FFF9E8';R(s,5,14,n).format.font=font(10,'#28477B');
 band(s,4,15,color);
 s.freezePanes.freezeRows(4);s.freezePanes.freezeColumns(3);
 const rank=i+5;R(index,rank,0,1,2).values=[[g.name,g.desc]];
 const ref="'"+g.name+"'!";
 R(index,rank,2,1,8).formulas=[['=SUM(D'+rank+':I'+rank+')',...Array.from('DEFGHI',x=>'=COUNTIF('+ref+'$J$5:$J$'+last+','+x+'$4)'),'=COUNTA('+ref+'$N$5:$N$'+last+')']];
 const line=R(index,rank,0,1,10);line.format.fill=i%2?'#F0F6F8':'#FFFFFF';line.format.rowHeightPx=39;line.format.wrapText=true;
 R(index,rank,0).format.font=font(10,color,true);
 console.log('prepared',g.name);
}
R(index,17,0).values=[['明细合计']];R(index,17,2,1,8).formulas=[Array.from('CDEFGHIJ',x=>'=SUM('+x+'5:'+x+'16)')];
R(index,5,2,13,8).format.horizontalAlignment='center';R(index,17,0,1,10).format.fill='#D9EDE9';R(index,17,0,1,10).format.font=font(11,green,true);
block(index,18,0,0,10,'  核对依据    /    现场表现、权限、扣费和平台兼容性仍需实测。', '#FFFFFF',11,ink,true,36);
tagDefs.forEach(([key,desc],i)=>{block(index,i+19,0,0,1,'  '+key,i>3?red:green,10,light,true);block(index,i+19,1,0,9,'  '+desc)});
block(index,25,0,0,10,'  核查来源    /    依据列标明标签，章节或分组列用于在对应手册内定位。', '#FFFFFF',11,ink,true,36);
docs.forEach(([k,d,url],i)=>{block(index,i+26,0,0,1,'  '+k,green,10,light,true);block(index,i+26,1,0,1,d);block(index,i+26,2,0,8,url,'#1A5C87')});
block(index,31,0,0,10,'  GEO 仅用于复用核查。每行代表一次具体操作、一个参数或一个结果状态。同名按钮可能位于不同页面，合计不代表实际按钮数。',slate);
index.freezePanes.freezeRows(4);
R(sheets[0],5,13).values=[['需修改']];wb.recalculate();
assert.equal(R(index,17,9).values[0][0],1);
R(sheets[0],5,13).clear({applyTo:'contents'});wb.recalculate();const res=R(index,17,2,1,8).values[0];console.log('Total',res);assert.deepEqual(res,[rows.length,...sum,0]);
const verify=await wb.inspect({kind:'table',range:'评审导航!A4:J7',include:'values,formulas',tableMaxRows:4,tableMaxCols:10,maxChars:730});console.log(verify.ndjson);
const errors=await wb.inspect({kind:'match',searchTerm:'#REF!|#DIV/0!|#VALUE!|#NAME[?]|#N/A|#NUM!|#NULL!|#SPILL!|#CALC!',options:{useRegex:true,maxResults:4},maxChars:360,summary:'formula check'});console.log(errors.ndjson);
for(const [i,s] of [index,...sheets].entries()){
 const render=await wb.render({sheetName:s.name,range:i===0?'A1:J18':'A1:O9',scale:i===0?.85:.70,format:'png'});await fs.writeFile('button'+i+'.png',new Uint8Array(await render.arrayBuffer()));
}
const xlsx=await SpreadsheetFile.exportXlsx(wb);await xlsx.save('controls.xlsx');
await fs.copyFile('controls.xlsx',out+'/来客营销伴侣_按钮与字段评审.xlsx');
console.log('EXPORTED');

import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Workbook,SpreadsheetFile } from '@oai/artifact-tool';
import assert from 'node:assert/strict';
process.chdir(path.dirname(fileURLToPath(import.meta.url)));
const read=async(name,n=8)=>(await fs.readFile(name+'.txt','utf8')).trim().split(/\r?\n/).map((line,i)=>{let l=line.trim().split('|').map(x=>x.trim());assert(l.length===n&&l.every(Boolean),name+(i+1));return l});
let [base,ret,admin,geo,touch,overview,flows,choices]=await Promise.all(['merchant','retail','ops','geo','touch','summary','flows','choices'].map((d,i)=>read(d,[8,8,8,8,8,5,8,5][i])));
const cases=await read('cases',7);
const out='../outputs/01a2c0ef-7421-7b12-97c8-84324a3839db';await fs.mkdir(out,{recursive:true});
const names=['功能总览','业务走查','商家功能','平台与代理','顾客体验','GEO 对照','范围决策','现场核验'];
const modules=['',overview[15][0],...overview.slice(0,15).map(r=>r[0]),...overview.slice(16,21).map(r=>r[0])];
const merch=[...base,...ret].sort((a,b)=>+a[0]-b[0]);
const seq={};
const stable={M02:[13,7,8,9,10,11,2,14,3,15,4,16,5,17,6,1,18,12],M03:[14,15,2,6,4,5,16,7,8,17,3,10,9,1,11,18]};
const make=(group,rows)=>rows.map(([chapter,ref,name,person,trigger,action,result,source])=>{
 const k=group==='O'?['平台','共用','普代','贴牌'][['总后台','代理通用','普通代理','贴牌代理'].indexOf(chapter)]:(group+chapter);
 const pos=seq[k]=(seq[k]||0)+1;
 const id=k+'-'+String(stable[k]?.[pos-1]??pos).padStart(2,'0');
 const basis=source==='产品建议'?'产品建议':source==='实机页'?'商家实机':source;
 const label=ref.includes('建议')?'—':/^[0-9]/.test(ref)?'第'+ref+(ref.includes('.')?'节':'章'):ref;
 return [id,group==='O'?chapter:modules[+chapter],name,person,trigger,action,result,basis,label,null,null];
});
const sets=[make('M',merch),make('O',admin),make('C',touch),make('G',geo)];
const all=sets.flat();assert(new Set(all.map(r=>r[0])).size===all.length);
const col=i=>String.fromCharCode(65+i);
const wb=Workbook.create(), sht=names.map(n=>wb.worksheets.add(n));
const ink='#172E47',dark='#183955',sea='#145954',gold='#925416',hint='#415975',pale='#FFF3CF',alt='#F1F6FA',purple='#504576';
function rng(s,row,c,n=1,w=1){return s.getRangeByIndexes(row-1,c,n,w)}
function font(size=10,color=ink,bold=false){return {name:'Microsoft YaHei',size,color,bold}}
function intro(s,title,note,widths,max,accent=dark){
 s.showGridLines=false;s.tabColor=accent;
 const body=rng(s,1,0,max,widths.length);body.format.font=font();body.format.rowHeightPx=30;body.format.verticalAlignment='center';
 widths.forEach((x,i)=>rng(s,1,i,max,1).format.columnWidthPx=x);
 rng(s,1,0).format.rowHeightPx=9;
 rng(s,2,0).values=[[title]];rng(s,2,0).format.font=font(15,accent,true);
 rng(s,2,0).format.rowHeightPx=38;rng(s,2,0,1,widths.length).format.borders={bottom:{style:'thin',color:'#91ABBC'}};
 rng(s,3,0).values=[[note]];rng(s,3,0).format.font=font(10,hint);rng(s,3,0).format.rowHeightPx=32;
}
function band(s,row,w,accent=dark){
 let r=rng(s,row,0,1,w);r.format.fill=accent;r.format.font=font(10,'#FFFFFF',true);r.format.rowHeightPx=35;
 r.format.horizontalAlignment='center';r.format.verticalAlignment='center';r.format.borders={insideVertical:{style:'thin',color:'#FFFFFF'}};
}
function inputs(s,start,n,field,options){
 const cell=rng(s,start,field,n,1);cell.dataValidation={rule:{type:'list',values:options}};
 cell.format.fill=pale;cell.format.font=font(10,'#72420A',true);
 cell.conditionalFormats.addCustom('='+col(field)+start+'="需修改"',{fill:'#FBDAD2',font:{bold:true,color:'#9C2A10'}});
 const notes=rng(s,start,field+1,n,1);notes.format.fill='#FFF9E9';notes.format.font=font(10,'#294A79');
}
function tab(s,head,rows,widths,id,{start=4,ht=58,accent=dark,inputsAt=-1,choices=[],frozen=2,focus=0,table=true}={}){
 let n=rows.length,w=head.length,last=start+n;
 let range=rng(s,start,0,n+1,w);range.values=[head,...rows];
 if(table){let tb=s.tables.add('A'+start+':'+col(w-1)+last,true,id);tb.style='TableStyleLight1';tb.showFilterButton=true;}
 const body=rng(s,start+1,0,n,w);
 body.format.fill='#FFFFFF';body.format.font=font();body.format.wrapText=true;body.format.verticalAlignment='center';body.format.horizontalAlignment='left';
 body.format.rowHeightPx=ht;body.format.borders={insideVertical:{style:'thin',color:'#DFE8EE'}};
 rows.forEach((r,i)=>{
  let line=rng(s,start+i+1,0,1,w);
  if(i%2)line.format.fill=alt;
  let max=Math.max(...r.map((v,j)=>Math.ceil([...String(v||'')].reduce((t,c)=>t+(c.charCodeAt(0)<128?8:14.3),0)/(widths[j]-14))));
  if(max*21+12>ht)line.format.rowHeightPx=max*21+12;
 });
 rng(s,start+1,focus,n,1).format.font=font(10,accent,true);
 band(s,start,w,accent);
 if(inputsAt>=0)inputs(s,start+1,n,inputsAt,choices);
 s.freezePanes.freezeRows(start);if(frozen)s.freezePanes.freezeColumns(frozen);
}
const decisions=['保留','需修改','暂缓','不做','已有复用','待核实'];
const notes=[
 '按操作顺序排列，保留原有编号。用户明确表示已提出的需求。商家实机表示看过界面，现场效果请参照“现场核验”。',
 '两类代理均需查看“代理通用”。普通代理单列项只代表相应手册有说明。管理端按手册整理，未登录实测。',
 '这些是根据商家流程补充的手机端体验建议，可由现有小程序或外部平台承接。黄色列记录是否需要和改动意见。',
 '第 10 章对照已有 GEO，第 11 章先核实城市分站。黄色列记录现状，空白表示尚未核查。缺项不自动列入新开发。'
];
const titles=['商家功能与业务场景','平台与代理的经营操作','顾客在手机上完成的操作','已有 GEO 与城市分站对照'];
const cols=[91,127,160,104,214,272,220,105,119,112,211];
for(let i=0;i<4;i++){
 const s=sht[i+2],v=sets[i],a=[dark,sea,purple,sea][i];
 const header=['编号',i===1?'适用端':'所属模块','功能','使用者','什么时候用','具体操作','预期业务结果','功能依据',i===1?'功能分组':'章节或范围',i===3?'现有能力':'评审决定',i===3?'差异与接入意见':'修改意见'];
 intro(s,titles[i],notes[i],cols,v.length+4,a);
 tab(s,header,v,cols,'FeatureList'+i,{accent:a,inputsAt:9,choices:i===3?['已覆盖','部分覆盖','未覆盖','不适用','待核实']:decisions,focus:2});
 for(const [j,r] of v.entries()){
  if(j&&r[1]!==v[j-1][1])rng(s,j+5,0,1,9).format.borders={top:{style:'thin',color:'#9CBAC6'}};
  if(r[7]==='用户明确')rng(s,j+5,7).format.font=font(10,sea,true);
  if(r[7]==='产品建议')rng(s,j+5,7).format.font=font(10,purple,true);
 }
}
const loc=i=>i===8||i===9?3:i<21?0:i===25?2:1;
const widths=[156,137,230,215,225,85,85,90,120];
const first=sht[0];intro(first,'来客营销伴侣功能评审','先看业务走查第 7、8 个场景和“现场核验”。依据项含手册、实机和用户明确的需求，黄色列供评审。已有 GEO 只核对覆盖。',widths,33);
const overall=overview.map((r,i)=>[...r,null,null,null,names[loc(i)+2]]);
tab(first,['业务模块','主要使用者','典型需求','预期交付','需要确认','依据项','建议项','已填写','明细表'],overall,widths,'Overview',{ht:55,focus:0,frozen:1,table:false});
const formulas=overview.map((r,i)=>{
 const a=loc(i),ref="'"+names[a+2]+"'!",end=4+sets[a].length;
 const range=c=>ref+'$'+c+'$5:$'+c+'$'+end;
 const scope=a===2?'':range('B')+',$A'+(5+i)+',';
 const cnt=(c,crit)=>'=COUNTIFS('+scope+range(c)+',"'+crit+'")';
 return [cnt('H','<>产品建议'),cnt('H','产品建议'),cnt('J','<>')];
});
first.getRange('F5:H30').formulas=formulas;first.getRange('F5:H31').setNumberFormat('0');first.getRange('F5:H31').format.horizontalAlignment='right';first.getRange('I5:I30').format.horizontalAlignment='center';
for(const row of [13,14]){rng(first,row,0,1,5).format.fill='#DEEFE9';rng(first,row,0).format.font=font(10,sea,true)}
rng(first,31,0).values=[['合计']];rng(first,31,5,1,3).formulas=[['=SUM(F5:F30)','=SUM(G5:G30)','=SUM(H5:H30)']];rng(first,31,0,1,9).format.fill='#DBE9F2';rng(first,31,0,1,9).format.font=font(10,dark,true);
rng(first,32,0).values=[['“已填写”统计各明细表中已选评审决定或 GEO 现状的行数，包含“待核实”。每项是评审条目，数量不等于页面数或工期。']];
rng(first,32,0).format.font=font(10,hint);
const fw=[154,195,261,275,250,193,156,220];
intro(sht[1],'业务场景走查','第 7、8 个场景分别是咖啡新品多账号运营和展厅手机讲解。这里是业务示例，详见“现场核验”的操作、预期和待核事项。',fw,4+flows.length);
tab(sht[1],['场景','业务目标','第一步','交接与完成','例外怎么处理','观察指标','关联章节或端','仍需确认'],flows,fw,'Scenarios',{ht:81,frozen:1});
const cw=[144,188,288,235,251,120,232],q=sht[6];
intro(q,'需要决定的业务范围','工作方案仅供评审。接入方式、数据同步、计费和外部平台权限分别确认。黄色列可选择意见并补充自己的方案。',cw,31,purple);
tab(q,['主题','待定事项','建议做法','可选范围','如何确认','评审意见','补充说明'],choices.map(r=>[...r,null,null]),cw,'Decisions',{ht:69,inputsAt:5,choices:['采纳','需修改','暂缓','不做','待核实'],accent:purple,frozen:1});
const refs=[
 ['商家实机','工作台与应用页','https://ai.shanxiqilaike.com/#/workspace'],
 ['商家手册','用户端操作教程','https://my.feishu.cn/wiki/C0jTwvpHWiXsC1k2V4hcJSgVnrb?from=from_copylink'],
 ['总后台手册','平台管理与配置','https://my.feishu.cn/wiki/TfPuwRfwViB9zUky3bCcg0E2nAc?from=from_copylink'],
 ['普通代理手册','代理经营与定价','https://my.feishu.cn/wiki/MgNdwAJ0aiXGC4kY1rHctLeynHc?from=from_copylink'],
 ['贴牌代理手册','品牌与自有接口','https://my.feishu.cn/wiki/MwJyw7KsCikQ0fkoBoxcHI3enRc?from=from_copylink'],
 ['两端手册','两类代理共用','以普通代理和贴牌代理两份手册的共同业务为准。'],
 ['用户明确','矩阵混剪与手机直播','按用户描述列为核心需求。安卓助手执行及评论未命中时可用 AI 的规则已在商家端看到，现场效果仍需验证。'],
 ['产品建议','业务补充','场景、岗位和验收结果均为产品设计示例。功能依据仅说明名称或功能出处，不代表原系统所有操作已实测。'],
 ['现有系统','GEO 优化','已确认有现成系统。对照内容来自参考产品，尚未逐项检查现有系统与城市分站。']
];
rng(q,22,0,1,3).values=[['依据','核查范围','参考材料与说明']];band(q,22,3,purple);
rng(q,23,0,refs.length,3).values=refs;for(let j=0;j<refs.length;j++){rng(q,23+j,0,1,2).format.fill=alt;rng(q,23+j,2).format.wrapText=false}
const testcols=[136,162,205,272,251,205,225,114,200];
intro(sht[7],'短视频矩阵与实景无人直播 · 现场核验','以下是验收用例，未执行生成、发布和手机直播。网页已看到的设置、用户明确的要求与待实测行为分列记录，黄色列留给现场测试。',testcols,cases.length+4,sea);
tab(sht[7],['模块','核验项目','现场情境','操作步骤','预期或观察目标','依据','尚未验证','实测结论','实测记录'],cases.map(r=>[...r,null,null]),testcols,'CaseReview',{ht:85,inputsAt:7,choices:['符合','需修改','部分符合','待核实','不适用'],focus:1,accent:sea,frozen:2});
const expected=overview.map((r,i)=>{
 const v=sets[loc(i)].filter(d=>loc(i)===2||d[1]===r[0]);
 const extra=v.filter(d=>d[7]==='产品建议').length;return [v.length-extra,extra,0]
});
assert.equal(expected.reduce((s,r)=>s+r[0]+r[1],0),all.length);
sht[2].getRange('J5').values=[['需修改']];
sht[5].getRange('J83').values=[['已覆盖']];
wb.recalculate();console.log('test edit',first.getRange('H31').values[0][0],first.getRange('F5:H6').values,first.getRange('F14:H14').values,first.getRange('F20:H20').values);
assert.equal(first.getRange('H31').values[0][0],2);
sht[2].getRange('J5').clear({applyTo:'contents'});sht[5].getRange('J83').clear({applyTo:'contents'});
wb.recalculate();
let check=first.getRange('F5:H30').values;
if(JSON.stringify(check)!==JSON.stringify(expected)) console.log('counts',JSON.stringify(check),JSON.stringify(expected));
assert.deepEqual(check,expected);
console.log('total',first.getRange('F31:H31').values,all.length,sets.map(d=>d.length));
const checks=await wb.inspect({kind:'table',range:'功能总览!A12:I14',include:'values,formulas',tableMaxRows:3,tableMaxCols:9,maxChars:700});console.log(checks.ndjson);
const errors=await wb.inspect({kind:'match',searchTerm:'#REF!|#DIV/0!|#VALUE!|#NAME[?]|#N/A|#NUM!|#NULL!|#SPILL!|#CALC!',options:{useRegex:true,maxResults:5},maxChars:500,summary:'formula check'});console.log(errors.ndjson);
const regions=['A1:I12','A10:H13','A12:K18','A1:K7','A1:K7','A1:K7','A1:G7','A1:I9'];
for(const [i,s] of sht.entries()){const render=await wb.render({sheetName:s.name,range:regions[i],scale:0.89,format:'png'});await fs.writeFile('preview'+i+'.png',new Uint8Array(await render.arrayBuffer()))}
for (const [i,n,addr] of [[8,2,'A30:K35'],[9,7,'A12:I16'],[10,6,'A21:G31']]){const render=await wb.render({sheetName:sht[n].name,range:addr,scale:0.86,format:'png'});await fs.writeFile('preview'+i+'.png',new Uint8Array(await render.arrayBuffer()))}
const xlsx=await SpreadsheetFile.exportXlsx(wb);await xlsx.save('review.xlsx');await fs.copyFile('review.xlsx',out+'/来客营销伴侣_四端功能与业务场景评审.xlsx');
await fs.writeFile('check.json',JSON.stringify({names,sets,overview,flows,choices,expected,refs,cases}));

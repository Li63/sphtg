import fs from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import vm from 'node:vm';
import assert from 'node:assert/strict';
process.chdir(path.dirname(fileURLToPath(import.meta.url)));
const dir='../outputs/01a2c0ef-7421-7b12-97c8-84324a3839db/';
const json=await fs.readFile('control_data.json','utf8');
const html=(await fs.readFile('controls.tpl','utf8')).replace('__PACK__',()=>json.replaceAll('<','\\u003c'));
let el={};
const dom={getElementById(id){return el[id]??={value:'',style:{},setAttribute(){},querySelector(){return null},set innerHTML(a){this.data=a;if(id==='page'||id==='basis')this.value=''},get innerHTML(){return this.data}}}};
const ctx=vm.createContext({window:{addEventListener(){},scrollTo(){}},scrollY:0,location:{hash:''},document:dom});
const run=s=>vm.runInContext(s,ctx);
run(html.split('<script>')[1].split('</script>')[0]);
const pack=JSON.parse(json);let total=0;
for (let [n,g] of pack.groups.entries()){
 run('init('+n+')');
 assert.equal(el.n.textContent,g.rows.length+' 条'); let list='';
 for(let i=0;i<Math.ceil(g.rows.length/50);i++){
  run('pg='+i+';show()');list+=el.area.innerHTML;
 }
 for(let row of g.rows){assert.ok(list.includes(row[0]));total++}
 el.btnOnly.onclick();el.named.onclick();assert.equal(el.n.textContent,g.rows.filter(r=>r[4].endsWith('按钮')&&r[9].endsWith('原名')).length+' 条');
 el.btnOnly.onclick();el.propose.onclick();assert.equal(el.n.textContent,g.rows.filter(r=>['拟定控件','补充设计'].includes(r[9])).length+' 条')
}
run('init(0)');el.q.value='允许重复使用';el.q.oninput();assert(el.area.innerHTML.includes('其他计划'));el.q.value='试一下匹配效果';el.global.onclick();assert(el.area.innerHTML.includes('直播配置'));
console.log('verified',total,'rows, named buttons',run("all.filter(r=>r[4].endsWith('按钮')&&r[9].endsWith('原名')).length"),'all buttons',run("all.filter(r=>r[4].endsWith('按钮')).length"));
await fs.writeFile(dir+'来客营销伴侣_按钮功能速查.html',html);

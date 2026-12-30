import fs from 'node:fs/promises';
import { fileURLToPath } from 'node:url';import path from 'node:path';import assert from 'node:assert/strict'; import vm from 'node:vm';
process.chdir(path.dirname(fileURLToPath(import.meta.url)));
const text=await fs.readFile('check.json','utf8');const template=await fs.readFile('view.tpl','utf8');
const html=template.replace('__DATA__',()=>text.replaceAll('<','\\u003c'));
const output='../outputs/01a2c0ef-7421-7b12-97c8-84324a3839db/来客营销伴侣_功能与场景速览.html';
const data=JSON.parse(text),sizes=[data.sets.flat().length,...data.sets.map(r=>r.length)];
let elements={};const context=vm.createContext({window:{scrollTo(){}},document:{getElementById(id){return elements[id]??={innerHTML:''}}}});
let run=s=>vm.runInContext(s,context);
run(html.split('<script>')[1].split('</script>')[0]);
assert(elements.view.innerHTML.includes('id="extra"'));assert(elements.view.innerHTML.includes('文生视频'));assert(elements.extra.innerHTML.includes('多素材混剪'));
for(const n of [6,7]){run('go(4,'+n+')');assert.equal(elements.view.innerHTML.split('<tr>').length-2,7);run('openModule('+n+')');assert.equal(elements.results.innerHTML.split('<tr>').length-2,n===6?18:16)}
for(let i=0;i<data.flows.length;i++){run('scenario('+i+')');assert(elements.relevant.innerHTML.includes('<tbody>'));for(let j=0;j<run('groups[idx].length');j++){run('linked('+j+')');assert(elements.results.innerHTML.includes('<tbody>'))}}
for(let i=0;i<5;i++){run('go(1,'+i+')');assert.equal(elements.results.innerHTML.split('<tr>').length-2,sizes[i])}
run('go(2);mod="GEO 城市分站";results()');assert.equal(elements.results.innerHTML.split('<tr>').length-2,31);
run('go(1);source="产品建议";results()');assert.equal(elements.results.innerHTML.split('<tr>').length-2,data.sets.flat().filter(r=>r[7]==="产品建议").length);
run('go(1);search="量尺";results()');assert(elements.results.innerHTML.includes('客户需求与跟进计划'));run('go(3)');assert(elements.view.innerHTML.includes('如何确认'));
for(const word of ['推流','断流','中控','OBS Studio'])assert(!html.includes(word),word);
for(const word of ['多素材混剪成片','文生图','文生视频','安卓助手','关键词与 AI 回复开关','成功复用','播放预设话术']){
run('go(1);search='+JSON.stringify(word)+';results()');assert(elements.results.innerHTML.includes('<tbody>'),word);
}
await fs.writeFile(output,html);console.log('OK',html.length)

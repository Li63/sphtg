import http from 'node:http';import fs from 'node:fs';
const html=()=>fs.readFileSync('outputs/01a2c0ef-7421-7b12-97c8-84324a3839db/来客营销伴侣_功能与场景速览.html');
const srv=http.createServer((req,res)=>{if(req.url!='/'){res.writeHead(404);res.end();return}res.writeHead(200,{'Content-Type':'text/html; charset=utf-8'});res.end(html())}).listen(0,'127.0.0.1',()=>console.log('http://127.0.0.1:'+srv.address().port+'/'));
setTimeout(()=>srv.close(),145000);

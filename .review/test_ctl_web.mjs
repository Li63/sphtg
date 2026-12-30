import fs from 'node:fs';import http from 'node:http';
const file='outputs/01a2c0ef-7421-7b12-97c8-84324a3839db/来客营销伴侣_按钮功能速查.html';
const srv=http.createServer((req,res)=>{if(req.url!='/'){res.writeHead(404);res.end();return}
 res.writeHead(200,{'Content-Type':'text/html; charset=utf-8'});res.end(fs.readFileSync(file));}).listen(0,'127.0.0.1',()=>console.log('http://127.0.0.1:'+srv.address().port+'/'));
setTimeout(()=>srv.close(),105000);

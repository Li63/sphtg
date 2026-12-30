from pathlib import Path
from zipfile import ZipFile
from xml.etree import ElementTree as E
import json
out=Path('outputs/01a2c0ef-7421-7b12-97c8-84324a3839db')
data=json.loads(Path('.review/check.json').read_text('utf8'))
file=next(out.glob('*.xlsx'))
with ZipFile(file) as z:
 assert z.testzip() is None
 root=[E.fromstring(z.read(f'xl/worksheets/sheet{i}.xml')) for i in range(1,9)]
 for sheet in root:
  assert sheet.find('.//{*}pane').get('ySplit')=='4'
  assert not sheet.findall('.//{*}c[@t="e"]')
 for i,rows in enumerate(data['sets']):
  sheet=root[i+2]
  assert sheet.find('.//{*}dataValidation').get('sqref')==f'J5:J{len(rows)+4}'
  for j,row in enumerate(rows,5):
   for a,b in zip('ABCDEFGHI',row):
    v=sheet.find('.//{*}c[@r="'+a+str(j)+'"]/{*}v')
    assert v is not None and v.text==str(b),(j,a,b,v.text if v is not None else None)
   assert sheet.find('.//{*}c[@r="J'+str(j)+'"]/{*}v') is None
 for k in range(1,8):
  assert E.fromstring(z.read(f'xl/tables/table{k}.xml')).find('{*}autoFilter') is not None
 for j,row in enumerate(data['expected'],5):
  for col,expected in zip('FGH',row):
   v=root[0].find('.//{*}c[@r="'+col+str(j)+'"]/{*}v')
   assert float(v.text)==expected
 assert len(list(out.iterdir()))==2
 assert root[7].find('.//{*}dataValidation').get('sqref')=='H5:H18'
 for sheet,rows,columns in [(root[0],data['overview'],'ABCDE'),(root[1],data['flows'],'ABCDEFGH'),(root[6],data['choices'],'ABCDE'),(root[7],data['cases'],'ABCDEFG')]:
  for j,row in enumerate(rows,5):
   for a,b in zip(columns,row):
    assert sheet.find('.//{*}c[@r="'+a+str(j)+'"]/{*}v').text==b
 print('Verified 8 sheets, 7 Excel tables,',sum(map(len,data["sets"])),'review rows, 16 scenarios, 14 tests, totals, validation and freeze panes.')

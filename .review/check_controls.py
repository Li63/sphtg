from pathlib import Path
from zipfile import ZipFile
from xml.etree import ElementTree as ET
import json
from collections import Counter
source=Path('.review/control_data.json')
raw=source.read_text('utf8').strip()
doc=json.loads(raw)
base=Path('outputs/01a2c0ef-7421-7b12-97c8-84324a3839db')
target=base/'来客营销伴侣_按钮与字段评审.xlsx'
html=base/'来客营销伴侣_按钮功能速查.html'
page=html.read_text('utf8')
assert raw.replace('<',r'\u003c') in page
known=set()
def xtab(s):
 return {c.get("r"): c.findtext("{*}v") for c in s.iterfind('.//{*}c')}
allcodes=set()
with ZipFile(target) as z:
 assert z.testzip() is None
 root=ET.fromstring(z.read('xl/workbook.xml'))
 assert [s.attrib['name'] for s in root.find('{*}sheets')]==['评审导航']+[g['name'] for g in doc['groups']]
 for i in range(13):
  tree=ET.fromstring(z.read(f'xl/worksheets/sheet{i+1}.xml'))
  assert tree.find('.//{*}pane').get('ySplit')=='4'
  assert not tree.findall('.//{*}c[@t="e"]')
  cells=xtab(tree)
  if not i:
   head=cells
   continue
  g=doc['groups'][i-1]
  n=len(g['rows'])
  table=ET.fromstring(z.read(f'xl/tables/table{i}.xml'))
  assert table.find('{*}autoFilter') is not None
  assert tree.find('.//{*}dataValidation').get('sqref')==f'N5:N{n+4}'
  assert int(head['C'+str(i+4)])==n
  for j,r in enumerate(g['rows'],5):
   for k,val in enumerate(r):
    pos=chr(65+k)+str(j)
    assert cells.get(pos)==val,(i,j,k,pos,cells.get(pos),val)
   assert cells.get('N'+str(j)) is None and cells.get('O'+str(j)) is None
   known.add(r[0].split('.')[0])
   assert r[0] not in allcodes
   allcodes.add(r[0])
  print(g['name'],n,'rows')
 assert int(head['C17'])==len(allcodes) and head['J17']=='0'
 assert len(known)==doc['original']
 print('ALL CHECKS OK',len(known),len(allcodes),target.stat().st_size,html.stat().st_size)

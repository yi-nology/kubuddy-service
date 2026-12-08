#!/usr/bin/env python3
"""把重采页覆盖进原 K8s 批控件面，产出合并后的原版侧文件。"""
import json, sys

base = json.load(open('/tmp/kb20/orig-list-k8s.json'))
retry = json.load(open('/tmp/kb20/orig-list-k8s-retry.json'))

pages = {p['path']: p for p in base['pages']}
replaced = []
for p in retry['pages']:
    pages[p['path']] = p
    replaced.append(p['path'])

merged = {
    'side': base.get('side'),
    'base': base.get('base'),
    'ts': retry.get('ts'),
    'note': 'orig-list-k8s.json 中被会话互踢污染的页已由 orig-list-k8s-retry.json 覆盖',
    'pages': [pages[k] for k in base['pages'] and [p['path'] for p in base['pages']]],
}
json.dump(merged, open('/tmp/kb20/orig-list-k8s-merged.json', 'w'), ensure_ascii=False, indent=2)

bad = []
for p in merged['pages']:
    t = p.get('title') or ''
    if '登录' in t or (p.get('bodyLen') or 0) < 120 or (p.get('buttonCount') or 0) <= 1:
        bad.append((p['path'], t, p.get('bodyLen'), p.get('buttonCount')))
print('merged pages=%d replaced=%d' % (len(merged['pages']), len(replaced)))
print('可疑页（登录页/过短/控件<=1）:', len(bad))
for b in bad:
    print('  ', b)

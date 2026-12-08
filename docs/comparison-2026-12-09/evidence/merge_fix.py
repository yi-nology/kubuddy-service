import json, re

BASE = '/tmp/kb20/'
merged = json.load(open(BASE + 'orig-list-k8s-merged.json'))
roles = json.load(open(BASE + 'orig-roles.json'))
crb = json.load(open(BASE + 'orig-crb.json'))

override = {}
for p in roles['pages']:
    override[p['path']] = (p, 'orig-roles.json')
for p in crb['pages']:
    override[p['path']] = (p, 'orig-crb.json')

changed = []
for i, p in enumerate(merged['pages']):
    if p['path'] in override:
        newp, src = override[p['path']]
        old = (p.get('title'), p.get('bodyLen'), p.get('buttonCount'))
        merged['pages'][i] = newp
        changed.append((p['path'], src, old, (newp.get('title'), newp.get('bodyLen'), newp.get('buttonCount'))))

merged['note'] = (merged.get('note') or '') + '；roles / clusterrolebindings 由 orig-roles.json / orig-crb.json 二次补采覆盖'
json.dump(merged, open(BASE + 'orig-list-k8s-merged.json', 'w'), ensure_ascii=False, indent=2)

print('=== overridden ===')
for c in changed:
    print(' ', c[0], '<-', c[1], '| old(title,bodyLen,btn)=', c[2], '-> new=', c[3])

SORT = re.compile(r'^按 .+ 排序$')
ROW_ACTIONS = {'创建副本', '编辑', 'YAML', '删除', '日志/终端', '查看', '重置密码', '复制', '创建'}

def feats(p):
    b = p.get('buttons') or []
    labels = [x.get('label') or '' for x in b]
    inrow = [x for x in b if x.get('inRow')]
    sort = any(SORT.match(l) for l in labels)
    tb_expand = any((not x.get('inRow')) and (x.get('label') == '展开') for x in b)
    row_expand = any(x.get('label') == '展开当前行' for x in inrow)
    row_other = [x.get('label') for x in inrow if not SORT.match(x.get('label') or '')]
    has_rows = len(row_other) > 0
    names = [l for l in row_other if l not in ROW_ACTIONS and l != '展开当前行']
    return {
        'sort': sort, 'tb_expand': tb_expand, 'row_expand': row_expand,
        'has_rows': has_rows, 'row_other': row_other, 'names': names,
        'query': any((not x.get('inRow')) and x.get('label') == '查询' for x in b),
        'reset': any((not x.get('inRow')) and x.get('label') == '重置' for x in b),
        'banner': any('当前最新的版本是' in (x.get('label') or '') for x in b),
        'doc': any(x.get('label') == '官方文档' for x in b),
        'api': any(x.get('label') == 'API 参考' for x in b),
        'csv': any(x.get('label') == '导出 CSV' for x in b),
        'dup': any(x.get('label') == '批量创建副本' for x in b),
        'cache': any('本列表的数据来自 Kuboard 本地缓存' in (x.get('label') or '') for x in b),
    }

mine = json.load(open(BASE + 'mine-list-k8s.json'))
mo = {p['path']: p for p in mine['pages']}

print()
print('=== K8s 57 stats ===')
keys = ['query', 'reset', 'tb_expand', 'sort', 'row_expand', 'banner', 'doc', 'api', 'csv', 'dup', 'cache']
for k in keys:
    o = sum(1 for p in merged['pages'] if feats(p)[k])
    m = sum(1 for p in mine['pages'] if feats(p)[k])
    print('  %-12s orig %2d/57   mine %2d/57' % (k, o, m))

print()
print('=== cross table (orig) ===')
g_norows, g_rowexpand, g_rows_noexpand, g_other = [], [], [], []
for p in merged['pages']:
    f = feats(p)
    if not f['has_rows']:
        g_norows.append(p['path'])
    elif f['row_expand']:
        g_rowexpand.append(p['path'])
    elif f['sort'] and f['tb_expand']:
        g_rows_noexpand.append(p['path'])
    else:
        g_other.append((p['path'], f['sort'], f['tb_expand']))

print('no rows:', len(g_norows))
print('rows+sort+tbExpand+rowExpand:', len(g_rowexpand))
for x in sorted(g_rowexpand):
    print('   ', x)
print('rows+sort+tbExpand, no rowExpand:', len(g_rows_noexpand))
for x in sorted(g_rows_noexpand):
    print('   ', x)
print('other:', len(g_other))
for x in g_other:
    print('   ', x)

print()
print('=== in-row labels for namespaces / resource.k8s.io pages ===')
for p in merged['pages']:
    if 'namespaces' in p['path'] or 'resource.k8s.io' in p['path']:
        f = feats(p)
        print('==', p['path'], '| sort', f['sort'], '| tbExpand', f['tb_expand'], '| rowExpand', f['row_expand'])
        print('   inRow:', f['row_other'][:14])
        print('   names:', f['names'][:8])

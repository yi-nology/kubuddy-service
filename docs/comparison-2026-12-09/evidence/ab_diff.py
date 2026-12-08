#!/usr/bin/env python3
"""两侧 UI 指纹（kb_ab_capture 口径）逐页比对。"""
import json, sys, re
def norm(s):
    s = (s or "").replace("\s+", " ").strip()
    s = re.sub(r"[Kk]uboard", "KuBuddy", s)
    return s
def nlist(x):
    return [norm(i) for i in (x or [])]
def main(o_path, m_path):
    O = json.load(open(o_path))["pages"]
    M = json.load(open(m_path))["pages"]
    paths = sorted(set(O) | set(M))
    for p in paths:
        o, m = O.get(p, {}), M.get(p, {})
        if o.get("error") or m.get("error"):
            print("==", p, "ERROR orig=", str(o.get("error"))[:80], "mine=", str(m.get("error"))[:80])
            continue
        oh, mh = nlist(o.get("headers")), nlist(m.get("headers"))
        ot, mt = nlist(o.get("tabs")), nlist(m.get("tabs"))
        ofl, mfl = nlist(o.get("formLabels")), nlist(m.get("formLabels"))
        otb, mtb = nlist(o.get("toolbar")), nlist(m.get("toolbar"))
        oes, mes = nlist(o.get("emptyState")), nlist(m.get("emptyState"))
        ora = [nlist(x) for x in (o.get("rowActions") or [])]
        mra = [nlist(x) for x in (m.get("rowActions") or [])]
        diffs = []
        if oh != mh: diffs.append("headers")
        if ot != mt: diffs.append("tabs")
        if ofl != mfl: diffs.append("formLabels")
        if otb != mtb: diffs.append("toolbar")
        if oes != mes: diffs.append("emptyState")
        if ora != mra: diffs.append("rowActions")
        if (o.get("rowCount") or 0) != (m.get("rowCount") or 0): diffs.append("rowCount")
        if not diffs:
            print("==", p, "IDENTICAL")
            continue
        print("==", p, "|", ",".join(diffs), "| rows 原/复:", o.get("rowCount"), "/", m.get("rowCount"))
        if "headers" in diffs:
            print("   headers 原:", oh)
            print("   headers 复:", mh)
        if "tabs" in diffs:
            print("   tabs 原:", ot, " 复:", mt)
        if "formLabels" in diffs:
            print("   formLabels 仅原版:", [x for x in ofl if x not in mfl])
            print("   formLabels 仅复刻:", [x for x in mfl if x not in ofl])
        if "toolbar" in diffs:
            print("   toolbar 仅原版:", [x for x in otb if x not in mtb], " 仅复刻:", [x for x in mtb if x not in otb])
        if "rowActions" in diffs:
            print("   rowActions 原[0]:", ora[0] if ora else None, " 复[0]:", mra[0] if mra else None)
        if "emptyState" in diffs:
            print("   emptyState 原:", oes, " 复:", mes)
        if "rowCount" in diffs:
            print("   pagerText 原:", norm(o.get("pagerText"))[:80], " 复:", norm(m.get("pagerText"))[:80])
if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2])
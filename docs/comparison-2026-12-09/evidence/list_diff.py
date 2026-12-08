#!/usr/bin/env python3
"""两侧 --list-only 控件面比对：产出 md + json。"""
import json, sys, re

def load(p):
    return json.load(open(p))

def norm(s):
    s = (s or "").replace("\\s+", " ").strip()
    s = re.sub(r"[Kk]uboard", "KuBuddy", s)
    s = re.sub(r"KUBOARD", "KUBUDDY", s)
    return s

def is_icon(l):
    return (not l) or l.startswith("icon:")

def page_map(d):
    return {p["path"]: p for p in d.get("pages", [])}

def btn_set(p, pred=lambda b: True):
    return {norm(b.get("label")) for b in (p.get("buttons") or []) if pred(b) and not is_icon(b.get("label"))}

def main(a_path, b_path, md_path, json_path):
    A, B = load(a_path), load(b_path)
    OA, OB = page_map(A), page_map(B)
    paths = sorted(set(OA) | set(OB))
    rows = []
    for path in paths:
        a, b = OA.get(path), OB.get(path)
        r = {"path": path, "kinds": []}
        if not a:
            r["kinds"].append("page-only-mine"); rows.append(r); continue
        if not b:
            r["kinds"].append("page-only-orig"); rows.append(r); continue
        r["blank"] = {"orig": bool(a.get("blank")), "mine": bool(b.get("blank"))}
        r["fatal"] = {"orig": a.get("fatal"), "mine": b.get("fatal")}
        if a.get("fatal") or b.get("fatal") or a.get("blank") or b.get("blank"):
            r["kinds"].append("open-fail")
        r["bodyLen"] = {"orig": a.get("bodyLen"), "mine": b.get("bodyLen")}
        r["buttonCount"] = {"orig": a.get("buttonCount"), "mine": b.get("buttonCount")}
        oa, ob = btn_set(a), btn_set(b)
        r["onlyOrig"] = sorted(oa - ob)
        r["onlyMine"] = sorted(ob - oa)
        r["iconCount"] = {
            "orig": sum(1 for x in (a.get("buttons") or []) if is_icon(x.get("label"))),
            "mine": sum(1 for x in (b.get("buttons") or []) if is_icon(x.get("label"))),
        }
        ra = btn_set(a, lambda x: x.get("inRow"))
        rb = btn_set(b, lambda x: x.get("inRow"))
        r["rowOnlyOrig"] = sorted(ra - rb)
        r["rowOnlyMine"] = sorted(rb - ra)
        r["disabled"] = {
            "orig": sum(1 for x in (a.get("buttons") or []) if x.get("disabled")),
            "mine": sum(1 for x in (b.get("buttons") or []) if x.get("disabled")),
        }
        if r["onlyOrig"]: r["kinds"].append("btn-only-orig")
        if r["onlyMine"]: r["kinds"].append("btn-only-mine")
        if r["rowOnlyOrig"] or r["rowOnlyMine"]: r["kinds"].append("row-action-diff")
        if r["iconCount"]["orig"] != r["iconCount"]["mine"]: r["kinds"].append("icon-count-diff")
        if r["disabled"]["orig"] != r["disabled"]["mine"]: r["kinds"].append("disabled-diff")
        if r["kinds"]:
            rows.append(r)

    json.dump({"orig": A.get("base"), "mine": B.get("base"), "pages": rows}, open(json_path, "w"), ensure_ascii=False, indent=2)

    md = []
    md.append("# 20 环境 · 控件面（list-only）差异")
    md.append("")
    md.append("- 原版：%s　复刻：%s" % (A.get("base"), B.get("base")))
    md.append("- 页数：原版 %d / 复刻 %d；有差异页 %d" % (len(OA), len(OB), len(rows)))
    md.append("")
    md.append("| 页面 | 差异类型 | 仅原版有 | 仅复刻有 | 行内动作差(原/复) | 图标数 原/复 | 禁用 原/复 |")
    md.append("| --- | --- | --- | --- | --- | --- | --- |")
    for r in rows:
        md.append("| %s | %s | %s | %s | %s / %s | %s/%s | %s/%s |" % (
            r["path"], ",".join(r["kinds"]),
            "、".join(r.get("onlyOrig", []))[:120] or "—",
            "、".join(r.get("onlyMine", []))[:120] or "—",
            "、".join(r.get("rowOnlyOrig", []))[:80] or "—",
            "、".join(r.get("rowOnlyMine", []))[:80] or "—",
            r.get("iconCount", {}).get("orig", "-"), r.get("iconCount", {}).get("mine", "-"),
            r.get("disabled", {}).get("orig", "-"), r.get("disabled", {}).get("mine", "-"),
        ))
    open(md_path, "w").write("\n".join(md) + "\n")
    print("pages_with_diff=%d total_paths=%d" % (len(rows), len(paths)))
    for r in rows[:60]:
        print(r["path"], "|", ",".join(r["kinds"]), "| onlyOrig:", r.get("onlyOrig", [])[:6], "| onlyMine:", r.get("onlyMine", [])[:6])

if __name__ == "__main__":
    main(*sys.argv[1:5])
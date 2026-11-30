#!/usr/bin/env python3
"""台账「索引行 ⇄ 章节标题」状态一致性门（2026-11-30 新增，变更 #14）。

为什么需要它：台账有两份状态载体 ——
  ① 索引行的「状态」列（读者第一眼看的表，也是"还有几条没结"的快速依据）；
  ② 章节标题「### ISSUE-xxx … —— <状态>」（详述里的最终结论）。

历史上出现过**只翻了章节、没翻索引行**（ISSUE-056 / ISSUE-058）⇒
读者按索引判断未结条数会被误导，而台账本身没有机器可拦 ⇒ 同一类漂移必须能被门禁拦住。

判据（刻意收窄，避免假红）：
  · 状态归一为三档：
      closed —— 文本含 ✅
      open   —— 文本含独立单词 open（大小写不敏感）
      other  —— 其余（记档 / monitor / 订正说明 …）
  · **只比 closed 与 open 两档**；other 不参与判定（避免对"记档""订正"这类非二值状态误判）；
  · 同一 ISSUE-id 在索引里出现多行时取**最"开"**的那行 —— 只要还有一行写着 open 就算 open
    （残留的 open 行正是本门要抓的漂移）。

用法：
    python3 tools/check_ledger_index.py            # 默认 docs/ISSUES.md
    python3 tools/check_ledger_index.py <path>

退出码：0 = 一致；1 = 有漂移（逐条打印 ISSUE-id / 索引行 / 章节行）。
"""
import os
import re
import sys

DEFAULT_PATH = os.path.join(
    os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "docs", "ISSUES.md")

ROW_RE = re.compile(r"^\|\s*(ISSUE-\d+)\s*\|")
HEAD_RE = re.compile(r"^###\s+(ISSUE-\d+)\b(.*)$")
OPEN_RE = re.compile(r"(?i)\bopen\b")


def norm(text):
    if "✅" in text:
        return "closed"
    if OPEN_RE.search(text):
        return "open"
    return "other"


def parse(path):
    rows = {}
    heads = {}
    with open(path, encoding="utf-8") as fh:
        for lineno, line in enumerate(fh, 1):
            line = line.rstrip()
            m = ROW_RE.match(line)
            if m:
                cells = [c.strip() for c in line.strip().strip("|").split("|")]
                status = cells[-1] if cells else ""
                rows.setdefault(m.group(1), []).append((lineno, status))
                continue
            m = HEAD_RE.match(line)
            if m:
                title = m.group(2)
                if "——" in title:
                    title = title.split("——", 1)[1]
                # 同一 ISSUE 可能有多段章节（如 ISSUE-007 分前后两段）⇒ 全部保留，
                # 判定时取**最"开"**的那段，与索引行的取法同形。
                heads.setdefault(m.group(1), []).append((lineno, title.strip()))
    return rows, heads


def main():
    path = sys.argv[1] if len(sys.argv) > 1 else DEFAULT_PATH
    if not os.path.exists(path):
        print("台账不存在：%s" % path)
        return 1
    rows, heads = parse(path)

    problems = []
    others = []
    judged = 0
    for issue, hlist in sorted(heads.items()):
        hnorms = set(norm(title) for _, title in hlist)
        hnorm = "open" if "open" in hnorms else ("closed" if "closed" in hnorms else "other")
        if hnorm == "other":
            continue
        judged += 1
        rlist = rows.get(issue)
        if not rlist:
            problems.append((issue, "索引表里没有这一行", hlist[0][0],
                             " ／ ".join(t for _, t in hlist), []))
            continue
        norms = set(norm(status) for _, status in rlist)
        rnorm = "open" if "open" in norms else ("closed" if "closed" in norms else "other")
        if rnorm == "other":
            others.append(issue)
            continue
        if rnorm != hnorm:
            problems.append((issue, "状态漂移", hlist[0][0],
                             " ／ ".join(t for _, t in hlist), rlist))

    print("台账一致性门：%s" % path)
    print("索引行 %d 个 ISSUE-id ／ 章节 %d 个（其中状态可判 %d 个）"
          % (len(rows), len(heads), judged))
    if others:
        print("状态为非二值（记档/monitor/订正说明）未参与判定：%s" % ", ".join(others))

    if problems:
        print("")
        print("发现 %d 处索引行 ⇄ 章节状态漂移：" % len(problems))
        for issue, kind, hno, htitle, rlist in problems:
            print("  - %s %s" % (issue, kind))
            print("      章节 L%-5d %s" % (hno, htitle))
            for rno, status in rlist:
                print("      索引 L%-5d %s" % (rno, status))
        return 1

    print("OK：索引行与章节状态一致（%d 个可判状态全部一致）" % judged)
    return 0


if __name__ == "__main__":
    sys.exit(main())
